package game

import (
	"context"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

// fights plays n of alice's fights from one seed, and returns what was
// published with the sheet and the feed they left behind.
func fights(t *testing.T, class string, watched bool, n int, mon monster) ([]*Fight, map[string]int64, []FeedEvent) {
	t.Helper()
	ctx := context.Background()
	m, _, _ := newMgr()
	m.rng = rand.New(rand.NewSource(7))
	var got []*Fight
	if watched {
		m.SetPublisher(func(e Event) {
			if e.Kind == EventFight {
				got = append(got, e.Fight)
			}
		})
	}
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	if err := m.store.HSet(ctx, sheetKey(p.key), "level", 9); err != nil { // first: it makes the hero
		t.Fatal(err)
	}
	for f, v := range map[string]int64{"ttl": 90000, "str": 14, "dex": 12, "con": 13, "int": 14, "wis": 14, "cha": 14, "mx": 250, "my": 250} {
		if err := m.store.HSet(ctx, sheetKey(p.key), f, v); err != nil {
			t.Fatal(err)
		}
	}
	for range n {
		sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		m.resolveFight(ctx, p, sheet, class, mon)
	}
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	feed, _ := ReadFeed(ctx, m.store, feedCap)
	for i := range feed {
		feed[i].Ts, feed[i].Who = 0, nil // every world has its own HeroIDs
	}
	return got, sheet, feed
}

func TestFightAddsUp(t *testing.T) {
	seen := map[string]bool{}
	foes := []monster{bestiary[0], bestiary[7], {Name: "a wall", AC: 99, Atk: -40, DmgDie: 1, HP: 50, Gold: 5}, bosses[4]}
	for _, c := range append(Classes(), ClassInfo{}) {
		for _, mon := range foes {
			got, _, _ := fights(t, c.Name, true, 3, mon)
			if len(got) != 3 {
				t.Fatalf("%s against %s: %d fights published, want 3", c.Name, mon.Name, len(got))
			}
			for _, f := range got {
				seen[f.Result] = true
				if f.Foe != mon.Name || f.Boss != mon.Boss || f.FoeHP != mon.HP || f.Biome == "" {
					t.Errorf("wrong foe: %+v", f)
				}
				if f.HP <= 0 {
					continue // resolveFight is called on a downed hero only here
				}
				foe := f.FoeHP
				for i, r := range f.Rounds {
					foe -= r.Dealt
					if r.FoeHP != max(foe, 0) || r.HP < 0 || r.HP > f.MaxHP || r.Dealt < 0 || r.Taken < 0 {
						t.Fatalf("%s against %s, round %d doesn't add up: %+v", c.Name, mon.Name, i, f)
					}
				}
				last := f.Rounds[len(f.Rounds)-1]
				won, lost := last.FoeHP == 0, last.HP == 0 && last.FoeHP > 0
				if won != (f.Result == FightWon) || lost != (f.Result == FightLost) || won != (f.Gold > 0) {
					t.Errorf("%s, but it ended %+v with %d gold", f.Result, last, f.Gold)
				}
			}
		}
	}
	if len(seen) != 3 {
		t.Errorf("only saw %v", seen)
	}
}

// Watching a fight can't change it: the same dice give the same game.
func TestFightSameUnwatched(t *testing.T) {
	for _, c := range Classes() {
		_, sheet, feed := fights(t, c.Name, true, 12, bestiary[4])
		_, sheet2, feed2 := fights(t, c.Name, false, 12, bestiary[4])
		if !reflect.DeepEqual(sheet, sheet2) || !reflect.DeepEqual(feed, feed2) {
			t.Errorf("%s: watched and unwatched games differ", c.Name)
		}
	}
}

func TestFightUnderground(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newMgr()
	var got []*Fight
	m.SetPublisher(func(e Event) {
		if e.Kind == EventFight {
			got = append(got, e.Fight)
		}
	})
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	_ = m.store.HSet(ctx, sheetKey(p.key), "level", 3)
	_ = m.store.HSet(ctx, sheetKey(p.key), "dgn", 1)
	_ = m.store.SetStr(ctx, dungeonKey(p.key), dungeonNames[0])
	m.dungeonTick(ctx, p)
	if len(got) != 1 || !got[0].Boss || got[0].Dungeon != dungeonNames[0] {
		t.Fatalf("the lord's fight = %+v", got)
	}
}

// A page acts a fight out before it says how it went, so it has to hear of the
// fight first.
func TestFightComesBeforeItsNews(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newMgr()
	m.rng = rand.New(rand.NewSource(7))
	var got []string
	m.SetPublisher(func(e Event) { got = append(got, e.Kind) })
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	_ = m.store.HSet(ctx, sheetKey(p.key), "level", 9)
	viper := monster{Name: "a wyvern", AC: 5, Atk: 40, DmgDie: 1, HP: 9, Gold: 5} // leaves you poisoned
	for name, mon := range map[string]monster{
		"won": {Name: "a rat", AC: 1, HP: 1, Gold: 5}, "poisoned": viper, "a boss": {Name: "Test", Boss: true, AC: 1, HP: 1, Gold: 5},
		"lost": {Name: "a wall", AC: 99, Atk: 40, DmgDie: 900, HP: 50}, "fled": {Name: "a wall", AC: 99, Atk: -40, DmgDie: 1, HP: 50},
	} {
		got = nil
		sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		sheet["dmg"], sheet["poison"] = 0, 0
		_ = m.store.HSet(ctx, sheetKey(p.key), "poison", 0)
		m.resolveFight(ctx, p, sheet, "", mon)
		if len(got) == 0 || got[0] != EventFight || slices.Contains(got[1:], EventFight) {
			t.Errorf("%s: sent %v; want one fight, first", name, got)
		}
		if name != "fled" && !slices.Contains(got, EventFeed) {
			t.Errorf("%s: sent %v; want news of it too", name, got)
		}
	}
}
