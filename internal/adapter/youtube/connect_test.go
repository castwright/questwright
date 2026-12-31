package youtube

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/castwright/questwright/internal/connecttest"
)

func (f *fakeYouTube) say(items ...map[string]any) {
	f.set(func(f *fakeYouTube) { f.queue = append(f.queue, items...) })
}

// Nothing's connected when the server starts. Signing the channel in at /connect
// gets chat going without a restart, and signing the bot in has it answer.
func TestConnectStartsChat(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	srv := connecttest.Start(t, "youtube", New(), fmt.Sprintf(
		"api_url: %s, discover_interval: 10ms, min_poll_interval: 5ms, daily_quota: 1000000000000, rate: {burst: 100, per_second: 100}", f.srv.URL), "UCstreamer")
	time.Sleep(50 * time.Millisecond) // it's been skipped for want of a grant
	srv.ConnectChannel(t, "streamer-token")
	waitFor(t, "the chat to be read", func() bool { return f.get(func(f *fakeYouTube) bool { return f.served >= 1 }) })
	f.say(text("UCviewer", "viewer", "!rpg"))
	const welcome = "chat1 welcome to the grind, "
	starts := func(prefix string) func() bool {
		return func() bool {
			return f.get(func(f *fakeYouTube) bool {
				return slices.ContainsFunc(f.inserted, func(l string) bool { return len(l) > len(prefix) && l[:len(prefix)] == prefix })
			})
		}
	}
	waitFor(t, "an answer as the streamer", starts("streamer-token "+welcome+"viewer"))

	srv.ConnectBot(t, "bot-token")
	n := 0
	waitFor(t, "an answer as the bot", func() bool {
		n++
		f.say(text(fmt.Sprint("UC", n), fmt.Sprint("viewer", n), "!rpg"))
		return starts("bot-token " + welcome)()
	})
}

// Connecting again while the chat is being read picks up at the same place: no
// line goes missing or counts twice.
func TestReconnectKeepsItsPlaceInChat(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	a := start(t, f, hub)
	// By the second page it's kept its place. Before that, it hasn't got one to keep.
	waitFor(t, "the second page", func() bool { return f.get(func(f *fakeYouTube) bool { return f.served >= 2 }) })
	const total = 300
	for i := range total {
		f.say(text("UCviewer", "viewer", fmt.Sprint(i)))
		if i%20 == 0 {
			a.Rebind("UCstreamer")
		}
		time.Sleep(time.Millisecond)
	}
	waitFor(t, "every line", func() bool { l, _ := hub.snapshot(); return len(l) >= total })
	time.Sleep(50 * time.Millisecond)
	lines, _ := hub.snapshot()
	if len(lines) != total {
		t.Fatalf("%d lines; want %d", len(lines), total)
	}
	for i, l := range lines {
		if l.Text != fmt.Sprint(i) {
			t.Fatalf("line %d = %q", i, l.Text)
		}
	}
}

// If YouTube won't take the place we kept, chat carries on from now.
func TestLostPlaceInChat(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	start(t, f, hub)
	waitFor(t, "the first page", func() bool { return f.get(func(f *fakeYouTube) bool { return f.served >= 1 }) })
	served := 0
	f.set(func(f *fakeYouTube) { f.forgot, served = true, f.served })
	waitFor(t, "a fresh start", func() bool { return f.get(func(f *fakeYouTube) bool { return !f.forgot && f.served > served }) })
	f.say(text("UCviewer", "viewer", "hi"))
	waitFor(t, "a line", func() bool { l, _ := hub.snapshot(); return len(l) == 1 })
}
