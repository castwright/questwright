package game

import (
	"context"
	"testing"

	"github.com/castwright/questwright/store"
)

func TestRetireTakesHeroOutOfPlayButKeepsIt(t *testing.T) {
	m, _, st := newMgr()
	m.Handle(chanMsg("bob", "!rpg"))
	key := "net|bob"
	if lvl, ok := m.HeroLevel(key); !ok || lvl != 0 {
		t.Fatalf("HeroLevel = %d, %v; want a level-0 hero", lvl, ok)
	}
	if _, ok := m.HeroLevel("net|nobody"); ok {
		t.Fatal("HeroLevel found a hero that never played")
	}
	if _, ok := m.onlinePlayer("net", "bob", ""); !ok {
		t.Fatal("bob should be online after joining")
	}

	m.Retire(key)

	ctx := context.Background()
	top, _ := st.ZTop(ctx, boardKey(), 10)
	for _, e := range top {
		if e.Member == key {
			t.Fatal("retired hero still on the board")
		}
	}
	if _, ok := m.onlinePlayer("net", "bob", ""); ok {
		t.Fatal("retired hero still online")
	}
	if _, ok := m.HeroLevel(key); !ok {
		t.Fatal("retiring destroyed the sheet")
	}
}

// boardScores is the leaderboard as key → score.
func boardScores(t *testing.T, st store.Store) map[string]int64 {
	t.Helper()
	top, err := st.ZTop(context.Background(), boardKey(), 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, e := range top {
		out[e.Member] = e.Score
	}
	return out
}

func TestComingBackAfterUnlinkRestoresTheRank(t *testing.T) {
	ctx := context.Background()
	const key = "net|bob"
	for _, level := range []int64{0, 7} {
		m, _, st := newMgr()
		enrollOnline(m, "bob")
		_ = st.HSet(ctx, sheetKey(key), "level", level)
		_, _ = st.ZIncr(ctx, boardKey(), key, level)
		m.Retire(key)
		if _, on := boardScores(t, st)[key]; on {
			t.Fatal("a retired hero is still on the board")
		}

		m.Present("net", "bob", "", "#chan") // unlinked, and seen again

		if got, on := boardScores(t, st)[key]; !on || got != level {
			t.Errorf("level %d hero: on the board %v, at %d", level, on, got)
		}
		if retired, _ := st.ZTop(ctx, retiredKey(), 10); len(retired) != 0 {
			t.Errorf("still listed as retired: %v", retired)
		}
		if m.wipeAll(ctx) != 1 {
			t.Error("a full wipe should count them once")
		}
	}
}

// Someone who came back before that was fixed scored 1 at their next level.
func TestLevellingUpPutsAWrongRankRight(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	const key = "net|bob"
	enrollOnline(m, "bob")
	_ = st.HSet(ctx, sheetKey(key), "level", 7)
	_ = st.HSet(ctx, sheetKey(key), "ttl", 1)
	_ = st.ZRem(ctx, boardKey(), key)
	m.Tick()
	if got := boardScores(t, st)[key]; got != 8 {
		t.Errorf("score = %d; want their level, 8", got)
	}
}
