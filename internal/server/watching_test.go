package server

import (
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/presence"
)

// A hero is online while whoever plays it is in the chat of a streamer who's live.
func TestChatCountsWhileItsStreamerIsLive(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	must(t, n.AddWorld(t.Context(), slow("w", tw("ann", "bob")...)))
	w, h := n.World("w"), n.hub("tw")
	defer w.activity.Attach(w.chatSink())()
	const v = "twitch|id-v"
	on := func(when string, want bool) {
		t.Helper()
		if got := w.Game.IsOnline(v); got != want {
			t.Errorf("%s: online = %v; want %v", when, got, want)
		}
	}
	h.Presence("ann").Present("", "v", "id-v", "ann")
	h.Deliver(line("ann", "v", "!rpg"))
	on("nobody live", false)
	if said := n.tw.saidTo("ann"); !strings.Contains(said, "welcome") || !strings.Contains(said, "resting until") {
		t.Errorf("off air, a new player is told %q", said)
	}
	h.Live("bob", true)
	on("only bob live, in ann's chat", false)
	h.Live("ann", true)
	on("ann goes live", true)
	h.Presence("bob").Present("", "v", "id-v", "bob")
	h.Live("ann", false)
	on("ann's over, in bob's chat too", true)
	h.Deliver(line("ann", "v", "!rpg")) // typing in an offline chat doesn't take them out of a live one
	on("typed in ann's while watching bob", true)
	h.Presence("bob").Absent("", "v", "", presence.Timeout)
	on("left bob's", false)
	h.Live("ann", true)
	on("ann's back", true)
	h.Live("ann", false)
	on("ann's over", false)
	h.Deliver(line("ann", "v", "!rpg"))
	on("asked off air", false)
	if said := n.tw.saidTo("ann"); !strings.Contains(said, "level 0") {
		t.Errorf("!rpg off air says %q", said)
	}
}

// Nobody lists who's in chat on Kick or YouTube, so there it's what people say. A word
// in an offline chat doesn't take them out of the live one.
func TestTalkingInTwoChats(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	must(t, n.AddWorld(t.Context(), slow("w", tw("ann", "bob")...)))
	w, h := n.World("w"), n.hub("tw")
	defer w.activity.Attach(w.chatSink())()
	h.Live("bob", true)
	h.Deliver(line("bob", "v", "!rpg"))
	h.Deliver(line("ann", "v", "is ann on tonight?"))
	if !w.Game.IsOnline("twitch|id-v") {
		t.Error("asking in ann's offline chat took them out of bob's")
	}
}

// Going offline because a stream ended is free, and time off air is no time at all.
func TestNoLevelsOffAir(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	spec := slow("w", tw("ann")...)
	spec.Interval = 10 * time.Second
	must(t, n.AddWorld(t.Context(), spec))
	w, h := n.World("w"), n.hub("tw")
	h.Presence("ann").Present("", "v", "id-v", "ann")
	h.Deliver(line("ann", "v", "!rpg"))
	ttl := func() int64 {
		sheet, err := w.Store.HGetAll(t.Context(), "rpg:p:twitch|id-v")
		must(t, err)
		return sheet["ttl"]
	}
	was := ttl()
	for range 20 {
		w.recount()
		w.Game.Tick()
	}
	if ttl() != was {
		t.Errorf("off air, the clock went from %d to %d", was, ttl())
	}
	h.Live("ann", true)
	w.Game.Tick()
	if was = ttl(); was >= 3600000 {
		t.Errorf("live, the clock's still at %d", was)
	}
	h.Live("ann", false)
	if ttl() != was {
		t.Errorf("the stream ending cost something: %d, was %d", ttl(), was)
	}
}

// Any of a streamer's channels being live will do: theirs on YouTube or IRC count
// while they're on Twitch. And live: always doesn't wait for anyone.
func TestChatCountsAcrossAStreamersChannels(t *testing.T) {
	n, w := shared(t, nil)
	n.hub("net").Deliver(line("#ann", "ircfan", "!rpg"))
	for _, c := range []struct {
		channel  string
		live, on bool
	}{{"bob", true, false}, {"ann", true, true}, {"ann", false, false}} {
		n.hub("tw").Live(c.channel, c.live)
		n.hub("net").Deliver(line("#ann", "ircfan", "!rpg"))
		got := strings.Contains(strings.Join(w.Game.Online(), " "), "ircfan")
		if got != c.on {
			t.Errorf("%s live = %v: online = %v", c.channel, c.live, got)
		}
	}
}

func TestChatAlwaysCountsWithNothingToWaitFor(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	n.hub("net").Deliver(line("#home", "idler", "!rpg")) // IRC only
	if len(n.World("default").Game.Online()) != 1 {
		t.Error("an IRC world waits for a stream")
	}
	must(t, n.AddWorld(t.Context(), slow("ann", tw("ann")...)))
	g := n.World("ann").Game
	n.hub("tw").Presence("ann").Present("", "v", "id-v", "ann")
	n.hub("tw").Deliver(line("ann", "v", "!rpg"))
	for _, always := range []bool{true, false, true} {
		must(t, n.SetWorldRules(t.Context(), "ann", always, false))
		if got := g.IsOnline("twitch|id-v"); got != always {
			t.Errorf("always live %v: online = %v", always, got)
		}
	}
}
