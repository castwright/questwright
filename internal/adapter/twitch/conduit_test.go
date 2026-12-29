package twitch

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func conduitAdapter(t *testing.T, f *fakeTwitch) *Adapter {
	a := newTestAdapter(t, f)
	a.cfg.Conduit = true
	return a
}

// piped waits for a conduit with chat on it, and returns it and its session.
func (f *fakeTwitch) piped(not string) (conduit, session string) {
	f.t.Helper()
	waitFor(f.t, "chat on a conduit", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for id, s := range f.conduits {
			if id != not && s != "" && f.made[id+" channel.chat.message 100"] != "" {
				conduit, session = id, s
			}
		}
		return conduit != ""
	})
	return conduit, session
}

func (f *fakeTwitch) conduitsLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conduits)
}

// With a conduit, chat is subscribed to with the app's token and still arrives over
// the WebSocket. The conduit goes when the adapter does.
func TestChatOverAConduit(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	stop := run(t, conduitAdapter(t, f), hub)
	_, session := f.piped("")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	for _, typ := range chatEvents {
		if !strings.Contains(f.subscriptions(), typ+"@app-token") {
			t.Errorf("%s isn't on the app's token: %s", typ, f.subscriptions())
		}
	}
	if strings.Contains(f.subscriptions(), "@bot-token") {
		t.Errorf("the bot's token subscribed too: %s", f.subscriptions())
	}
	f.notify(session, "m1", "channel.chat.message", chatFrom("streamer", "hello"))
	waitFor(t, "a line", func() bool { l, _, _ := hub.snapshot(); return len(l) == 1 })

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if n := f.conduitsLeft(); n != 0 {
		t.Errorf("%d conduits left behind", n)
	}
}

// It's off unless asked for: an app can only have five.
func TestNoConduitByDefault(t *testing.T) {
	f := newFakeTwitch(t)
	run(t, newTestAdapter(t, f), connectedHub())
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	if n := f.conduitsLeft(); n != 0 || strings.Contains(f.subscriptions(), "@app-token") {
		t.Errorf("%d conduits, subscriptions %s", n, f.subscriptions())
	}
}

// Whatever goes wrong with the conduit, chat is read.
func TestChatWithoutTheConduit(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeTwitch, *fakeHub){
		"no app token":      func(_ *fakeTwitch, h *fakeHub) { h.noApp = true },
		"five already":      func(f *fakeTwitch, _ *fakeHub) { f.noConduits = true },
		"shard turned away": func(f *fakeTwitch, _ *fakeHub) { f.noShards = true },
	} {
		t.Run(name, func(t *testing.T) {
			f, hub := newFakeTwitch(t), connectedHub()
			breakIt(f, hub)
			run(t, conduitAdapter(t, f), hub)
			f.notify(f.sessionOf("bot-token"), "m1", "channel.chat.message", chatFrom("streamer", "hello"))
			waitFor(t, "a line", func() bool { l, _, _ := hub.snapshot(); return len(l) == 1 })
			waitFor(t, "no conduit left", func() bool { return f.conduitsLeft() == 0 })
		})
	}
}

// lines is a log to look things up in.
type lines struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lines) has(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.b.String(), s)
}

// Chat is read either way, so the log is how anyone can tell which it is.
func TestLogSaysIfChatComesOverTheConduit(t *testing.T) {
	for _, works := range []bool{true, false} {
		f, said := newFakeTwitch(t), &lines{}
		f.noConduits = !works
		a := conduitAdapter(t, f)
		a.log = slog.New(slog.NewTextHandler(said, nil))
		run(t, a, connectedHub())
		want := fmt.Sprintf(`msg="reading chat" channel=streamer conduit=%v`, works)
		waitFor(t, want, func() bool { return said.has(want) })
	}
}

