package twitch

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/internal/connecttest"
)

// Nothing's connected when the server starts. Signing in at /connect, in either
// order, gets chat going without a restart.
func TestConnectStartsChat(t *testing.T) {
	start := func(t *testing.T) (*fakeTwitch, *connecttest.Server) {
		f := newFakeTwitch(t)
		f.closed["100"] = true
		return f, connecttest.Start(t, "twitch", New(), fmt.Sprintf("api_url: %[1]s/helix, id_url: %[1]s, eventsub_url: ws%[2]s/ws, rate: {burst: 100, per_second: 100}",
			f.srv.URL, strings.TrimPrefix(f.srv.URL, "http")), "streamer")
	}
	allow := func(f *fakeTwitch) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.closed = nil
	}
	plays := func(t *testing.T, f *fakeTwitch) {
		t.Helper()
		waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
		f.notify(f.sessionOf("bot-token"), "m1", "channel.chat.message", chatFrom("streamer", "!rpg"))
		waitFor(t, "an answer in chat", func() bool { return strings.Contains(f.sentLines(), "100 900 welcome to the grind, viewer") })
	}
	t.Run("bot first", func(t *testing.T) {
		f, srv := start(t)
		time.Sleep(50 * time.Millisecond) // it's failed for want of a bot, and is waiting to try again
		srv.ConnectBot(t, "bot-token")
		waitFor(t, "the chat session", func() bool { return strings.Contains(f.subscriptions(), "stream.offline@bot-token") })
		if strings.Contains(f.subscriptions(), "channel.chat.message") {
			t.Fatal("reading a chat nobody granted")
		}
		allow(f)
		srv.ConnectChannel(t, "streamer-token")
		plays(t, f)
	})
	t.Run("channel first", func(t *testing.T) {
		f, srv := start(t)
		time.Sleep(50 * time.Millisecond)
		allow(f)
		srv.ConnectChannel(t, "streamer-token")
		srv.ConnectBot(t, "bot-token")
		plays(t, f)
	})
}

// Connecting a channel again when it's playing swaps its events over to the new
// grant. Its chat isn't touched, so no line goes missing or counts twice.
func TestReconnectKeepsReadingChat(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	a := newTestAdapter(t, f)
	run(t, a, hub)
	chat, events := f.sessionOf("bot-token"), f.sessionOf("streamer-token")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })

	f.notify(chat, "c1", "channel.chat.message", chatFrom("streamer", "one"))
	a.Rebind("Streamer")
	f.notify(chat, "c2", "channel.chat.message", chatFrom("streamer", "two"))
	waitFor(t, "a new event session", func() bool { return f.sessionOf("streamer-token") != events })
	waitFor(t, "its subscriptions", func() bool { return strings.Count(f.subscriptions(), "@streamer-token") == 12 })
	f.notify(chat, "c3", "channel.chat.message", chatFrom("streamer", "three"))
	waitFor(t, "three lines", func() bool { l, _, _ := hub.snapshot(); return len(l) >= 3 })
	time.Sleep(50 * time.Millisecond)
	lines, _, _ := hub.snapshot()
	if len(lines) != 3 || lines[0].Text != "one" || lines[1].Text != "two" || lines[2].Text != "three" {
		t.Errorf("lines = %+v; want each once", lines)
	}
	if n := strings.Count(f.subscriptions(), "channel.chat.message@"); n != 1 || f.deletions() != "" || f.sessionOf("bot-token") != chat {
		t.Errorf("chat was interrupted: subscribed %d times, unsubscribed %q", n, f.deletions())
	}
}

// Twitch drops the chat subscription when a streamer takes the grant back.
// Connecting again restores it.
func TestReconnectRestoresARevokedChat(t *testing.T) {
	f := newFakeTwitch(t)
	a := newTestAdapter(t, f)
	run(t, a, connectedHub())
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	f.mu.Lock()
	for k := range f.made {
		if strings.Contains(k, "channel.chat.message") {
			delete(f.made, k)
		}
	}
	f.mu.Unlock()
	a.Rebind("streamer")
	waitFor(t, "chat again", func() bool { return strings.Count(f.subscriptions(), "channel.chat.message@") == 2 })
}
