package game

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/castwright/questwright/chat"
)

// Trading lets players share the wealth — hand gold or a stashed item to a friend.
// It's a straight transfer (gold is conserved), so nothing is minted or exploited;
// it just ties the realm's economy together now that people play alongside each
// other.

// give handles !rpg give <name> <amount> and !rpg give <name> item <#>.
func (m *Manager) give(msg chat.Message, fields []string) {
	if len(fields) < 4 {
		m.out.Say(msg.Network, msg.Channel, "usage: !rpg give <name> <amount>, or !rpg give <name> item <#>")
		return
	}
	ctx := context.Background()
	fromKey := m.resolve(msg.Network, msg.Account, msg.Nick)
	if s, _ := m.store.HGetAll(ctx, sheetKey(fromKey)); len(s) == 0 {
		m.out.Say(msg.Network, msg.Channel, "you're not playing. !rpg to start the grind.")
		return
	}
	target := fields[2]
	if strings.EqualFold(target, msg.Nick) {
		m.out.Say(msg.Network, msg.Channel, "you can't give to yourself.")
		return
	}
	toKey, ok := m.lookupOne(ctx, msg, target)
	if !ok {
		return
	}
	if toKey == fromKey { // another of your own names; an item would be copied
		m.out.Say(msg.Network, msg.Channel, "you can't give to yourself.")
		return
	}

	if strings.EqualFold(fields[3], "item") {
		m.out.Say(msg.Network, msg.Channel, m.giveItem(ctx, msg.Nick, fromKey, toKey, target, fields))
		return
	}

	amt, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || amt <= 0 {
		m.out.Say(msg.Network, msg.Channel, "the amount must be a positive number of gold.")
		return
	}
	m.out.Say(msg.Network, msg.Channel, m.giveGold(ctx, msg.Nick, fromKey, toKey, target, amt))
}

func (m *Manager) giveGold(ctx context.Context, nick, fromKey, toKey, target string, amt int64) string {
	m.smu.Lock()
	defer m.smu.Unlock()
	from, _ := m.store.HGetAll(ctx, sheetKey(fromKey))
	if from["gold"] < amt {
		return fmt.Sprintf("%s only has %dg to give.", nick, from["gold"])
	}
	if _, ok := m.HeroLevel(toKey); !ok { // wiped since we looked them up
		return target + " isn't playing."
	}
	c := m.change()
	c.add(ctx, fromKey, "gold", -amt)
	c.add(ctx, toKey, "gold", amt)
	if m.undone(ctx, c) {
		return notSaved
	}
	return fmt.Sprintf("💸 %s gives %dg to %s.", nick, amt, target)
}

// giveItem transfers a stashed item (by the giver's stash number) to the target's stash.
func (m *Manager) giveItem(ctx context.Context, nick, fromKey, toKey, target string, fields []string) string {
	m.smu.Lock()
	defer m.smu.Unlock()
	if len(fields) < 5 {
		return "usage: !rpg give <name> item <#> (the number from !rpg stash)"
	}
	n, err := strconv.Atoi(fields[4])
	mine, stuck := m.readStash(ctx, fromKey)
	if stuck != nil {
		m.log.Warn("stash read failed", "err", stuck)
		return stashStuck
	}
	if err != nil || n < 1 || n > len(mine) {
		return "no such stash item. !rpg stash to see yours."
	}
	if _, ok := m.HeroLevel(toKey); !ok { // wiped since we looked them up
		return target + " isn't playing."
	}
	theirs, stuck := m.readStash(ctx, toKey)
	if stuck != nil {
		m.log.Warn("stash read failed", "err", stuck)
		return stashStuck
	}
	if len(theirs) >= stashCap {
		return target + "'s stash is full — they can't accept it."
	}
	it := mine[n-1]
	c := m.change()
	c.stash(ctx, toKey, append(theirs, it))
	c.stash(ctx, fromKey, slices.Delete(mine, n-1, n))
	if m.undone(ctx, c) {
		return notSaved
	}
	return fmt.Sprintf("🎁 %s gives %s a %s.", nick, target, stashLabel(it))
}
