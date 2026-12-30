package game

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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
		said, _ := m.giveItem(ctx, msg.Nick, fromKey, toKey, target, fields[4:])
		m.out.Say(msg.Network, msg.Channel, said)
		return
	}

	amt, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || amt <= 0 {
		m.out.Say(msg.Network, msg.Channel, "the amount must be a positive number of gold.")
		return
	}
	said, _ := m.giveGold(ctx, msg.Nick, fromKey, toKey, target, amt)
	m.out.Say(msg.Network, msg.Channel, said)
}

// giveQuietly is give from the page: what is a hero's ID, then an amount of gold, or
// "item" and one from the stash as stashPick has it. It makes both their feeds, since
// chat isn't told.
func (m *Manager) giveQuietly(p player, what string) string {
	const usage = "say who, and how much gold or which item."
	words := strings.Fields(what)
	if len(words) < 2 {
		return usage
	}
	if _, ok := m.HeroLevel(p.key); !ok {
		return "you're not playing. !rpg to start the grind."
	}
	ctx := context.Background()
	toKey, ok := HeroByID(ctx, m.store, words[0])
	switch {
	case !ok:
		return "they aren't playing."
	case toKey == p.key:
		return "you can't give to yourself."
	}
	to := player{nick: HeroName(ctx, m.store, toKey), key: toKey}
	if !m.mayGive(p.key, toKey) {
		return "that's plenty for " + to.nick + " for now. try again in an hour."
	}
	var said string
	if words[1] == "item" {
		said, ok = m.giveItem(ctx, p.nick, p.key, toKey, to.nick, words[2:])
	} else {
		amt, err := strconv.ParseInt(words[1], 10, 64)
		if err != nil || amt <= 0 {
			return "the amount must be a positive number of gold."
		}
		said, ok = m.giveGold(ctx, p.nick, p.key, toKey, to.nick, amt)
	}
	if ok {
		m.gave(p.key, toKey)
		m.record(said, p, to)
	}
	return said
}

// giftsMost is how many gifts one hero can give another in an hour from the page. They
// can't be turned down, and in chat everybody would see who's burying who in junk.
const giftsMost = 5

func (m *Manager) mayGive(from, to string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	pair, hourAgo := [2]string{from, to}, m.now().Add(-time.Hour)
	for k, at := range m.gifts {
		if at = slices.DeleteFunc(at, func(t time.Time) bool { return !t.After(hourAgo) }); len(at) == 0 {
			delete(m.gifts, k)
		} else {
			m.gifts[k] = at
		}
	}
	return len(m.gifts[pair]) < giftsMost
}

func (m *Manager) gave(from, to string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gifts == nil {
		m.gifts = map[[2]string][]time.Time{}
	}
	pair := [2]string{from, to}
	m.gifts[pair] = append(m.gifts[pair], m.now())
}

// giveGold and giveItem say how it went, and whether it did.
func (m *Manager) giveGold(ctx context.Context, nick, fromKey, toKey, target string, amt int64) (said string, ok bool) {
	m.smu.Lock()
	defer m.smu.Unlock()
	from, _ := m.store.HGetAll(ctx, sheetKey(fromKey))
	if from["gold"] < amt {
		return fmt.Sprintf("%s only has %dg to give.", nick, from["gold"]), false
	}
	if _, ok := m.HeroLevel(toKey); !ok { // wiped since we looked them up
		return target + " isn't playing.", false
	}
	c := m.change()
	c.add(ctx, fromKey, "gold", -amt)
	c.add(ctx, toKey, "gold", amt)
	if m.undone(ctx, c) {
		return notSaved, false
	}
	return fmt.Sprintf("💸 %s gives %dg to %s.", nick, amt, target), true
}

// giveItem transfers a stashed item (by the giver's stash number, or as stashPick has it) to the target's stash.
func (m *Manager) giveItem(ctx context.Context, nick, fromKey, toKey, target string, which []string) (said string, ok bool) {
	m.smu.Lock()
	defer m.smu.Unlock()
	if len(which) == 0 {
		return "usage: !rpg give <name> item <#> (the number from !rpg stash)", false
	}
	n, err := strconv.Atoi(which[0])
	mine, stuck := m.readStash(ctx, fromKey)
	if stuck != nil {
		m.log.Warn("stash read failed", "err", stuck)
		return stashStuck, false
	}
	if err != nil || n < 1 || n > len(mine) {
		return "no such stash item. !rpg stash to see yours.", false
	}
	if _, ok := m.HeroLevel(toKey); !ok { // wiped since we looked them up
		return target + " isn't playing.", false
	}
	theirs, stuck := m.readStash(ctx, toKey)
	if stuck != nil {
		m.log.Warn("stash read failed", "err", stuck)
		return stashStuck, false
	}
	if len(theirs) >= stashCap {
		return target + "'s stash is full — they can't accept it.", false
	}
	it := mine[n-1]
	if len(which) == 4 && strings.Join(which, " ") != stashPick(n-1, it) {
		return stashMoved, false
	}
	c := m.change()
	c.stash(ctx, toKey, append(theirs, it))
	c.stash(ctx, fromKey, slices.Delete(mine, n-1, n))
	if m.undone(ctx, c) {
		return notSaved, false
	}
	return fmt.Sprintf("🎁 %s gives %s a %s.", nick, target, stashLabel(it)), true
}
