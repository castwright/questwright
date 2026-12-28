package game

import (
	"context"
	"fmt"
	"strings"
)

// Enchanting is the high-end gold sink: at a market you can pay to push an
// equipped item up one rarity tier (common → … → legendary). Drops are random;
// enchanting is deterministic agency over your gear, with a steep, escalating
// price so a fortune in boss gold has somewhere to go.

// enchantCost prices bumping an item of `level` from `curRarity` to the next tier.
// Quadratic in the target tier so each step costs far more than the last.
func enchantCost(level, curRarity int64) int64 {
	target := curRarity + 1 // 1..4
	return (level + 5) * target * target * 25
}

// enchant handles !rpg enchant <slot> at a market.
func (m *Manager) enchant(p player, what string) string {
	if !isItemSlot(what) {
		return "usage: !rpg enchant <slot>. slots: " + strings.Join(itemSlots, ", ")
	}
	slot := strings.ToLower(what)
	var line string // what they did, "" if nothing
	var legendary bool
	reply := m.serve(p.key, "market", func(ctx context.Context, pkey string, sheet map[string]int64, t *town) string {
		lvl := sheet[itemField(slot)]
		if lvl <= 0 {
			return "you have no " + slot + " to enchant — find or buy one first."
		}
		cur := sheet[rarityField(slot)]
		if int(cur) >= len(rarities)-1 {
			return "your " + slot + " is already legendary — it can ascend no further."
		}
		cost := enchantCost(lvl, cur)
		if sheet["gold"] < cost {
			return fmt.Sprintf("the artificers of %s want %dg to raise your %s to %s (you have %dg).",
				t.Name, cost, slot, rarityName(cur+1), sheet["gold"])
		}
		c := m.change()
		c.add(ctx, pkey, "gold", -cost)
		c.set(ctx, pkey, rarityField(slot), cur+1, cur)
		// Ascending doesn't just scale what's there — it can awaken a new property.
		afx := m.awakenAffix(sheet[affixField(slot)])
		c.set(ctx, pkey, affixField(slot), afx, sheet[affixField(slot)])

		newName := ""
		if rarities[cur+1].named {
			newName = m.magicName(slot, rarities[cur+1].name == "legendary")
			c.text(ctx, nameKey(pkey, slot), newName)
		}
		if m.undone(ctx, c) {
			return notSaved
		}
		legendary = rarities[cur+1].name == "legendary"

		line = fmt.Sprintf(" enchants their %s to %s", slot, rarityName(cur+1))
		if newName != "" {
			line += " — “" + newName + "”"
		}
		line += affixSuffix(afx)
		m.visited(pkey, t, DidEnchant, slot, cost)
		return "✨ " + p.nick + line + fmt.Sprintf(" for %dg.", cost)
	})
	if legendary {
		m.awardFeat(context.Background(), p, 1<<4) // Treasure Hunter
		m.bumpStat("legendaries", 1)
	}
	if line != "" {
		m.record("✨ " + m.publicName(p) + line + "!") // feed-worthy
	}
	return reply
}
