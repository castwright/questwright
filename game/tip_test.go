package game

import (
	"context"
	"testing"
)

func tip(cents int64) StreamEvent {
	return StreamEvent{Kind: Tip, Network: "net", Channel: "#chan", Amount: cents}
}

func TestTipHelpsExactlyOneHero(t *testing.T) {
	m, r, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	names := []string{"alice", "bob", "carol"}
	for _, n := range names {
		enrollOnline(m, n)
		_ = st.HSet(ctx, sheetKey("net|"+n), "ttl", 1000)
	}
	if !m.StreamEvent(tip(500)) {
		t.Fatal("the tip did nothing")
	}
	helped := 0
	for _, n := range names {
		switch s, _ := st.HGetAll(ctx, sheetKey("net|"+n)); s["ttl"] {
		case 1000:
		case 920: // 3% plus 1% per dollar
			helped++
		default:
			t.Errorf("%s: ttl = %d; want 1000 or 920", n, s["ttl"])
		}
	}
	if helped != 1 {
		t.Errorf("helped %d heroes; want one", helped)
	}
	if !r.has("a tip") {
		t.Errorf("nothing said it was a tip: %v", r.lines)
	}
}

func TestTipSizes(t *testing.T) {
	for _, c := range []struct{ cents, ttl int64 }{
		{0, 970}, // no exchange rate: the smallest tip
		{100, 960},
		{50000, 700}, // capped at 30%
	} {
		m, _, st := newMgr()
		m.SetRuleset(&Stream{})
		ctx := context.Background()
		enrollOnline(m, "alice")
		_ = st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)
		m.StreamEvent(tip(c.cents))
		if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != c.ttl {
			t.Errorf("%d cents: ttl = %d; want %d", c.cents, s["ttl"], c.ttl)
		}
	}
}

func TestTipWithNobodyToHelp(t *testing.T) {
	m, r, _ := newMgr()
	m.SetRuleset(&Stream{})
	if m.StreamEvent(tip(500)) || len(r.lines) != 0 {
		t.Errorf("a tip to an empty world did something: %v", r.lines)
	}
	classic, r, _ := newMgr()
	enrollOnline(classic, "alice")
	before := len(r.lines)
	if classic.StreamEvent(tip(500)) || len(r.lines) != before {
		t.Errorf("a classic world reacted to a tip: %v", r.lines[before:])
	}
}
