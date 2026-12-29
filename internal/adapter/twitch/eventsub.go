package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gorilla/websocket"
)

// envelope is every EventSub WebSocket message.
type envelope struct {
	Metadata struct {
		MessageID        string `json:"message_id"`
		MessageType      string `json:"message_type"`
		SubscriptionType string `json:"subscription_type"`
	} `json:"metadata"`
	Payload struct {
		Session *struct {
			ID                      string `json:"id"`
			KeepaliveTimeoutSeconds int    `json:"keepalive_timeout_seconds"`
			ReconnectURL            string `json:"reconnect_url"`
		} `json:"session"`
		Subscription *struct {
			Type      string            `json:"type"`
			Status    string            `json:"status"`
			Condition map[string]string `json:"condition"`
		} `json:"subscription"`
		Event json.RawMessage `json:"event"`
	} `json:"payload"`
}

// session is one EventSub WebSocket: welcome, subscribe, then notifications,
// keepalives and the occasional move to a new URL.
type session struct {
	url       string
	log       *slog.Logger
	subscribe func(ctx context.Context, sessionID string) error
	moving    func(ctx context.Context, sessionID string) error // the new connection is up and the old one still read; may be nil
	moved     func(sessionID string)                            // the session has a new ID; may be nil
	revoked   func(typ, broadcaster string)                     // Twitch ended one of its subscriptions; may be nil
	notify    func(typ string, event json.RawMessage)
	seen      *recent
}

// keepaliveSlack is added to Twitch's keepalive timeout before a silent
// connection counts as dead. A var so tests can shorten it.
var keepaliveSlack = 5 * time.Second

// moveRetry is how long to wait before trying a reconnect URL again. It doubles up
// to maxMoveRetry. A var so tests can shorten it.
var moveRetry = 250 * time.Millisecond

const (
	maxMoveRetry = 5 * time.Second

	// drainFor is how long the old connection is still read once the new one is up,
	// for what was already on its way.
	drainFor = 250 * time.Millisecond
)

// link is one connection, read on its own goroutine until it's closed.
type link struct {
	frames <-chan frame // the last one has err set
	close  func()
}

type frame struct {
	data []byte
	err  error
}

