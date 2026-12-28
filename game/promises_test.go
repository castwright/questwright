package game

import (
	"testing"

	"github.com/castwright/questwright/store"
)

// A dungeon is found while roaming, not from an inn's front step: a hero stays put
// while they're down there, so they could rest between rooms.
func TestNoDungeonUnderATown(t *testing.T) {
	ctx := t.Context()
	st := store.NewMem()
	m, _, _ := streamWorld(st, "ann")
	p, _ := m.onlinePlayer("net", "ann", "")
	try := func(x, y int) bool {
		_ = st.HSet(ctx, sheetKey(p.key), "mx", int64(x))
		_ = st.HSet(ctx, sheetKey(p.key), "my", int64(y))
		for range 20 * dungeonOdds {
			m.maybeDiscoverDungeon(ctx, p)
		}
		return m.inDungeon(ctx, p.key)
	}
	for _, tn := range towns {
		if try(tn.X, tn.Y) {
			t.Fatalf("found a dungeon in %s", tn.Name)
		}
	}
	if !try(towns[0].X+40, towns[0].Y) || atTown(int64(towns[0].X+40), int64(towns[0].Y)) != nil {
		t.Error("found none out in the wilds either")
	}
}

// A calamity takes the shine off an item, never the item.
func TestCalamityLeavesTheItem(t *testing.T) {
	ctx := t.Context()
	st := store.NewMem()
	m, _, _ := streamWorld(st, "ann")
	key := sheetKey("net|ann")
	for _, s := range itemSlots {
		_ = st.HSet(ctx, key, itemField(s), 0)
	}
	for level, want := range map[int64]int64{1: 1, 2: 1, 10: 9} {
		_ = st.HSet(ctx, key, itemField("ring"), level)
		_, _, ok := m.dullItem(ctx, "net|ann")
		if s, _ := st.HGetAll(ctx, key); s[itemField("ring")] != want || ok != (level > 1) {
			t.Errorf("a level %d ring is now %d, dulled: %v", level, s[itemField("ring")], ok)
		}
	}
}
