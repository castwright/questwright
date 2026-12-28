package castwright

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	pluginID   = "questwright" // the manifest's id
	apiVersion = "1"
	scope      = "events:read"
	liveScope  = "state:read" // to hear about going live; tips work without it

	helloID   = 1
	catchUpID = 2
	liveID    = 3

	helloTimeout = 10 * time.Second
	pingEvery    = 25 * time.Second
	readTimeout  = 75 * time.Second // three missed pings
	maxFrame     = 4 << 20

	maxTipID = 200 // bytes, the world's limit
)

var errShutdown = errors.New("shut down by Castwright")

// fatalError is one that trying again won't fix.
type fatalError struct{ error }

func fatalf(format string, args ...any) error { return fatalError{fmt.Errorf(format, args...)} }

// Plugin listens to one Castwright and feeds one world.
type Plugin struct {
	ws, token, version string
	out                *sender
	log                *slog.Logger

	backoff time.Duration // first wait before reconnecting
	giveUp  time.Duration // how long to go without Castwright
}

// New makes a plugin for the Castwright at api. version has to be the manifest's.
func New(api, token, version string, cfg Config, log *slog.Logger) (*Plugin, error) {
	base, err := safeURL(api)
	if err != nil {
		return nil, fmt.Errorf("CASTWRIGHT_API: %w", err)
	}
	return &Plugin{
		ws: "ws" + strings.TrimPrefix(base, "http") + "/ws", token: token, version: version,
		out: newSender(cfg, log), log: log,
		backoff: time.Second, giveUp: time.Minute,
	}, nil
}

// Run forwards tips, and word that the stream has started, until ctx is done or Castwright says to stop, which are
// both a nil. It returns an error when Castwright refuses it, or has been gone
// for a minute: a plugin must not outlive its engine.
func (p *Plugin) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go p.out.check(ctx)
	go p.out.run(ctx)
	go p.out.runLive(ctx)

	lastUp, wasUp, wait := time.Now(), false, p.backoff
	for {
		up, err := p.session(ctx, wasUp)
		var fatal fatalError
		switch {
		case ctx.Err() != nil || errors.Is(err, errShutdown):
			return nil
		case errors.As(err, &fatal):
			return err
		case up:
			lastUp, wasUp, wait = time.Now(), true, p.backoff
		}
		if time.Since(lastUp) > p.giveUp {
			return fmt.Errorf("lost Castwright: %w", err)
		}
		p.log.Warn("not connected to Castwright, will retry", "err", err)
		if !sleep(ctx, wait) {
			return nil
		}
		wait = min(2*wait, 8*time.Second)
	}
}

type frame struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// session is one connection, from hello until it drops. up says it got past
// hello. again says an earlier one did.
func (p *Plugin) session(ctx context.Context, again bool) (up bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: helloTimeout}
	conn, resp, err := dialer.DialContext(ctx, p.ws, http.Header{"Authorization": {"Bearer " + p.token}})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return false, fatalf("Castwright refused the plugin's token (%d)", resp.StatusCode)
		}
		return false, err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })() // unblocks the read below

	conn.SetReadLimit(maxFrame)
	alive := func(string) error { return conn.SetReadDeadline(time.Now().Add(readTimeout)) }
	conn.SetPongHandler(alive)
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))

	hello := map[string]string{"id": pluginID, "version": p.version, "api": apiVersion}
	if err := call(conn, helloID, "plugin.hello", hello); err != nil {
		return false, err
	}
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return up, err
		}
		var f frame
		if json.Unmarshal(data, &f) != nil {
			continue // a later v1 may send what we can't read
		}
		switch {
		case f.Event == "plugin.shutdown":
			return up, errShutdown
		case f.Event == "stream.event":
			p.event(f.Data)
		case f.Event == "live":
			p.live(f.Data)
		case f.ID == helloID && !up:
			hearsLive, err := p.welcome(f, again)
			if err != nil {
				return false, err
			}
			up = true
			_ = alive("")
			go ping(ctx, conn)
			// Tips given while we weren't here. Events are flowing already, so
			// nothing falls in between, and the sender drops the overlap.
			params := map[string]any{"kinds": []string{"donation"}, "limit": queueSize}
			if err := call(conn, catchUpID, "stream-events.get", params); err != nil {
				return up, err
			}
			if hearsLive { // the stream may have started without us
				if err := call(conn, liveID, "live.get", map[string]any{}); err != nil {
					return up, err
				}
			}
		case f.ID == catchUpID:
			p.catchUp(f)
		case f.ID == liveID && f.Error == nil:
			p.live(f.Result)
		}
		if up {
			_ = alive("")
		}
	}
}

