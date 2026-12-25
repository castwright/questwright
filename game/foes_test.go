package game

import (
	"context"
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