func newLink(conn *websocket.Conn, silence time.Duration) *link {
	frames, done := make(chan frame), make(chan struct{})
	go func() {
		for {
			_ = conn.SetReadDeadline(time.Now().Add(silence))
			_, data, err := conn.ReadMessage()
			select {
			case frames <- frame{data, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return &link{frames: frames, close: func() { close(done); _ = conn.Close() }}
}

// dialed is how a move to a new URL went.
type dialed struct {
	link *link
	id   string // the session's new ID
	err  error
}

// run connects and reads until ctx ends or the connection dies. It returns
// nil only when ctx ends.
func (s *session) run(ctx context.Context) error {
	conn, silence, id, err := s.dial(ctx, s.url)
	if err != nil {
		return err
	}
	if err := s.subscribe(ctx, id); err != nil {
		_ = conn.Close()
		return fmt.Errorf("subscribe: %w", err)
	}
	cur := newLink(conn, silence)

	// While Twitch moves us, cur is the old connection. It's read until the new one
	// is up and then drained, and only then does the new one take over: lines stay
	// in order.
	var (
		moving  chan dialed      // where the new connection will turn up
		gone    chan struct{}    // closed when cur dies before that
		next    *link            // the new connection, once it's up
		drained <-chan time.Time // cur has had long enough
	)
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		if moving != nil {
			next = (<-moving).link
		}
		if next != nil {
			next.close()
		}
		cur.close()
	}()
	take := func() {
		cur.close()
		cur, next, drained = next, nil, nil
		s.log.Info("eventsub moved to a new connection")
	}
	frames := cur.frames // nil once cur is dead
	for {
		var f frame
		select {
		case <-ctx.Done():
			return nil
		case <-drained:
			take()
			frames = cur.frames
			continue
		case d := <-moving:
			moving = nil
			if d.err != nil {
				return fmt.Errorf("eventsub reconnect: %w", d.err)
			}
			next, drained = d.link, time.After(drainFor)
			if s.moved != nil {
				s.moved(d.id)
			}
			if frames == nil {
				take()
				frames = cur.frames
			}
			continue
		case f = <-frames:
		}
		if ctx.Err() != nil {
			return nil
		}
		if f.err != nil {
			switch {
			case next != nil:
				take()
				frames = cur.frames
			case moving != nil: // the try that's under way may still work
				close(gone)
				frames = nil
			default:
				return fmt.Errorf("eventsub read: %w", f.err)
			}
			continue
		}
		var env envelope
		if err := json.Unmarshal(f.data, &env); err != nil {
			s.log.Warn("eventsub: bad message", "err", err)
			continue
		}
		switch env.Metadata.MessageType {
		case "session_keepalive":
		case "notification":
			if s.seen.add(env.Metadata.MessageID) {
				s.notify(env.Metadata.SubscriptionType, env.Payload.Event)
			}
		case "session_reconnect":
			if moving != nil || next != nil {
				continue
			}
			if env.Payload.Session == nil || env.Payload.Session.ReconnectURL == "" {
				return errors.New("eventsub: reconnect without a URL")
			}
			moving, gone = make(chan dialed, 1), make(chan struct{})
			go s.move(ctx, env.Payload.Session.ReconnectURL, gone, moving)
		case "revocation":
			typ := ""
			if env.Payload.Subscription != nil {
				typ = env.Payload.Subscription.Type + " (" + env.Payload.Subscription.Status + ")"
			}
			s.log.Warn("eventsub subscription revoked; reconnect the account to restore it", "subscription", typ)
			if sub := env.Payload.Subscription; sub != nil && s.revoked != nil {
				s.revoked(sub.Type, sub.Condition["broadcaster_user_id"])
			}
		}
	}
}

// move connects to a reconnect URL. Subscriptions carry over. It keeps trying
// until the old connection is gone: Twitch leaves that up for 30 seconds.
func (s *session) move(ctx context.Context, url string, gone <-chan struct{}, out chan<- dialed) {
	for wait := moveRetry; ; wait = min(wait*2, maxMoveRetry) {
		conn, silence, id, err := s.dial(ctx, url)
		if err == nil && s.moving != nil {
			if err := s.moving(ctx, id); err != nil {
				_ = conn.Close()
				out <- dialed{err: err}
				return
			}
		}
		if err == nil {
			out <- dialed{link: newLink(conn, silence), id: id}
			return
		}
		select {
		case <-ctx.Done():
		case <-gone:
		case <-time.After(wait):
			s.log.Debug("eventsub: can't move yet; trying again", "err", err)
			continue
		}
		out <- dialed{err: err}
		return
	}
}

// dial connects and reads the welcome. It also returns how long the connection can
// be silent before it counts as dead, and the session's ID.
func (s *session) dial(ctx context.Context, url string) (*websocket.Conn, time.Duration, string, error) {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(dctx, url, nil)
	if err != nil {
		return nil, 0, "", fmt.Errorf("eventsub dial: %w", err)
	}
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })() // unblocks the read below
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return nil, 0, "", fmt.Errorf("eventsub welcome: %w", err)
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil || env.Metadata.MessageType != "session_welcome" || env.Payload.Session == nil {
		_ = conn.Close()
		return nil, 0, "", fmt.Errorf("eventsub: expected session_welcome, got %q", env.Metadata.MessageType)
	}
	ka := time.Duration(env.Payload.Session.KeepaliveTimeoutSeconds) * time.Second
	if ka <= 0 {
		ka = 10 * time.Second
	}
	return conn, ka + keepaliveSlack, env.Payload.Session.ID, nil
}

// recent remembers the last n message IDs; Twitch may deliver one twice.
type recent struct {
	n    int
	ids  map[string]bool
	ring []string
	next int
}

func newRecent(n int) *recent { return &recent{n: n, ids: map[string]bool{}, ring: make([]string, n)} }

// add reports whether id is new, and remembers it.
func (r *recent) add(id string) bool {
	if id == "" {
		return true
	}
	if r.ids[id] {
		return false
	}
	if old := r.ring[r.next]; old != "" {
		delete(r.ids, old)
	}
	r.ring[r.next] = id
	r.ids[id] = true
	r.next = (r.next + 1) % r.n
	return true
}