func call(conn *websocket.Conn, id int, method string, params any) error {
	return conn.WriteJSON(map[string]any{"id": id, "method": method, "params": params})
}

// ping notices a connection that died without saying so.
func ping(ctx context.Context, conn *websocket.Conn) {
	for sleep(ctx, pingEvery) {
		if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(helloTimeout)) != nil {
			return
		}
	}
}

// welcome reads the answer to hello. hearsLive says we may ask about the stream.
func (p *Plugin) welcome(f frame, again bool) (hearsLive bool, err error) {
	if f.Error != nil {
		err = fmt.Errorf("refused by Castwright: %s (%d)", f.Error.Message, f.Error.Code)
		if again && f.Error.Code == http.StatusConflict {
			return false, err // it may not have noticed yet that the last connection is gone
		}
		return false, fatalError{err}
	}
	var res struct {
		Granted []string `json:"granted"`
	}
	if err := json.Unmarshal(f.Result, &res); err != nil {
		return false, fatalf("can't read Castwright's hello: %w", err)
	}
	if slices.Contains(res.Granted, scope) {
		p.log.Info("connected to Castwright")
		if hearsLive = slices.Contains(res.Granted, liveScope); !hearsLive {
			p.log.Info("Castwright didn't grant " + liveScope + ": tips work, but Questwright won't hear from here when you go live")
		}
		return hearsLive, nil
	}
	return false, fatalf("Castwright didn't grant %s: approve it in the plugin manager", scope)
}

// live reads whether the stream is on air, and passes it on if it is.
func (p *Plugin) live(data json.RawMessage) {
	var l struct {
		Live bool `json:"live"`
	}
	if json.Unmarshal(data, &l) == nil && l.Live {
		p.out.goingLive()
	}
}

func (p *Plugin) catchUp(f frame) {
	var res struct {
		Events []json.RawMessage `json:"events"`
	}
	if f.Error != nil || json.Unmarshal(f.Result, &res) != nil {
		p.log.Warn("can't ask Castwright for earlier tips")
		return
	}
	for _, e := range res.Events {
		p.event(e)
	}
}

// event queues a stream event if it's a tip. It doesn't read who gave it.
func (p *Plugin) event(data json.RawMessage) {
	var e struct {
		ID         uint64 `json:"id"`
		PlatformID string `json:"platform_id"`
		At         string `json:"at"`
		Platform   string `json:"platform"`
		Kind       string `json:"kind"`
		USDCents   int64  `json:"usd_cents"` // absent when there's no rate for the currency
		Test       bool   `json:"test"`
		Refund     bool   `json:"refund"` // the money went back: a donation event too
		Hidden     bool   `json:"hidden"` // a moderator took it down
	}
	if json.Unmarshal(data, &e) != nil ||
		e.Platform != "external" || e.Kind != "donation" || e.Test || e.Refund || e.Hidden {
		return
	}
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		p.log.Warn("skipped a tip with no usable time", "event", e.ID)
		return
	}
	p.out.add(tip{ID: tipID(e.PlatformID, e.ID, e.At), At: at, Cents: max(e.USDCents, 0)})
}

// tipID is the donation service's own ID for a tip. Without one it's
// Castwright's, plus the time in case its numbering ever starts over.
func tipID(platformID string, id uint64, at string) string {
	switch {
	case platformID == "":
		return fmt.Sprintf("castwright:%d@%s", id, at)
	case len(platformID) > maxTipID:
		sum := sha256.Sum256([]byte(platformID))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return platformID
}
