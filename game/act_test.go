package game

import (
	"context"
	"strings"
	"testing"
)

// at is a new world with alice standing in a town of that kind.
func at(t *testing.T, service string, sheet map[string]int64) (*Manager, *recorder) {
	t.Helper()
	m, r, _ := newMgr()
	m.Handle(chanMsg("alice", "!rpg"))
	put := map[string]int64{"level": 9}
	for _, tn := range towns {
		if tn.Service == service {
			put["mx"], put["my"] = int64(tn.X), int64(tn.Y)
		}
	}
	if service == "" {
		put["mx"], put["my"] = 1, 1
	}
	for f, v := range sheet {
		put[f] = v
	}
	for f, v := range put {
		if err := m.store.HSet(context.Background(), sheetKey("net|alice"), f, v); err != nil {
			t.Fatal(err)
		}
	}
	return m, r
}

// What's on offer has to be true: every offer works, unless it says it won't.
func TestOffersAreTrue(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	seen := map[string]bool{}
	for _, service := range []string{"", "inn", "market", "temple"} {
		for _, sheet := range []map[string]int64{
			{"gold": 0},
			{"gold": 9000, "pots": 1},
			{"gold": 9000, "dmg": 5, "pots": 1},
			{"gold": 9000, "poison": 3, "pots": 1},
			{"gold": 9000, "dmg": 9999, "bless": 2},
			{"gold": 900, itemField("ring"): 3, itemField("boots"): 50, itemField("helm"): 8, rarityField("helm"): 4, itemField("charm"): 9, rarityField("charm"): 2},
		} {
			first, _ := at(t, service, sheet)
			for _, o := range ReadOffers(ctx, first.store, key) {
				m, r := at(t, service, sheet) // each from the same start
				before, chat := itemsAnd(m, key), len(r.lines)
				said, ok := m.Act(key, o.Do, o.What)
				if !ok || said == "" {
					t.Fatalf("%+v isn't something to do", o)
				}
				after := itemsAnd(m, key)
				if did := before != after; did != (o.No == "") {
					t.Errorf("%s with %v: offered %+v, and it said %q", service, sheet, o, said)
				}
				s, _ := m.store.HGetAll(ctx, sheetKey(key))
				if paid := sheet["gold"] - s["gold"]; o.No == "" && paid != o.Price {
					t.Errorf("%+v cost %d", o, paid)
				}
				for _, l := range r.lines[chat:] {
					if !strings.Contains(l, "earns a feat") {
						t.Errorf("%+v said %q in chat", o, l)
					}
				}
				seen[o.Do] = true
			}
		}
	}
	for _, do := range []string{ActQuaff, ActRest, ActBuy, ActEnchant, ActBless, ActRevive} {
		if !seen[do] {
			t.Errorf("%s was never on offer", do)
		}
	}
}

// itemsAnd is everything about a hero an offer could change, to compare.
func itemsAnd(m *Manager, key string) string {
	c, _ := ReadChar(context.Background(), m.store, key)
	var b strings.Builder
	for _, i := range c.Items {
		b.WriteString(i.Slot + i.Rarity + dur(i.Level))
	}
	return b.String() + dur(c.HP) + dur(c.Gold) + dur(c.Draughts) + c.Mount + strings.Repeat("p", boolInt(c.Poisoned)) + strings.Repeat("b", boolInt(c.Blessed))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestActTravel(t *testing.T) {
	m, r := at(t, "", nil)
	n := len(r.lines)
	if said, ok := m.Act("net|alice", ActTravel, "quietford"); !ok || said != "alice sets out for Quietford." {
		t.Errorf("said %q, %v", said, ok)
	}
	c, _ := ReadChar(context.Background(), m.store, "net|alice")
	if !strings.Contains(c.Location, "Quietford") {
		t.Errorf("location %q", c.Location)
	}
	for _, bad := range []string{"", "Nowhere"} {
		if said, _ := m.Act("net|alice", ActTravel, bad); !strings.Contains(said, "towns: ") {
			t.Errorf("travel to %q said %q", bad, said)
		}
	}
	if _, ok := m.Act("net|alice", "reset", ""); ok {
		t.Error("the page can do something it shouldn't")
	}
	if said, _ := m.Act("net|nobody", ActRest, ""); !strings.Contains(said, "not playing") {
		t.Errorf("nobody rested: %q", said)
	}
	if len(ReadOffers(context.Background(), m.store, "net|nobody")) != 0 {
		t.Error("offers for nobody")
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
}
