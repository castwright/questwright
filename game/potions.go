package game

import (
	"context"
	"fmt"
)

// Healing draughts are a portable gold sink: buy them at a market, carry a stack,
// and quaff one ANYWHERE to restore full HP — the only way to pick yourself up
// after being downed out in the wild, far from a temple. Count lives in the
// "pots" sheet field.

func potionPrice(level int64) int64 { return 15 + level*2 }

// buyPotion sells one healing draught at a market.
func (m *Manager) buyPotion(p player) string {
	return m.serve(p.key, "market", func(ctx context.Context, pkey string, sheet map[string]int64, t *town) string {
		price := potionPrice(sheet["level"])
		if sheet["gold"] < price {
			return fmt.Sprintf("a healing draught costs %dg (you have %dg).", price, sheet["gold"])
		}
		c := m.change()
		c.add(ctx, pkey, "gold", -price)
		c.add(ctx, pkey, "pots", 1)
		if m.undone(ctx, c) {
			return notSaved
		}
		m.visited(pkey, t, DidBuy, "potion", price)
		return fmt.Sprintf("%s buys a healing draught for %dg — %d in your pack.", p.nick, price, sheet["pots"]+1)
	})
}

// quaff drinks a healing draught to restore full HP. Works anywhere, which is the
// whole point: it rescues you when you're downed away from a temple.
func (m *Manager) quaff(p player) string {
	nick, pkey := p.nick, p.key
	m.smu.Lock()
	defer m.smu.Unlock()
	ctx := context.Background()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey))
	if len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	if sheet["pots"] <= 0 {
		return nick + " has no healing draughts. buy one at a market (!rpg buy potion)."
	}
	class, _ := m.store.GetStr(ctx, classKey(pkey))
	if curHP(sheet, class) >= maxHP(sheet, class) && !poisoned(sheet) {
		return nick + " is already at full health — no need to quaff."
	}
	n := m.drinkLocked(ctx, pkey)
	cured := ""
	if poisoned(sheet) {
		cured = " the venom is purged, and"
	}
	return fmt.Sprintf(
		"🧪 %s quaffs a healing draught —%s they're restored to full HP. (%d left)", nick, cured, n)
}

// drinkLocked uses up one draught, which heals in full and purges venom, and
// returns how many are left. Callers hold smu and have checked there is one.
func (m *Manager) drinkLocked(ctx context.Context, key string) int64 {
	_ = m.store.HSet(ctx, sheetKey(key), "dmg", 0)
	m.curePoison(ctx, key)
	n, _ := m.store.HIncr(ctx, sheetKey(key), "pots", -1)
	return n
}

// drinkIfDowned has a knocked-out hero drink a draught of their own accord, so an
// idler's pack gets used while they're away. Only on stream: classic leaves it to
// the player.
func (m *Manager) drinkIfDowned(ctx context.Context, p player) (drank bool) {
	if m.rules.Name() != "stream" {
		return false
	}
	m.smu.Lock()
	defer m.smu.Unlock()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	class, _ := m.store.GetStr(ctx, classKey(p.key))
	if sheet["pots"] <= 0 || !isDowned(sheet, class) {
		return false
	}
	n := m.drinkLocked(ctx, p.key)
	m.drama(p.network, p.channel, "🧪 %s comes round, drinks a healing draught and gets back up. (%d left)", p, n)
	return true
}
