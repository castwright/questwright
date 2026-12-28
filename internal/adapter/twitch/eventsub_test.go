package twitch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// newHome is where Twitch moves a session to. welcome runs once somebody connects,
// before they're welcomed. A false from it turns them away.
func (f *fakeTwitch) newHome(welcome func() bool) (url string) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !welcome() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		f.mu.Lock()
		f.sessions["moved"] = conn
		f.mu.Unlock()
		f.write(conn, map[string]any{
			"metadata": map[string]string{"message_type": "session_welcome", "message_id": "w-moved"},
			"payload":  map[string]any{"session": map[string]any{"id": "moved", "keepalive_timeout_seconds": 10}},
		})
		_, _, _ = conn.ReadMessage() // until the client goes
	}))
	f.t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func (f *fakeTwitch) conn(session string) *websocket.Conn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[session]
}

func (f *fakeTwitch) move(session, url string) {
	f.write(f.conn(session), map[string]any{
		"metadata": map[string]string{"message_type": "session_reconnect", "message_id": "r1"},
		"payload":  map[string]any{"session": map[string]any{"id": session, "reconnect_url": url}},
	})
}

func (h *fakeHub) heard() string {
	lines, _, _ := h.snapshot()
	var out []string
	for _, l := range lines {
		out = append(out, l.Channel+": "+l.Text)
	}
	return strings.Join(out, ", ")
}

func quickMove(t *testing.T) {
	old := moveRetry
	moveRetry = time.Millisecond
	t.Cleanup(func() { moveRetry = old }) // after run's, which was registered later
}

// Twitch keeps using the old connection until it has welcomed us to the new one.
func TestMoveKeepsWhatTheOldConnectionStillSends(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	bot := f.sessionOf("bot-token")
	f.move(bot, f.newHome(func() bool {
		f.notify(bot, "m1", "channel.chat.message", chatFrom("streamer", "one"))
		f.notify(bot, "m2", "channel.chat.message", chatFrom("streamer", "two"))
		return true
	}))
	waitFor(t, "the new connection", func() bool { return f.conn("moved") != nil })
	f.notify("moved", "m2", "channel.chat.message", chatFrom("streamer", "two")) // both may have it
	f.notify("moved", "m3", "channel.chat.message", chatFrom("streamer", "three"))
	waitFor(t, "the last line", func() bool { return strings.Contains(hub.heard(), "three") })
	if got, want := hub.heard(), "streamer: one, streamer: two, streamer: three"; got != want {
		t.Errorf("heard %s; want %s", got, want)
	}
	if n := strings.Count(f.subscriptions(), "@"); n != 9 {
		t.Errorf("%d subscriptions; moving made some again", n)
	}
}

// A new address that doesn't answer is tried again, and chat goes on meanwhile.
func TestMoveIsTriedAgain(t *testing.T) {
	quickMove(t)
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)
	bot := f.sessionOf("bot-token")
	var tries atomic.Int32
	var up atomic.Bool
	f.move(bot, f.newHome(func() bool { tries.Add(1); return up.Load() }))
	waitFor(t, "a second try", func() bool { return tries.Load() > 1 })
	f.notify(bot, "m1", "channel.chat.message", chatFrom("streamer", "still here"))
	waitFor(t, "a line on the old connection", func() bool { return hub.heard() == "streamer: still here" })
	up.Store(true)
	waitFor(t, "the new connection", func() bool { return f.conn("moved") != nil })
	f.notify("moved", "m2", "channel.chat.message", chatFrom("streamer", "moved"))
	waitFor(t, "a line on the new one", func() bool { return strings.HasSuffix(hub.heard(), "moved") })
}

// Twitch may hang up the old connection just as the new one comes up.
func TestOldConnectionDiesDuringMove(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)
	bot := f.sessionOf("bot-token")
	f.move(bot, f.newHome(func() bool { _ = f.conn(bot).Close(); return true }))
	waitFor(t, "the new connection", func() bool { return f.conn("moved") != nil })
	f.notify("moved", "m1", "channel.chat.message", chatFrom("streamer", "hi"))
	waitFor(t, "a line on the new connection", func() bool { return hub.heard() == "streamer: hi" })
}

// With neither connection left, Run fails, so the server restarts it.
func TestMoveGivesUpWithTheOldConnection(t *testing.T) {
	quickMove(t)
	f := newFakeTwitch(t)
	a := newTestAdapter(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, connectedHub()) }()
	bot := f.sessionOf("bot-token")
	f.move(bot, f.newHome(func() bool { _ = f.conn(bot).Close(); return false }))
	if err := <-done; err == nil || ctx.Err() != nil {
		t.Errorf("Run = %v (ctx %v); want the failed move", err, ctx.Err())
	}
}

// Nobody waits for a welcome that isn't coming, whether it's the first or a move's.
func TestStopsWhileWaitingForAWelcome(t *testing.T) {
	silent := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		silent <- struct{}{}
		_, _, _ = conn.ReadMessage()
	}))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")

	first := newTestAdapter(t, newFakeTwitch(t))
	first.cfg.EventSubURL = url
	stop := run(t, first, connectedHub())
	<-silent // chat's
	<-silent // and the channel's events
	if err := stop(); err != nil {
		t.Error(err)
	}

	f := newFakeTwitch(t)
	stop = run(t, newTestAdapter(t, f), connectedHub())
	f.move(f.sessionOf("bot-token"), url)
	<-silent
	if err := stop(); err != nil {
		t.Error(err)
	}
}
