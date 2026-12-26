package game

import "testing"

// On stream each tier from uncommon up is rarer than the one below it at every level, and finds
// only get better on the way up.
func TestStreamOdds(t *testing.T) {
	for level := int64(0); level <= 150; level++ {
		odds, before := streamOdds(level), streamOdds(level-1)
		var sum int64
		for i, o := range odds {
			sum += o
			if i > 1 && o >= odds[i-1] {
				t.Errorf("level %d: %s %d, %s %d", level, rarities[i].name, o, rarities[i-1].name, odds[i-1])
			}
			if i > 0 && o < before[i] {
				t.Errorf("level %d: fewer %s finds than the level before", level, rarities[i].name)
			}
		}
		if sum != 1000*highOddsAt {
			t.Errorf("level %d: odds add up to %d", level, sum)
		}
	}
}

func TestFindsFollowTheOdds(t *testing.T) {
	const n = 100_000
	for _, c := range []struct {
		rules        Ruleset
		level        int64
		epic, legend float64 // percent
	}{
		{&Stream{}, 0, 2.5, 0.5},
		{&Stream{}, 40, 9.75, 5.25},
		{&Stream{}, 80, 17, 10},
		{&Stream{}, 500, 17, 10},
		{Classic{}, 0, 2.5, 0.5},
		{Classic{}, 80, 2.5, 32.5}, // as it was on IRC
	} {
		m, _ := paceWorld(1, c.rules)
		var got [5]int
		for range n {
			got[m.pickRarity(c.level)]++
		}
		for i, want := range map[int]float64{3: c.epic, 4: c.legend} {
			if pct := float64(got[i]) * 100 / n; pct < want-0.4 || pct > want+0.4 {
				t.Errorf("%s, level %d: %s finds %.1f%%; want %.1f%%", c.rules.Name(), c.level, rarities[i].name, pct, want)
			}
		}
	}
}
