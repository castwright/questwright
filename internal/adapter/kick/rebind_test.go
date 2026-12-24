package kick

import (
	"net/http"
	"testing"
	"time"
)

func says(broadcaster int64, text string) map[string]any {
	m := chatMsg(42, "viewer", text)
	m["broadcaster"] = map[string]any{"user_id": broadcaster}
	return m
}

// A channel being set up, however slowly, doesn't cost the others a webhook.
func TestRebindLeavesOthersAlone(t *testing.T) {
	f := newFakeKick(t)
	hold := make(chan struct{})
	f.hold = map[string]chan struct{}{"second-token": hold}
	a, hub := newAdapter(t, f, true), streamerHub()
	hub.grants["second"] = "second-token"
	running(t, a, hub)
	hook := a.Webhook()
	heard := func(id string, from int64, want int) {
		t.Helper()
		if code := post(t, hook, id, "chat.message.sent", time.Now(), says(from, id), false); code != http.StatusOK {
			t.Fatalf("webhook %s = %d", id, code)
		}
		if lines, _ := hub.snapshot(); len(lines) != want {
			t.Fatalf("after %s: %d lines; want %d", id, len(lines), want)
		}
	}

	hub.setChannels("Streamer", "Second")
	a.Rebind("Second")
	time.Sleep(30 * time.Millisecond)
	heard("while second is being set up", 100, 1)
	close(hold)
	waitFor(t, "second to join", func() bool { return a.plays("second") })
	heard("from second", 200, 2)
	a.Say("kick", "second", "hello")
	waitFor(t, "a line out", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sent) == 1 })

	hub.setChannels("Streamer")
	a.Rebind("second")
	waitFor(t, "second to leave", func() bool { return !a.plays("second") })
	heard("from second, gone", 200, 2)
	heard("from the first, still here", 100, 3)
}

// A new grant takes over without a gap, and a grant that's gone or someone
// else's stops the channel.
func TestRebindFollowsTheGrant(t *testing.T) {
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	running(t, a, hub)
	first := a.at("streamer")
	a.Rebind("streamer")
	waitFor(t, "a fresh start", func() bool { c := a.at("streamer"); return c != nil && c != first })
	hub.setGrant("streamer", "other-token")
	a.Rebind("streamer")
	waitFor(t, "the wrong account's grant to stop it", func() bool { return !a.plays("streamer") })
}

// With no bot account the streamers are the senders, so their lines are ours,
// for the ones who join later too.
func TestRebindSkipsNewStreamersOwnLines(t *testing.T) {
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	hub.bot = ""
	hub.grants["second"] = "second-token"
	running(t, a, hub)
	hub.setChannels("streamer", "second")
	a.Rebind("second")
	waitFor(t, "second to join", func() bool { return a.plays("second") })
	m := says(200, "our own reply")
	m["sender"] = map[string]any{"user_id": 200, "username": "Second"}
	post(t, a.Webhook(), "own", "chat.message.sent", time.Now(), m, false)
	if lines, _ := hub.snapshot(); len(lines) != 0 {
		t.Fatalf("heard ourselves: %+v", lines)
	}
}

// Kick not answering isn't the end of a channel: a new one gets in once it
// does, and one that was playing goes on meanwhile.
func TestRebindRetries(t *testing.T) {
	old := retryAfter
	retryAfter = 20 * time.Millisecond
	defer func() { retryAfter = old }()
	f := newFakeKick(t)
	f.down = map[string]bool{"second-token": true}
	a, hub := newAdapter(t, f, true), streamerHub()
	hub.grants["second"] = "second-token"
	hub.setChannels("streamer", "second")
	t.Run("run", func(t *testing.T) {
		running(t, a, hub)
		f.mu.Lock()
		f.down["streamer-token"] = true
		f.mu.Unlock()
		a.Rebind("streamer")
		time.Sleep(60 * time.Millisecond)
		if !a.plays("streamer") || a.plays("second") {
			t.Fatal("want the first channel playing on its old grant, and second still out")
		}
		f.mu.Lock()
		f.down = nil
		f.mu.Unlock()
		waitFor(t, "second to join", func() bool { return a.plays("second") })
	})
}

func (a *Adapter) at(slug string) *channel {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chans[slug]
}

func (a *Adapter) plays(slug string) bool { return a.at(slug) != nil }

// A streamer who changed their slug keeps their Kick ID, so taking the old slug
// out mustn't take the new one with it.
func TestUnbindingAnOldSlugKeepsTheNewOne(t *testing.T) {
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	hub.grants["renamed"] = "streamer-token"
	running(t, a, hub)
	hub.setChannels("streamer", "renamed")
	a.Rebind("renamed")
	waitFor(t, "the new slug to join", func() bool { return a.plays("renamed") })
	hub.setChannels("renamed")
	a.Rebind("streamer")
	waitFor(t, "the old slug to leave", func() bool { return !a.plays("streamer") })
	post(t, a.Webhook(), "m1", "chat.message.sent", time.Now(), says(100, "hi"), false)
	if lines, _ := hub.snapshot(); len(lines) != 1 || lines[0].Channel != "renamed" {
		t.Fatalf("lines = %+v; want one from the new slug", lines)
	}
}
