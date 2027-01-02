package server

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// Unbinding a channel leaves whoever another channel still has: because they're
// on its list, or because they spoke there.
func TestUnbindLeavesPeopleElsewhere(t *testing.T) {
	for name, there := range map[string]func(h *hub){
		"lurking": func(h *hub) { h.Presence("bob").Present("", "v", "id-v", "bob") },
		"talking": func(h *hub) { h.Deliver(line("bob", "v", "hi")) },
	} {
		t.Run(name, func(t *testing.T) {
			n := mustNetwork(t)
			defer n.Close()
			must(t, n.AddWorld(t.Context(), slow("w", tw("ann", "bob")...)))
			w, h := n.World("w"), n.hub("tw")
			goLive(n.Server, "ann", "bob")
			defer w.activity.Attach(w.chatSink())()
			h.Deliver(line("ann", "v", "!rpg"))
			there(h)
			h.Deliver(line("ann", "v", "!rpg")) // last seen in ann's
			must(t, n.Unbind(t.Context(), "w", "tw", "ann"))
			if !w.Game.IsOnline("twitch|id-v") {
				t.Fatal("offline, though bob's channel still has them")
			}
			if !w.Game.StreamEvent(game.StreamEvent{Kind: game.Cheer, Network: "tw", Channel: "bob", Amount: 100}) {
				t.Error("online, but not as bob's viewer")
			}
			must(t, n.Unbind(t.Context(), "w", "tw", "bob"))
			if w.Game.IsOnline("twitch|id-v") {
				t.Error("still online with no channel left")
			}
		})
	}
}

// Leaving one streamer's channel isn't leaving the world, under either ruleset.
// Leaving the last one is, and in classic it costs.
func TestLeavingOneOfTwoChannels(t *testing.T) {
	const viewer = "net|v"
	for _, ruleset := range []string{"stream", "classic"} {
		for _, reason := range []presence.AbsentReason{presence.Part, presence.Kick} {
			t.Run(ruleset+" "+reason.String(), func(t *testing.T) {
				n := mustNetwork(t)
				defer n.Close()
				spec := slow("w", ChannelSpec{Network: "net", Channel: "#ann", Owner: "a"}, ChannelSpec{Network: "net", Channel: "#bob", Owner: "b"})
				spec.Ruleset = ruleset
				must(t, n.AddWorld(t.Context(), spec))
				w, h := n.World("w"), n.hub("net")
				if w.activity != nil {
					defer w.activity.Attach(w.chatSink())()
				}
				ttl := func() int64 {
					sheet, err := w.Store.HGetAll(t.Context(), "rpg:p:"+viewer)
					must(t, err)
					return sheet["ttl"]
				}
				ann, bob := h.Presence("#ann"), h.Presence("#bob")
				ann.Present("", "v", "", "#ann")
				bob.Present("", "v", "", "#bob")
				h.Deliver(chat.Message{Channel: "#ann", Nick: "v", Text: "!rpg"})
				before := ttl()

				ann.Absent("", "v", "", reason)
				if !w.Game.IsOnline(viewer) || ttl() != before {
					t.Fatalf("after leaving #ann: online = %v, clock %d → %d", w.Game.IsOnline(viewer), before, ttl())
				}
				bob.Absent("", "v", "", reason)
				if w.Game.IsOnline(viewer) {
					t.Error("still online after leaving both: something they said counts for a channel they left")
				}
				if charged := ttl() > before; charged != (ruleset == "classic") {
					t.Errorf("charged for leaving altogether = %v", charged)
				}
			})
		}
	}
}

// Quitting IRC is leaving every channel on it.
func TestQuittingLeavesEveryChannel(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	must(t, n.AddWorld(t.Context(), slow("w", ChannelSpec{Network: "net", Channel: "#ann"}, ChannelSpec{Network: "net", Channel: "#bob"})))
	w, h := n.World("w"), n.hub("net")
	defer w.activity.Attach(w.chatSink())()
	for _, ch := range []string{"#ann", "#bob"} {
		h.Presence(ch).Present("", "v", "", ch)
		h.Deliver(chat.Message{Channel: ch, Nick: "v", Text: "!rpg"})
	}
	h.Presence("#ann").Absent("", "v", "", presence.Quit)
	if w.Game.IsOnline("net|v") {
		t.Error("online after quitting")
	}
	must(t, n.Unbind(t.Context(), "w", "net", "#ann"))
	if w.Game.IsOnline("net|v") {
		t.Error("unbinding a channel brought back someone who'd quit")
	}
}

