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
	moved     func(sessionID string)        // the session has a new ID; may be nil
	revoked   func(typ, broadcaster string) // Twitch ended one of its subscriptions; may be nil
	notify    func(typ string, event json.RawMessage)
	seen      *recent
}

// keepaliveSlack is added to Twitch's keepalive timeout before a silent
// connection counts as dead. A var so tests can shorten it.
var keepaliveSlack = 5 * time.Second

// run connects and reads until ctx ends or the connection dies. It returns
// nil only when ctx ends.
func (s *session) run(ctx context.Context) error {
	conn, keepalive, id, err := s.dial(ctx, s.url)
	if err != nil {
		return err
	}
	if err := s.subscribe(ctx, id); err != nil {
		_ = conn.Close()
		return fmt.Errorf("subscribe: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer func() { stop(); _ = conn.Close() }()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(keepalive + keepaliveSlack))
		_, data, err := conn.ReadMessage()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("eventsub read: %w", err)
		}
		var env envelope
		if err := json.Unmarshal(data, &env); err != nil {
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
			if env.Payload.Session == nil || env.Payload.Session.ReconnectURL == "" {
				return errors.New("eventsub: reconnect without a URL")
			}
			// Connect to the new URL, wait for its welcome, then drop the old
			// connection. Subscriptions carry over.
			next, ka, id, err := s.dial(ctx, env.Payload.Session.ReconnectURL)
			if err != nil {
				return fmt.Errorf("eventsub reconnect: %w", err)
			}
			stop()
			_ = conn.Close()
			conn, keepalive = next, ka
			if s.moved != nil {
				s.moved(id)
			}
			stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
			s.log.Info("eventsub moved to a new connection")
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

// dial connects and reads the welcome.
func (s *session) dial(ctx context.Context, url string) (*websocket.Conn, time.Duration, string, error) {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(dctx, url, nil)
	if err != nil {
		return nil, 0, "", fmt.Errorf("eventsub dial: %w", err)
	}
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
	return conn, ka, env.Payload.Session.ID, nil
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
