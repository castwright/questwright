package game

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A stream world's boss is as long a fight for one new hero as for a crowd in
// good gear. A raid makes it longer, but never too long to win.
func TestWorldBossFitsTheCrowd(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		heroes, level, gear, raiders int64
		least, most                  time.Duration
	}{
		{1, 0, 0, 0, 230 * time.Second, 250 * time.Second},
		{1, 58, 1300, 0, 230 * time.Second, 250 * time.Second},
		{30, 20, 200, 0, 230 * time.Second, 250 * time.Second},
		{30, 20, 200, 500, 250 * time.Second, 480 * time.Second},
		{1, 0, 0, 5000, 470 * time.Second, 480 * time.Second},
	} {
		m, r, st := newMgr()
		m.SetRuleset(&Stream{})
		m.interval = 10 * time.Second
		now := time.Unix(1_780_000_000, 0) // not midwinter
		m.now = func() time.Time { return now }
		for i := range tc.heroes {
			n := fmt.Sprintf("h%d", i)
			enrollOnline(m, n)
			_ = st.HSet(ctx, sheetKey("net|"+n), "level", tc.level)
			if tc.gear > 0 {
				_ = st.HSet(ctx, sheetKey("net|"+n), itemField("weapon"), tc.gear)
			}
		}
		m.spawnRaidBoss(ctx, "net", "#chan", tc.raiders, m.big)
		began := now
		for m.boss != nil {
			now = now.Add(m.interval)
			m.worldBossTick(ctx)
		}
		if took := now.Sub(began); !r.has("is SLAIN") || took < tc.least || took > tc.most {
			t.Errorf("%+v: took %s, slain %t", tc, took, r.has("is SLAIN"))
		}
	}
}

// Tougher bosses don't mint more gold, and one saved by an older version still
// pays out.
func TestWorldBossPurseIsNotItsHP(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		rules Ruleset
		old   bool
		want  int64
	}{
		"stream":              {&Stream{}, false, 200 + 11*40},
		"classic":             {Classic{}, false, 200 + 11*40},
		"from before a purse": {&Stream{}, true, 5000},
	} {
		m, _, st := newMgr()
		m.SetRuleset(tc.rules)
		enrollOnline(m, "alice")
		_ = st.HSet(ctx, sheetKey("net|alice"), "level", 10)
		_ = st.HSet(ctx, sheetKey("net|alice"), itemField("weapon"), 9000)
		m.spawnWorldBoss(ctx, "net", "#chan")
		m.boss.Name = worldBosses[0] // the midwinter one leaves presents
		if classic := tc.rules.Name() == "classic"; classic != (m.boss.HP == 200+11*40) {
			t.Errorf("%s: %d HP", name, m.boss.HP)
		}
		if tc.old {
			m.boss.Purse, m.boss.MaxHP = 0, 5000
		}
		m.boss.HP = 1
		before, _ := st.HGetAll(ctx, sheetKey("net|alice"))
		m.worldBossTick(ctx)
		after, _ := st.HGetAll(ctx, sheetKey("net|alice"))
		if got, want := after["gold"]-before["gold"], 2*(tc.want/2+100); got != want { // a share, and the champion's again
			t.Errorf("%s: paid %dg, want %dg", name, got, want)
		}
	}
}

// Raiders are worth no more than the fight they bring: one new hero doesn't get
// rich because 5,000 people dropped by.
func TestARaidPaysForTheFightItBrings(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ gear, raiders, counted int64 }{
		{0, 0, 0},
		{0, 5000, 1},     // deals 1, so one more like them
		{300, 50, 50},    // deals 101
		{300, 5000, 101}, // and no more than that
	} {
		m, _, st := newMgr()
		m.SetRuleset(&Stream{})
		enrollOnline(m, "alice")
		_ = st.HSet(ctx, sheetKey("net|alice"), itemField("weapon"), tc.gear)
		m.spawnRaidBoss(ctx, "net", "#chan", tc.raiders, m.big)
		if want := 200 + (1+tc.counted)*40; m.boss.Purse != want {
			t.Errorf("%+v: a purse of %d, want %d", tc, m.boss.Purse, want)
		}
	}
}
