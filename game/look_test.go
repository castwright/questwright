package game

import (
	"context"
	"testing"
)

func TestLook(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	m, r := at(t, "", nil)
	look := func() string {
		t.Helper()
		f, ok := ReadFigure(ctx, m.store, key)
		c, _ := ReadChar(ctx, m.store, key)
		if !ok || f.Look != c.Look {
			t.Fatalf("on the map %q, on the sheet %q", f.Look, c.Look)
		}
		return f.Look
	}
	if look() != "" {
		t.Errorf("a new hero's look is %q", look())
	}
	const full = "skin:2 eye:0 hair:long shade:11 beard:none hat:none cloth:1 gear:0"
	said := len(r.lines)
	if _, ok := m.Act(key, ActLook, full); !ok || look() != full {
		t.Errorf("picked %q, got %q", full, look())
	}
	for _, bad := range []string{
		"hair", "hair:", "hair:Long", "hair:long hair:crop", "hair:long  hat:none", " hair:long", "hair:<b>",
		"tail:long", "skin:123", "hair:abcdefghijklm", "hair:long\n", full + " skin:1",
	} {
		if _, ok := m.Act(key, ActLook, bad); ok || look() != full {
			t.Errorf("%q was taken: %q", bad, look())
		}
	}
	if m.Act(key, ActLook, ""); look() != "" {
		t.Errorf("put back, but it's still %q", look())
	}
	if len(r.lines) != said {
		t.Errorf("chat heard about it: %q", r.lines[said:])
	}

	// A wipe takes it, and nobody without a hero can leave one behind.
	m.Act(key, ActLook, full)
	m.eraseHero(ctx, key)
	if s, _ := m.store.GetStr(ctx, lookKey(key)); s != "" {
		t.Errorf("wiped, but the look is still %q", s)
	}
	m.Act(key, ActLook, full)
	if s, _ := m.store.GetStr(ctx, lookKey(key)); s != "" {
		t.Errorf("no hero, but there's a look: %q", s)
	}
}