// A raid needs one of the raided streamer's viewers. The boss is everyone's.
func TestRaidNeedsItsOwnViewers(t *testing.T) {
	n, w := shared(t, nil)
	goLive(n.Server, "ann", "bob")
	raid := game.StreamEvent{Kind: game.Raid, Network: "tw", Channel: "ann", Actor: "r", Count: 5}
	w.Game.Absent("tw", "annfan", "id-annfan", presence.Timeout)
	if w.Game.StreamEvent(raid) {
		t.Fatal("ann's raid raised a boss with only bob's viewer here")
	}
	n.hub("tw").Deliver(line("ann", "annfan", "!rpg"))
	if !w.Game.StreamEvent(raid) {
		t.Fatal("ann's raid raised no boss with her viewer here")
	}
}

// An event caught between a channel's unbinding and the end of its calls has no
// stream. Neither has a hero nobody can place, and that's not a match.
func TestUnboundEventRewardsNobody(t *testing.T) {
	n, w := shared(t, nil)
	for _, who := range []string{"annfan", "bobfan"} {
		w.Game.Absent("tw", who, "id-"+who, presence.Timeout)
	}
	w.Game.PresentHero("twitch|id-bobfan", "", "")
	must(t, n.Unbind(t.Context(), "shared", "tw", "ann"))
	for _, kind := range []game.StreamKind{game.Cheer, game.Raid} {
		if w.Game.StreamEvent(game.StreamEvent{Kind: kind, Network: "tw", Channel: "ann", Amount: 500, Count: 5}) {
			t.Errorf("%v from a channel that's gone did something", kind)
		}
	}
}

// linkRig is ann's runtime world, where v has a hero at level on Twitch, and the
// config's, where the same person has one at level 10 on net, and signed in.
func linkRig(t *testing.T, st store.Store, level int64) *network {
	t.Helper()
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	ctx := t.Context()
	must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
	n.hub("tw").Deliver(line("ann", "v", "!rpg"))
	must(t, n.World("ann").Store.HSet(ctx, "rpg:p:twitch|id-v", "level", level))
	n.hub("net").Deliver(line("#home", "v", "!rpg"))
	must(t, n.World("default").Store.HSet(ctx, "rpg:p:net|id-v", "level", 10))
	_, err = n.World("default").accounts.SignIn(ctx, "net|id-v", "V")
	must(t, err)
	return n
}

func onBoard(t *testing.T, w *World, key string) bool {
	t.Helper()
	top, err := w.Store.ZTop(t.Context(), "rpg:lvl", 100)
	must(t, err)
	for _, e := range top {
		if e.Member == key {
			return true
		}
	}
	return false
}

// A link made while a world is gone counts the heroes in it: the bigger side
// survives, the viewer hears what they'd lose, and the loser is off the boards
// when the world comes back.
func TestLinkingWhileAWorldIsGone(t *testing.T) {
	const twitch, irc = "twitch|id-v", "net|id-v"
	for name, c := range map[string]struct {
		level    int64
		survivor string
		retired  string // the world with the hero that goes
	}{
		"bigger hero in it":  {50, twitch, "default"},
		"smaller hero in it": {5, irc, "ann"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			n := linkRig(t, store.NewMem(), c.level)
			defer n.Close()
			accounts := n.World("default").accounts
			up, err := accounts.PlanLink(ctx, irc, twitch)
			must(t, err)
			must(t, n.RemoveWorld(ctx, "ann"))
			p, err := accounts.PlanLink(ctx, irc, twitch)
			must(t, err)
			if _, warned := p.Retire[c.retired]; p.Survivor != c.survivor || !warned || len(p.Retire) != len(up.Retire) {
				t.Fatalf("plan = %+v; with the world up it was %+v", p, up)
			}
			must(t, accounts.Link(ctx, p))
			must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
			ann := n.World("ann")
			key := ann.accounts.Resolve("tw", "id-v", "v")
			if l, ok := ann.Game.HeroLevel(key); key != c.survivor || ok != (c.retired != "ann") || ok && l != c.level {
				t.Errorf("back in ann's world as %s, with a hero = %v at level %d", key, ok, l)
			}
			if got := onBoard(t, ann, twitch); got != (c.retired != "ann") {
				t.Errorf("their Twitch hero on ann's board = %v", got)
			}
			if onBoard(t, n.World("default"), irc) != (c.retired != "default") {
				t.Error("the config world's board is wrong")
			}
		})
	}
}

