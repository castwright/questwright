package game

import (
	"context"
	"testing"
)

// place a player at a market town (Lurk Harbor) so town-gated services work.
func atMarket(st interface {
	HSet(context.Context, string, string, int64) error
}, key string) {
	ctx := context.Background()
	for _, t := range towns {
		if t.Service == "market" {
			st.HSet(ctx, sheetKey(key), "mx", int64(t.X))
			st.HSet(ctx, sheetKey(key), "my", int64(t.Y))
			return
		}
	}
}

func TestBuyAndQuaffPotion(t *testing.T) {
	m, r, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	st.HSet(ctx, sheetKey("net|alice"), "level", 10)
	st.HSet(ctx, sheetKey("net|alice"), "gold", 1000)
	atMarket(st, "net|alice")

	m.Handle(chanMsg("alice", "!rpg buy potion"))
	if !r.has("buys a healing draught") {
		t.Fatalf("buy potion failed: %q", r.last())
	}
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["pots"] != 1 {
		t.Fatalf("pots = %d; want 1", s["pots"])
	}

	// hurt alice, then quaff from anywhere (move her off the town first).
	st.HSet(ctx, sheetKey("net|alice"), "mx", 5)
	st.HSet(ctx, sheetKey("net|alice"), "my", 5)
	st.HSet(ctx, sheetKey("net|alice"), "dmg", 999) // downed
	m.Handle(chanMsg("alice", "!rpg quaff"))
	if !r.has("restored to full HP") {
		t.Fatalf("quaff should heal: %q", r.last())
	}
	s, _ := st.HGetAll(ctx, sheetKey("net|alice"))
	if s["pots"] != 0 || s["dmg"] != 0 {
		t.Fatalf("after quaff pots=%d dmg=%d; want 0/0", s["pots"], s["dmg"])
	}
}

func TestQuaffWithNoPotions(t *testing.T) {
	m, r, _ := newMgr()
	m.Handle(chanMsg("alice", "!rpg"))
	m.Handle(chanMsg("alice", "!rpg quaff"))
	if !r.has("no healing draughts") {
		t.Fatalf("quaff with empty pack should warn, got %q", r.last())
	}
}

// A knocked-out hero on stream drinks one draught and is back up the same tick.
// Without one, or on classic, they lie there and mend.
func TestDownedHeroDrinks(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name           string
		rules          Ruleset
		dmg, pots      int64
		left           int64
		up, drank, ill bool
	}{
		{"stream", &Stream{}, 9999, 2, 1, true, true, false},
		{"last one", &Stream{}, 9999, 1, 0, true, true, false},
		{"empty pack", &Stream{}, 9999, 0, 0, false, false, true},
		{"only hurt", &Stream{}, 100, 2, 2, true, false, true},
		{"classic", Classic{}, 9999, 2, 2, false, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := paceWorld(1, c.rules)
			p := m.snapshot()[0]
			for f, v := range map[string]int64{"level": 50, "ttl": 100000, "dmg": c.dmg, "pots": c.pots, "poison": 3} {
				_ = m.store.HSet(ctx, sheetKey(p.key), f, v)
			}
			m.drinkIfDowned(ctx, p)
			sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
			if sheet["pots"] != c.left || isDowned(sheet, "") == c.up || poisoned(sheet) != c.ill {
				t.Errorf("pots %d, downed %v, poisoned %v; want %d, %v, %v",
					sheet["pots"], isDowned(sheet, ""), poisoned(sheet), c.left, !c.up, c.ill)
			}
			if got := m.out.(*recorder).has("drinks a healing draught"); got != c.drank {
				t.Errorf("said so = %v; want %v", got, c.drank)
			}
		})
	}
}

// The tick is what gets them up, and a level's progress carries on with it.
func TestTickGetsDownedHeroUp(t *testing.T) {
	ctx := context.Background()
	m, _ := paceWorld(1, &Stream{})
	key := m.snapshot()[0].key
	for f, v := range map[string]int64{"level": 50, "ttl": 1000000, "dmg": 9999, "pots": 50} {
		_ = m.store.HSet(ctx, sheetKey(key), f, v)
	}
	m.Tick()
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(key)); isDowned(sheet, "") || sheet["pots"] >= 50 {
		t.Errorf("after a tick: downed %v with %d draughts; want up, one fewer", isDowned(sheet, ""), sheet["pots"])
	}
}
