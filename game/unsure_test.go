package game

import (
	"context"
	"testing"
)

// A resolver that can't tell who someone is says "". Nothing should come of
// what they do: no hero for nobody, and nobody else's hero touched.
func TestNothingHappensForSomeoneWhoCantBeResolved(t *testing.T) {
	ctx := context.Background()
	m, r, st := newMgr()
	m.resolve = func(_, _, _ string) string { return "" }

	for _, text := range []string{"!rpg", "!rpg status", "!rpg align good", "!rpg guild create x", "!rpg give bob 5"} {
		m.Handle(chanMsg("bob", text))
		if !r.has("unreachable right now") {
			t.Errorf("%s: said %q", text, r.lines)
		}
		r.lines = nil
	}
	m.Present("net", "bob", "", "#chan")
	m.Handle(chanMsg("bob", "hello"))
	if sheet, _ := st.HGetAll(ctx, sheetKey("")); len(sheet) != 0 {
		t.Errorf("a hero for nobody: %v", sheet)
	}
	if len(m.snapshot()) != 0 {
		t.Errorf("online: %+v", m.snapshot())
	}
	if keys := m.named(ctx, "net", "bob"); len(keys) != 0 {
		t.Errorf("bob could be %q", keys)
	}
	if p, ok := m.streamTarget(ctx, StreamEvent{Network: "net", Channel: "#chan", Actor: "bob"}); ok {
		t.Errorf("a stream event rewards %+v", p)
	}
}

// It can work for the first look and not the next one.
func TestAHeroIsntMadeForNobody(t *testing.T) {
	m, _, st := newMgr()
	keys := []string{"net|bob", ""}
	m.resolve = func(_, _, _ string) string {
		key := keys[0]
		if len(keys) > 1 {
			keys = keys[1:]
		}
		return key
	}
	m.Handle(chanMsg("bob", "!rpg"))
	m.Handle(chanMsg("bob", "!rpg"))
	if sheet, _ := st.HGetAll(context.Background(), sheetKey("")); len(sheet) != 0 {
		t.Errorf("a hero for nobody: %v", sheet)
	}
}

// Somebody has just left the account, and it might be this one.
func TestRecheckTakesWhoeverItCantTellOffline(t *testing.T) {
	m, _, _ := newMgr()
	key := "acct"
	m.resolve = func(_, _, _ string) string { return key }
	enrollOnline(m, "bob")
	key = ""
	m.Recheck("acct")
	if len(m.snapshot()) != 0 {
		t.Errorf("online: %+v", m.snapshot())
	}
}
