package game

import (
	"context"
	"errors"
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

// cantRetire fails writes to the boards and to the sheets' "retired".
type cantRetire struct {
	store.Store
	board, sheet bool
}

func (s *cantRetire) ZRem(ctx context.Context, key, member string) error {
	if s.board {
		return errors.New("down")
	}
	return s.Store.ZRem(ctx, key, member)
}

func (s *cantRetire) HSet(ctx context.Context, key, field string, v int64) error {
	if s.sheet && field == "retired" {
		return errors.New("down")
	}
	return s.Store.HSet(ctx, key, field, v)
}

func TestRetireSaysWhenItFails(t *testing.T) {
	for _, broken := range []cantRetire{{board: true}, {sheet: true}} {
		bad := broken
		bad.Store = store.Scoped(store.NewMem(), store.DefaultWorld)
		m, _, _ := newMgrOn(&bad)
		m.Handle(chanMsg("bob", "!rpg"))
		if err := m.Retire("net|bob"); err == nil {
			t.Errorf("%+v: no error", broken)
		}
		bad.board, bad.sheet = false, false
		if err := m.Retire("net|bob"); err != nil {
			t.Error(err)
		}
		if top, _ := bad.ZTop(context.Background(), boardKey(), 5); len(top) != 0 || m.playing(context.Background(), "net|bob") {
			t.Errorf("%+v: still there after trying again: %v", broken, top)
		}
		if err := m.Retire("net|nobody"); err != nil {
			t.Errorf("nobody to retire: %v", err)
		}
	}
}
