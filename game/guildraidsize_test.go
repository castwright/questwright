package game

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A stream world's guild raid is as long a fight for one new hero as for a full
// guild in good gear, and members who are away don't make it longer. The gold
// counts everyone, as it always has.
func TestGuildRaidFitsWhosHere(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ here, away, level, gear int64 }{
		{1, 0, 0, 0},
		{1, 0, 78, 900},
		{1, 9, 40, 300},
		{8, 2, 20, 100},
	} {
		m, r, st := newMgr()
		m.SetRuleset(&Stream{})
		m.interval = 10 * time.Second
		now := time.Unix(1_780_000_000, 0)
		m.now = func() time.Time { return now }
		g := &guild{Name: "g", Founder: "net|h0", Vault: guildRaidCost}
		for i := range tc.here + tc.away {
			n := fmt.Sprintf("h%d", i)
			if i < tc.here {
				enrollOnline(m, n)
			}
			_ = st.HSet(ctx, sheetKey("net|"+n), "level", tc.level)
			_ = st.HSet(ctx, sheetKey("net|"+n), itemField("weapon"), tc.gear)
			g.Members = append(g.Members, "net|"+n)
		}
		m.book().Guilds["g"] = g

		if got := m.callRaid(ctx, "net", "#chan", "h0", "net|h0"); got != "" {
			t.Fatalf("%+v: %s", tc, got)
		}
		if want := 300 + tc.here*(tc.level+1)*30; g.Raid.Purse != want {
			t.Errorf("%+v: a purse of %d, want %d", tc, g.Raid.Purse, want)
		}
		began := now
		for g.Raid != nil {
			now = now.Add(m.interval)
			m.guildRaidTick(ctx)
		}
		if took := now.Sub(began); !r.has("falls to") || took != guildRaidFight*time.Second {
			t.Errorf("%+v: took %s, won %t", tc, took, r.has("falls to"))
		}
	}
}

// Classic keeps its old HP, a tougher champion doesn't mint more gold, and a raid
// saved by an older version still pays out.
func TestGuildRaidPurseIsNotItsHP(t *testing.T) {
	ctx := context.Background()
	const purse = 300 + 11*30
	for name, tc := range map[string]struct {
		rules Ruleset
		old   bool
		want  int64
	}{
		"stream":              {&Stream{}, false, purse},
		"classic":             {Classic{}, false, purse},
		"from before a purse": {&Stream{}, true, 5000},
	} {
		m, _, st := newMgr()
		m.SetRuleset(tc.rules)
		enrollOnline(m, "alice")
		_ = st.HSet(ctx, sheetKey("net|alice"), "level", 10)
		_ = st.HSet(ctx, sheetKey("net|alice"), itemField("weapon"), 9000)
		g := &guild{Name: "g", Founder: "net|alice", Members: []string{"net|alice"}, Vault: guildRaidCost}
		m.book().Guilds["g"] = g
		m.callRaid(ctx, "net", "#chan", "alice", "net|alice")
		if classic := tc.rules.Name() == "classic"; classic != (g.Raid.HP == purse) {
			t.Errorf("%s: %d HP", name, g.Raid.HP)
		}
		if tc.old {
			g.Raid.Purse, g.Raid.MaxHP = 0, 5000
		}
		g.Raid.HP = 1
		before, _ := st.HGetAll(ctx, sheetKey("net|alice"))
		m.guildRaidTick(ctx)
		after, _ := st.HGetAll(ctx, sheetKey("net|alice"))
		if got, want := after["gold"]-before["gold"], tc.want+tc.want/2; got != want { // a share, and the champion's cut
			t.Errorf("%s: paid %dg, want %dg", name, got, want)
		}
	}
}

// One hero can't call raid after raid, or they'd pay for themselves for ever.
func TestAGuildRestsBetweenRaids(t *testing.T) {
	for _, rules := range []Ruleset{&Stream{}, Classic{}} {
		m, _, st := newMgr()
		m.SetRuleset(rules)
		now := time.Unix(1_800_000_000, 0)
		m.now = func() time.Time { return now }
		foundGuild(t, m, st, "alice", "Owls", guildFoundCost)
		g := m.guildOf("net|alice")
		g.Vault = 5 * guildRaidCost
		call := func() string { return m.callRaid(t.Context(), "net", "#chan", "alice", "net|alice") }
		if said := call(); said != "" {
			t.Fatal(said)
		}
		g.Raid = nil
		now = now.Add((guildRaidRest - 1) * time.Second)
		if said := call(); (said == "") != (rules.Name() == "classic") {
			t.Errorf("%s: too soon, and it said %q", rules.Name(), said)
		}
		g.Raid = nil
		now = now.Add(guildRaidRest * time.Second)
		if said := call(); said != "" {
			t.Errorf("%s: rested, and it said %q", rules.Name(), said)
		}
	}
}
