package game

import (
	"context"
	"slices"

	"github.com/castwright/questwright/store"
)

// notSaved is the answer when a change couldn't be saved.
const notSaved = "that didn't go through. try again in a moment."

// change is several writes that belong together: paying and getting, or taking
// something off one hero and handing it to another. The store has no transactions,
// so if one write fails, the rest are skipped and undo puts the earlier ones back.
// Hold smu for all of it.
type change struct {
	st   store.Store
	err  error
	back []func(context.Context) error
}

func (m *Manager) change() *change { return &change{st: m.store} }

// add moves a number on a sheet, such as gold, by some amount.
func (c *change) add(ctx context.Context, hero, field string, by int64) {
	if c.err != nil {
		return
	}
	if _, c.err = c.st.HIncr(ctx, sheetKey(hero), field, by); c.err != nil {
		return
	}
	c.back = append(c.back, func(ctx context.Context) error {
		_, err := c.st.HIncr(ctx, sheetKey(hero), field, -by)
		return err
	})
}

// set puts a number on a sheet that was something else.
func (c *change) set(ctx context.Context, hero, field string, to, was int64) {
	if c.err != nil || to == was {
		return
	}
	// A failed write may still have landed, and writing this back twice does no harm.
	c.back = append(c.back, func(ctx context.Context) error { return c.st.HSet(ctx, sheetKey(hero), field, was) })
	c.err = c.st.HSet(ctx, sheetKey(hero), field, to)
}

// text replaces a string; "" is none at all.
func (c *change) text(ctx context.Context, key, to string) {
	if c.err != nil {
		return
	}
	was, err := c.st.GetStr(ctx, key)
	if err != nil {
		c.err = err
		return
	}
	if to == was {
		return
	}
	put := func(ctx context.Context, v string) error {
		if v == "" {
			return c.st.Del(ctx, key)
		}
		return c.st.SetStr(ctx, key, v)
	}
	c.back = append(c.back, func(ctx context.Context) error { return put(ctx, was) })
	c.err = put(ctx, to)
}

// wear puts an item in its slot, over whatever sheet says was there.
func (c *change) wear(ctx context.Context, hero string, sheet map[string]int64, it stashItem) {
	c.set(ctx, hero, itemField(it.Slot), it.Level, sheet[itemField(it.Slot)])
	c.set(ctx, hero, rarityField(it.Slot), it.Rarity, sheet[rarityField(it.Slot)])
	c.set(ctx, hero, affixField(it.Slot), it.Affix, sheet[affixField(it.Slot)])
	c.text(ctx, nameKey(hero, it.Slot), it.Name)
}

// stash replaces what a hero has banked.
func (c *change) stash(ctx context.Context, hero string, items []stashItem) {
	blob, err := packStash(items)
	if err != nil && c.err == nil {
		c.err = err
	}
	c.text(ctx, stashKey(hero), blob)
}

// undone reports whether something failed, having put back what came before it.
func (m *Manager) undone(ctx context.Context, c *change) bool {
	if c.err == nil {
		return false
	}
	m.log.Warn("change not saved, putting it back", "err", c.err)
	for _, back := range slices.Backward(c.back) {
		if err := back(ctx); err != nil {
			m.log.Error("couldn't put back part of a change", "err", err)
		}
	}
	return true
}