// Twitch moves the session. The conduit follows it, and nothing is subscribed again.
func TestConduitFollowsAMove(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, conduitAdapter(t, f), hub)
	pipe, old := f.piped("")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	before := f.subscriptions()

	f.mu.Lock()
	conn := f.sessions[old]
	f.mu.Unlock()
	f.write(conn, map[string]any{
		"metadata": map[string]string{"message_type": "session_reconnect", "message_id": "r1"},
		"payload": map[string]any{"session": map[string]any{
			"id": old, "reconnect_url": "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws?from=" + old,
		}},
	})
	var now string
	waitFor(t, "the conduit on the new session", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		now = f.conduits[pipe]
		return now != old
	})
	f.notify(now, "m1", "channel.chat.message", chatFrom("streamer", "still here"))
	waitFor(t, "a line", func() bool { l, _, _ := hub.snapshot(); return len(l) == 1 })
	if f.subscriptions() != before {
		t.Errorf("a move re-subscribed: %s → %s", before, f.subscriptions())
	}
}

// A channel that goes is unsubscribed by the app, whose subscription it is.
func TestLeavingAConduitChannel(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.setChannels("streamer", "second")
	a := conduitAdapter(t, f)
	run(t, a, hub)
	f.piped("")
	waitFor(t, "the second channel's chat", func() bool { return strings.Count(f.subscriptions(), "channel.chat.message@app-token") == 2 })
	hub.setChannels("streamer")
	a.Rebind("second")
	waitFor(t, "it to be unsubscribed", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Contains(f.deleted, "channel.chat.message/200")
	})
	if n := f.conduitsLeft(); n != 1 {
		t.Errorf("%d conduits; the first channel still needs one", n)
	}
}

// If the conduit is deleted under us, the adapter starts over, and that makes another.
func TestLostConduitFailsRun(t *testing.T) {
	quickRetry(t)
	f := newFakeTwitch(t)
	hub := connectedHub()
	a := conduitAdapter(t, f)
	stop := run(t, a, hub)
	pipe, _ := f.piped("")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	f.mu.Lock()
	delete(f.conduits, pipe)
	f.mu.Unlock()
	hub.setChannels("streamer", "second")
	a.Rebind("second")
	time.Sleep(200 * time.Millisecond)
	if err := stop(); err == nil || !strings.Contains(err.Error(), "conduit") {
		t.Fatalf("Run returned %v; want it to fail for the conduit", err)
	}
}

// A channel that turns up while the conduit is still being attached is read with the
// app's token too.
func TestJoiningWhileTheConduitAttaches(t *testing.T) {
	f := newFakeTwitch(t)
	f.slowShards = 150 * time.Millisecond
	hub := connectedHub()
	a := conduitAdapter(t, f)
	run(t, a, hub)
	waitFor(t, "the session", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.sessions) > 0
	})
	time.Sleep(50 * time.Millisecond)
	hub.setChannels("streamer", "second")
	a.Rebind("second")
	waitFor(t, "both chats", func() bool { return strings.Count(f.subscriptions(), "channel.chat.message@") == 2 })
	if strings.Contains(f.subscriptions(), "@bot-token") {
		t.Errorf("read with the bot's token: %s", f.subscriptions())
	}
}

// Until the conduit has followed a move, the old connection is still read.
func TestNothingIsLostWhileTheConduitMoves(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, conduitAdapter(t, f), hub)
	pipe, old := f.piped("")
	f.mu.Lock()
	f.busyShards, f.slowShards = 1, 200*time.Millisecond // longer in all than the drain
	conn := f.sessions[old]
	f.mu.Unlock()
	f.write(conn, map[string]any{
		"metadata": map[string]string{"message_type": "session_reconnect", "message_id": "r1"},
		"payload": map[string]any{"session": map[string]any{
			"id": old, "reconnect_url": "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws?from=" + old,
		}},
	})
	time.Sleep(400 * time.Millisecond)
	f.mu.Lock()
	still := f.conduits[pipe]
	f.mu.Unlock()
	if still != old {
		t.Fatal("the conduit moved already; this test needs it to be slow")
	}
	f.notify(old, "m1", "channel.chat.message", chatFrom("streamer", "in between"))
	waitFor(t, "a line on the old connection", func() bool { l, _, _ := hub.snapshot(); return len(l) == 1 })
	waitFor(t, "the conduit to move", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.conduits[pipe] != old
	})
}
