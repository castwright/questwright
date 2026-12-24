package game

import (
	"context"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/presence"
)

// whereRecorder keeps where each line was said.
type whereRecorder struct{ lines []string }

func (r *whereRecorder) Say(_, channel, text string)    { r.lines = append(r.lines, channel+" "+text) }
func (r *whereRecorder) Action(_, channel, text string) { r.lines = append(r.lines, channel+" "+text) }

// sharedWorld is one world with two streamers: ann's hero idles in #ann, bob's
// in #bob, and the streamer behind each channel is its name.
func sharedWorld(t *testing.T) (*Manager, *whereRecorder) {
	t.Helper()
	m, _, _ := newMgr()
	r := &whereRecorder{}
	m.out = r
	m.SetRuleset(&Stream{})
	m.SetStreams(func(_, channel string) string { return strings.TrimPrefix(channel, "#") })
	for _, n := range []string{"ann", "bob"} {
		m.Handle(chat.Message{Network: "net", Channel: "#" + n, Nick: n, Text: "!rpg"})
		_ = m.store.HSet(context.Background(), sheetKey("net|"+n), "ttl", 1_000_000)
	}
	r.lines = nil
	return m, r
}

// One streamer's event helps their own viewers and is only talked about in
// their own chat, whoever gets the reward.
func TestSharedWorldKeepsEventsWithTheirStreamer(t *testing.T) {
	ctx := context.Background()
	for _, ev := range []StreamEvent{
		{Kind: Sub, Count: 1}, {Kind: Gift, Count: 5}, {Kind: Cheer, Amount: 500}, {Kind: Tip, Amount: 500},
		{Kind: Sub, Count: 1, Actor: "bob"}, // bob idles in #bob, and subs to ann
	} {
		m, r := sharedWorld(t)
		ev.Network, ev.Channel = "net", "#ann"
		before, _ := m.store.HGetAll(ctx, sheetKey("net|bob"))
		for range 20 {
			if !m.StreamEvent(ev) {
				t.Fatalf("%+v did nothing", ev)
			}
		}
		for _, l := range r.lines {
			if !strings.HasPrefix(l, "#ann ") {
				t.Errorf("%v from #ann was announced elsewhere: %q", ev.Kind, l)
			}
		}
		if after, _ := m.store.HGetAll(ctx, sheetKey("net|bob")); ev.Actor == "" && after["ttl"] != before["ttl"] {
			t.Errorf("%v from #ann moved bob's hero", ev.Kind)
		}
	}
}

// With none of the streamer's viewers here, there's nobody to help: someone
// else's viewers don't stand in.
func TestSharedWorldEventWithNobodyWatching(t *testing.T) {
	m, r := sharedWorld(t)
	m.Absent("net", "ann", "", presence.Timeout)
	if m.StreamEvent(StreamEvent{Kind: Tip, Network: "net", Channel: "#ann", Amount: 500}) || len(r.lines) != 0 {
		t.Fatalf("a tip to an empty stream did something: %v", r.lines)
	}
}

// Leaving a channel takes its people offline for free and leaves the rest,
// including anyone who has the game open.
func TestLeaveChannel(t *testing.T) {
	m, _ := sharedWorld(t)
	ctx := context.Background()
	m.SetRuleset(Classic{})
	before, _ := m.store.HGetAll(ctx, sheetKey("net|ann"))
	m.PresentHero("net|bob", "net", "#ann")
	m.LeaveChannel("net", "#ANN", nil)
	if _, ok := m.onlinePlayer("net", "ann", ""); ok {
		t.Error("ann is still online in a channel the world left")
	}
	if after, _ := m.store.HGetAll(ctx, sheetKey("net|ann")); after["ttl"] != before["ttl"] {
		t.Error("leaving a channel cost ann time")
	}
	m.LeaveChannel("net", "#bob", nil)
	left := m.snapshot()
	if len(left) != 1 || !left[0].web || left[0].channel != "" {
		t.Fatalf("roster = %+v; want bob's tab, with nowhere to announce", left)
	}
}

// A hero with two linked identities is here through both. In a shared world,
// parting on one network costs nothing while the other still has them.
func TestSharedWorldPartWhileElsewhere(t *testing.T) {
	ctx := context.Background()
	for _, shared := range []bool{true, false} {
		m, _, _ := newMgr()
		m.resolve = func(_, _, _ string) string { return "hero" }
		if shared {
			m.SetStreams(func(_, channel string) string { return channel })
		}
		m.Handle(chat.Message{Network: "irc", Channel: "#ann", Nick: "v", Text: "!rpg"})
		m.Present("tw", "v", "", "bob")
		ttl := func() int64 { s, _ := m.store.HGetAll(ctx, sheetKey("hero")); return s["ttl"] }
		before := ttl()
		m.Absent("irc", "v", "", presence.Part)
		if free := ttl() == before; free != shared {
			t.Errorf("shared = %v: parting was free = %v", shared, free)
		}
		if !m.IsOnline("hero") {
			t.Error("offline, though still in bob's chat")
		}
		before = ttl()
		m.Absent("tw", "v", "", presence.Part)
		if ttl() == before {
			t.Error("leaving altogether was free")
		}
	}
}
