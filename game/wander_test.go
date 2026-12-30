package game

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Ten minutes in somebody new's stream gets a welcome, once. Where a hero started
// doesn't, and neither does looking in.
func TestWanderingIsWelcomed(t *testing.T) {
	ctx := context.Background()
	m, r := sharedWorld(t)
	now := m.now()
	m.now = func() time.Time { return now }
	sheet := func() map[string]int64 { s, _ := m.store.HGetAll(ctx, sheetKey("net|ann")); return s }
	stay := func(stream string, d time.Duration) (gold int64) {
		t.Helper()
		before := sheet()["gold"]
		m.Present("net", "ann", "", "#"+stream)
		m.wanderTick(ctx)
		now = now.Add(d)
		m.wanderTick(ctx)
		m.wanderTick(ctx)
		return sheet()["gold"] - before
	}
	want := welcomeGold(0)
	for i, c := range []struct {
		stream  string
		d       time.Duration
		gold    int64
		streams int64
	}{
		{"ann", wanderStay, 0, 1},
		{"bob", wanderStay - time.Second, 0, 1},
		{"ann", wanderStay, 0, 1},
		{"bob", wanderStay, want, 2},
		{"ann", wanderStay, 0, 2},
		{"bob", wanderStay, 0, 2},
		{"cat", wanderStay, want, 3},
	} {
		if got := stay(c.stream, c.d); got != c.gold || sheet()["streams"] != c.streams {
			t.Errorf("%d: %v in #%s got %dg, %d streams; want %d, %d", i, c.d, c.stream, got, sheet()["streams"], c.gold, c.streams)
		}
	}
	if sheet()["feats"]&wandererFeat == 0 || sheet()["feats"]&wanderstar != 0 {
		t.Errorf("feats after 3 streams: %v", featList(sheet()["feats"]))
	}
	for i := range 7 {
		stay(fmt.Sprintf("more%d", i), wanderStay)
	}
	if c, _ := ReadChar(ctx, m.store, "net|ann"); c.Streams != 10 || !strings.Contains(strings.Join(c.Feats, ","), "Known Everywhere") {
		t.Errorf("after 10: %d streams, %v", c.Streams, c.Feats)
	}
	if s, _ := m.store.HGetAll(ctx, sheetKey("net|bob")); s["gold"] != 0 {
		t.Error("bob was paid for staying home")
	}
	for _, l := range r.lines {
		if strings.Contains(l, "welcome") && !strings.HasPrefix(l, "#ann") && !strings.Contains(l, "ann is new") {
			t.Errorf("told in the wrong place: %q", l)
		}
	}

	has := func() string {
		return m.featsStatus(chanMsg("bob", "!rpg feats bob"), []string{"!rpg", "feats", "ann"})
	}
	if !strings.Contains(has(), "/14)") && !strings.Contains(has(), "/13)") { // 13 out of season
		t.Errorf("feats here: %q", has())
	}

	m.wipeChar(ctx, "net|ann")
	if been, _ := m.store.HGetAll(ctx, beenKey("net|ann")); len(been) != 0 {
		t.Errorf("wiped, and still been to %v", been)
	}
}

// With one streamer there's nowhere to wander, and classic pays nobody for watching.
func TestNoWanderingInOtherWorlds(t *testing.T) {
	ctx := context.Background()
	for _, classic := range []bool{true, false} {
		m, _ := sharedWorld(t)
		now := m.now()
		m.now = func() time.Time { return now }
		if classic {
			m.SetRuleset(Classic{})
		} else {
			m.SetStreams(nil)
		}
		for range 3 {
			m.wanderTick(ctx)
			now = now.Add(wanderStay)
		}
		if s, _ := m.store.HGetAll(ctx, sheetKey("net|ann")); s["streams"] != 0 {
			t.Errorf("classic %v: %d streams", classic, s["streams"])
		}
	}
}

// An open tab isn't a visit: which stream it goes with is only a guess.
func TestAnOpenTabIsntAVisit(t *testing.T) {
	ctx := context.Background()
	m, _ := sharedWorld(t)
	now := m.now()
	m.now = func() time.Time { return now }
	m.Enlist("web|1", "net", "carl")
	for _, stream := range []string{"#ann", "#bob"} {
		m.PresentHero("web|1", "net", stream)
		m.wanderTick(ctx)
		now = now.Add(wanderStay)
		m.wanderTick(ctx)
	}
	if s, _ := m.store.HGetAll(ctx, sheetKey("web|1")); s["streams"] != 0 || s["gold"] != 0 {
		t.Errorf("paid for %d streams, %dg", s["streams"], s["gold"])
	}
}
