package game

import (
	"context"
	"slices"
	"testing"
)

// On stream a high level mostly meets foes near their own size, and still meets
// the odd small one, so the field guide can be finished.
func TestWildFoe(t *testing.T) {
	const n = 2000
	small := func(rules Ruleset, level int64) (count int, seen map[string]bool) {
		m, _ := paceWorld(1, rules)
		seen = map[string]bool{}
		for range n {
			mon := m.wildFoe(level, "plains")
			if seen[mon.Name] = true; mon.MinLvl < toughest-nearFoe {
				count++
			}
		}
		return count, seen
	}
	few, seen := small(&Stream{}, 78)
	if few == 0 || few > n/8 || !seen["a giant rat"] {
		t.Errorf("stream: %d of %d were small (a rat: %v); want a few", few, n, seen["a giant rat"])
	}
	if many, _ := small(Classic{}, 78); many < n/3 {
		t.Errorf("classic: %d of %d were small; want them as likely as any", many, n)
	}
	if low, _ := small(&Stream{}, 0); low != n {
		t.Errorf("level 0 met %d foes too big for them", n-low)
	}
}

// wildFoe draws until it gets a foe near the hero's level, so a level and terrain
// with none would hang the world.
func TestWildFoeAlwaysHasOne(t *testing.T) {
	terrain := map[string]bool{"": true}
	for _, mon := range bestiary {
		terrain[mon.Biome] = true
	}
	for level := range toughest + 1 {
		for biome := range terrain {
			if !slices.ContainsFunc(bestiary, func(mon monster) bool {
				return mon.MinLvl <= level && mon.MinLvl >= level-nearFoe && (mon.Biome == "" || mon.Biome == biome)
			}) {
				t.Errorf("level %d in %q has no foe near its level", level, biome)
			}
		}
	}
}

func TestGrown(t *testing.T) {
	for _, mon := range append(append([]monster{}, bestiary...), bosses...) {
		if got := mon.grown(toughest); got != mon {
			t.Errorf("%s grew at level %d: %+v", mon.Name, toughest, got)
		}
		if got := mon.grown(78); got.HP <= mon.HP || got.DmgDie <= mon.DmgDie || got.Gold != mon.Gold {
			t.Errorf("%s at 78 = %+v", mon.Name, got)
		}
	}
}

// A high level's fights cost them something, and they still win nearly all of them.
func TestStreamFightsBite(t *testing.T) {
	ctx := context.Background()
	fights := func(rules Ruleset) (lost, cost int64) {
		m, _ := paceWorld(1, rules)
		p := m.snapshot()[0]
		set := func(f string, v int64) { _ = m.store.HSet(ctx, sheetKey(p.key), f, v) }
		_ = m.store.SetStr(ctx, classKey(p.key), "wizard")
		for i, slot := range itemSlots { // legendary, two powers apiece
			set(itemField(slot), 70)
			set(rarityField(slot), 4)
			set(affixField(slot), affixList[i%len(affixList)].bit|affixList[(i+1)%len(affixList)].bit)
		}
		var n int64
		m.pub.fn = func(e Event) {
			if f := e.Fight; f != nil && !f.Boss {
				n++
				cost += (f.HP - f.Rounds[len(f.Rounds)-1].HP) * 100 / f.MaxHP
				if f.Result != FightWon {
					lost++
				}
			}
		}
		for range 1000 {
			set("level", 78)
			set("ttl", 100000)
			set("dmg", 0)
			m.fightMonster(ctx, p)
		}
		return lost * 100 / n, cost / n
	}
	if lost, cost := fights(&Stream{}); lost > 5 || cost < 5 || cost > 45 {
		t.Errorf("stream: lost %d%% and a fight cost %d%% of their health; want few lost, at a price", lost, cost)
	}
	if lost, cost := fights(Classic{}); lost > 0 || cost > 2 {
		t.Errorf("classic changed: lost %d%%, cost %d%%", lost, cost)
	}
}

// Someone knocked out in a dungeon doesn't fight the next room at zero HP.
func TestDownedInDungeonWaits(t *testing.T) {
	ctx := context.Background()
	m, _ := paceWorld(1, &Stream{})
	p := m.snapshot()[0]
	_ = m.store.HSet(ctx, sheetKey(p.key), "dgn", 1)
	_ = m.store.HSet(ctx, sheetKey(p.key), "dmg", 9999)
	m.dungeonTick(ctx, p)
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key)); sheet["dgn"] != 1 {
		t.Errorf("rooms left = %d; want to still be at the lord's door", sheet["dgn"])
	}
	_ = m.store.HSet(ctx, sheetKey(p.key), "dmg", 0)
	m.dungeonTick(ctx, p)
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key)); sheet["dgn"] != 0 {
		t.Error("back on their feet, they should have faced the lord")
	}
}

// Nothing wanders into a dungeon on stream: the only fights there are the rooms'.
func TestNoWanderersInDungeons(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		rules Ruleset
		want  int
	}{{&Stream{}, 0}, {Classic{}, 1}} {
		m, _ := paceWorld(1, c.rules)
		p := m.snapshot()[0]
		fights := 0
		m.pub.fn = func(e Event) {
			if e.Fight != nil {
				fights++
			}
		}
		_ = m.store.HSet(ctx, sheetKey(p.key), "dgn", 1)
		m.fightMonster(ctx, p)
		if fights != c.want {
			t.Errorf("%s: %d wandering fights in a dungeon; want %d", c.rules.Name(), fights, c.want)
		}
		fights = 0
		m.dungeonTick(ctx, p)
		if fights != 1 {
			t.Errorf("%s: the lord fought %d times; want once", c.rules.Name(), fights)
		}
	}
}

// On stream a badly hurt hero gets to mend before anything else finds them.
func TestHurtHeroesMend(t *testing.T) {
	ctx := context.Background()
	m, _ := paceWorld(1, &Stream{})
	p := m.snapshot()[0]
	_ = m.store.HSet(ctx, sheetKey(p.key), "level", 20)
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	full, fights := maxHP(sheet, ""), 0
	m.pub.fn = func(e Event) {
		if e.Fight != nil {
			fights++
		}
	}
	for _, c := range []struct{ hp, want int64 }{{full/2 - 1, 0}, {full/2 + 1, 1}} {
		fights = 0
		_ = m.store.HSet(ctx, sheetKey(p.key), "dmg", full-c.hp)
		m.fightMonster(ctx, p)
		if int64(fights) != c.want {
			t.Errorf("at %d of %d HP: %d fights; want %d", c.hp, full, fights, c.want)
		}
	}
}