// The same goes for a world that's stored but was skipped at start, and the note
// survives until some start doesn't skip it.
func TestLinkingWhileAWorldIsSkipped(t *testing.T) {
	ctx := context.Background()
	st := store.NewMem()
	linkRig(t, st, 5)
	setRuleset := func(name string) {
		var saved savedWorlds
		blob, err := st.GetStr(ctx, worldsKey)
		must(t, err)
		must(t, json.Unmarshal([]byte(blob), &saved))
		saved.Worlds[0].Ruleset = name
		out, err := json.Marshal(saved)
		must(t, err)
		must(t, st.SetStr(ctx, worldsKey, string(out)))
	}
	setRuleset("from-the-future")
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	if n.World("ann") != nil {
		t.Fatal("ann's world wasn't skipped")
	}
	accounts := n.World("default").accounts
	p, err := accounts.PlanLink(ctx, "net|id-v", "twitch|id-v")
	must(t, err)
	if _, warned := p.Retire["ann"]; !warned {
		t.Fatalf("no warning about the hero in a skipped world: %+v", p)
	}
	must(t, accounts.Link(ctx, p))
	setRuleset("stream")
	n, err = newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	if onBoard(t, n.World("ann"), "twitch|id-v") {
		t.Error("the merged hero is back on the board")
	}
}

// A viewer in two channels who speaks in one and then changes nick is still in
// both, so losing the one they spoke in leaves them in the other.
func TestLosingAChannelAfterARename(t *testing.T) {
	for name, lose := range map[string]func(*network) error{
		"left": func(n *network) error {
			n.hub("net").Presence("#ann").Absent("", "v2", "", presence.Part)
			return nil
		},
		"unbound": func(n *network) error { return n.Unbind(context.Background(), "w", "net", "#ann") },
	} {
		t.Run(name, func(t *testing.T) {
			n := mustNetwork(t)
			defer n.Close()
			must(t, n.AddWorld(t.Context(), slow("w", ChannelSpec{Network: "net", Channel: "#ann", Owner: "a"}, ChannelSpec{Network: "net", Channel: "#bob", Owner: "b"})))
			w, h := n.World("w"), n.hub("net")
			defer w.activity.Attach(w.chatSink())()
			for _, ch := range []string{"#ann", "#bob"} {
				h.Presence(ch).Present("", "v", "", ch)
			}
			h.Deliver(chat.Message{Channel: "#ann", Nick: "v", Text: "!rpg"})
			h.Rename("v", "v2")
			must(t, lose(n))
			if !w.Game.IsOnline("net|v") {
				t.Fatal("offline, though #bob still has them")
			}
			cheer := func(channel string) bool {
				return w.Game.StreamEvent(game.StreamEvent{Kind: game.Cheer, Network: "net", Channel: channel, Amount: 100})
			}
			if cheer("#ann") {
				t.Error("still counted as #ann's viewer")
			}
			if !cheer("#bob") {
				t.Error("not counted as #bob's viewer")
			}
			h.Presence("#bob").Absent("", "v2", "", presence.Part)
			if w.Game.IsOnline("net|v") {
				t.Error("still online after leaving both")
			}
		})
	}
}
