package twitch

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/internal/adapter"
)

var _ adapter.Rebinder = (*Adapter)(nil)

func (f *fakeTwitch) deletions() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.deleted, " ")
}

func (f *fakeTwitch) sessionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nextID
}

func chatFrom(channel, text string) map[string]any {
	return map[string]any{
		"broadcaster_user_login": channel, "chatter_user_id": "42", "chatter_user_login": "viewer",
		"message": map[string]string{"text": text},
	}
}

// A channel joins and leaves on the connections the others are already using.
func TestRebindLeavesOthersAlone(t *testing.T) {
	f := newFakeTwitch(t)
	f.live = []string{"200"}
	f.setChatters(chatter{UserID: "42", UserLogin: "lurker"})
	hub := connectedHub()
	hub.grants["second"] = "second-token"
	a := newTestAdapter(t, f)
	run(t, a, hub)
	chat, events := f.sessionOf("bot-token"), f.sessionOf("streamer-token")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })

	hub.setChannels("Streamer", "Second")
	a.Rebind("Second")
	second := f.sessionOf("second-token")
	waitFor(t, "the new channel's subscriptions", func() bool { return strings.Count(f.subscriptions(), "@") == 18 })
	if f.sessionOf("bot-token") != chat || f.sessionOf("streamer-token") != events || f.sessionCount() != 3 {
		t.Fatalf("someone else was reconnected: %d sessions", f.sessionCount())
	}
	waitFor(t, "second live", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return strings.Contains(strings.Join(hub.live, " "), "second:true")
	})
	f.notify(chat, "c1", "channel.chat.message", chatFrom("second", "hi"))
	f.notify(events, "e1", "channel.cheer", map[string]any{"user_login": "viewer", "bits": 100})
	f.notify(second, "e2", "channel.cheer", map[string]any{"user_login": "viewer", "bits": 200})
	waitFor(t, "a line and both cheers", func() bool { l, e, _ := hub.snapshot(); return len(l) == 1 && len(e) == 2 })
	waitFor(t, "second's lurker", func() bool { _, _, p := hub.snapshot(); return strings.Contains(p, "+second:lurker") })
	a.Say("", "second", "hello")
	waitFor(t, "a line out", func() bool { return strings.Contains(f.sentLines(), "200 900 hello") })

	hub.setChannels("Streamer")
	a.Rebind("second")
	waitFor(t, "second's lurker let go", func() bool { _, _, p := hub.snapshot(); return strings.Contains(p, "-second:lurker/timeout") })
	waitFor(t, "second's chat subscriptions dropped", func() bool {
		return f.deletions() == "channel.chat.message/200 stream.online/200 stream.offline/200"
	})
	f.notify(events, "e3", "channel.cheer", map[string]any{"user_login": "viewer", "bits": 300})
	waitFor(t, "the first channel still going", func() bool { _, e, _ := hub.snapshot(); return len(e) == 3 })
	if _, _, p := hub.snapshot(); strings.Contains(p, "-streamer:") || f.sessionCount() != 3 {
		t.Fatalf("the first channel was disturbed: %s", p)
	}
}

