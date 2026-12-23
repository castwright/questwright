package game

import (
	"context"
	"testing"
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