// An adapter with nothing bound waits quietly, and picks up its first channel.
func TestRebindFromNothing(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.setChannels()
	a := newTestAdapter(t, f)
	stop := run(t, a, hub)
	time.Sleep(50 * time.Millisecond)
	if f.sessionCount() != 0 {
		t.Fatal("connected with nothing to listen to: Twitch hangs up on that")
	}
	hub.setChannels("streamer")
	a.Rebind("streamer")
	f.sessionOf("bot-token")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	hub.setChannels()
	a.Rebind("streamer")
	time.Sleep(50 * time.Millisecond)
	hub.setChannels("streamer")
	a.Rebind("streamer")
	waitFor(t, "every subscription again", func() bool { return strings.Count(f.subscriptions(), "@") == 18 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Twitch being down when someone joins doesn't cost the others anything, and
// the newcomer gets in once it's back.
func TestRebindRetriesTheLookup(t *testing.T) {
	quickRetry(t)
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.grants["second"] = "second-token"
	a := newTestAdapter(t, f)
	stop := run(t, a, hub)
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	f.mu.Lock()
	f.usersOK = false
	f.mu.Unlock()
	hub.setChannels("streamer", "second")
	a.Rebind("second")
	time.Sleep(60 * time.Millisecond)
	if f.sessionCount() != 2 {
		t.Fatal("a failed lookup reconnected someone")
	}
	f.mu.Lock()
	f.usersOK = true
	f.mu.Unlock()
	f.sessionOf("second-token")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// One streamer's event connection dying is that streamer's problem: it's
// reconnected alone.
func TestOneChannelsEventsReconnectAlone(t *testing.T) {
	quickRetry(t)
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)
	chat, events := f.sessionOf("bot-token"), f.sessionOf("streamer-token")
	f.mu.Lock()
	_ = f.sessions[events].Close()
	f.mu.Unlock()
	waitFor(t, "a new event session", func() bool { return f.sessionOf("streamer-token") != events })
	if f.sessionOf("bot-token") != chat {
		t.Fatal("chat was reconnected too")
	}

	// A revoked grant isn't worth retrying; a new one is picked up.
	f.mu.Lock()
	f.revoked["streamer-token"] = true
	_ = f.sessions[f.lastSession()].Close()
	f.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	if n := f.sessionCount(); n != 3 {
		t.Fatalf("%d sessions; a revoked grant was used again", n)
	}
}

// lastSession is the newest session's ID. Caller holds f.mu.
func (f *fakeTwitch) lastSession() string {
	return "s" + string(rune('0'+f.nextID))
}

func TestLoginsOnceEach(t *testing.T) {
	if got := strings.Join(logins([]string{"Foo", "#foo", "bar"}), " "); got != "foo bar" {
		t.Fatalf("logins = %q", got)
	}
}

// A name Twitch won't look up costs that channel, not the ones asked about with
// it: not when it's bound, and not at the next start.
func TestBadNameIsSkipped(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.grants["second"] = "second-token"
	a := newTestAdapter(t, f)
	stop := run(t, a, hub)
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	hub.setChannels("streamer", "bad!name", "second")
	a.Rebind("bad!name")
	a.Rebind("second")
	waitFor(t, "second to join", func() bool { return a.channel("second") != nil })
	if a.channel("bad!name") != nil {
		t.Error("joined a channel that can't exist")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	a = newTestAdapter(t, f)
	stop = run(t, a, hub)
	waitFor(t, "both to join on a new start", func() bool { return a.channel("streamer") != nil && a.channel("second") != nil })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Not being able to read a grant right now isn't the same as not having one.
func TestUnreadableGrantIsRetried(t *testing.T) {
	quickRetry(t)
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.grantErr = errors.New("the store is away")
	stop := run(t, newTestAdapter(t, f), hub)
	f.sessionOf("bot-token")
	time.Sleep(50 * time.Millisecond)
	hub.mu.Lock()
	hub.grantErr = nil
	hub.mu.Unlock()
	f.sessionOf("streamer-token")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// A page-only channel's chat isn't read, whether it starts that way or becomes one. The
// rest goes on: who's live, cheers and the viewer list.
func TestPageOnlyChannel(t *testing.T) {
	quickRetry(t)
	for _, conduit := range []bool{false, true} {
		f := newFakeTwitch(t)
		f.live = []string{"200"}
		f.setChatters(chatter{UserID: "42", UserLogin: "lurker"})
		hub := connectedHub()
		hub.setChannels("second")
		hub.grants["second"] = "second-token"
		hub.setPageOnly("second", true)
		a := newTestAdapter(t, f)
		a.cfg.Conduit = conduit
		run(t, a, hub)
		chats := func() int { return strings.Count(f.subscriptions(), "channel.chat.message@") }
		waitFor(t, "everything but chat", func() bool { return strings.Count(f.subscriptions(), "@") == 8 })
		waitFor(t, "live", func() bool { return hub.lastLive() == "second:true" })
		waitFor(t, "the lurker", func() bool { _, _, p := hub.snapshot(); return strings.Contains(p, "+second:lurker") })
		f.notify(f.sessionOf("second-token"), "e1", "channel.cheer", map[string]any{"user_login": "viewer", "bits": 100})
		waitFor(t, "a cheer", func() bool { _, e, _ := hub.snapshot(); return len(e) == 1 })
		if chats() != 0 {
			t.Fatalf("conduit %v: reading its chat: %s", conduit, f.subscriptions())
		}

		hub.setPageOnly("second", false)
		a.Rebind("second")
		waitFor(t, "its chat", func() bool { return chats() == 1 })
		f.mu.Lock()
		f.stuck = 1 // Twitch won't, the first time
		f.mu.Unlock()
		hub.setPageOnly("second", true)
		a.Rebind("second")
		waitFor(t, fmt.Sprintf("its chat dropped again, and nothing else (conduit %v)", conduit), func() bool { return f.deletions() == "channel.chat.message/200" })
		if chats() != 1 {
			t.Errorf("conduit %v: subscribed to its chat again: %s", conduit, f.subscriptions())
		}
	}
}

// Lines still waiting to go when a channel turns page-only don't go.
func TestPageOnlyDropsWhatWasQueued(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.setChannels("streamer", "second")
	a := newTestAdapter(t, f)
	run(t, a, hub)
	waitFor(t, "both channels", func() bool { return a.channel("streamer") != nil && a.channel("second") != nil })
	a.Say("", "second", "one")
	waitFor(t, "a line", func() bool { return strings.Contains(f.sentLines(), "200 900 one") })
	a.Say("", "second", "two") // has to wait its turn, a moment after the first
	hub.setPageOnly("second", true)
	a.Say("", "streamer", "three")
	waitFor(t, "the other channel's line", func() bool { return strings.Contains(f.sentLines(), "100 900 three") })
	if strings.Contains(f.sentLines(), "two") {
		t.Errorf("sent after it was page-only: %s", f.sentLines())
	}
}
