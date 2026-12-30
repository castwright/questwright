package game

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/castwright/questwright/chat"
)

// The stash is a per-character inventory: bank an equipped item to free its slot,
// and equip a stashed one back later (swapping the current one in). It's a JSON
// list under a single key, read and written back whole, so change it only with smu
// held. Coexists with salvage: auto-upgrades still scrap the old item for gold;
// the stash is for *deliberate* banking (e.g. holding a legendary while you
// experiment).

const stashCap = 12 // most items a character can bank

// stashItem is one banked piece of gear.
type stashItem struct {
	Slot   string `json:"slot"`
	Level  int64  `json:"lvl"`
	Rarity int64  `json:"rar"`
	Affix  int64  `json:"afx,omitempty"`
	Name   string `json:"name,omitempty"`
}

func stashKey(player string) string { return "rpg:stash:" + player }

// stashStuck is the answer when a stash can't be read.
const stashStuck = "that stash won't open right now. try again in a moment."

// stashMoved is the answer when what they picked isn't at that number any more.
const stashMoved = "your stash has changed since. take another look."

// readStash returns what a hero has banked. Don't write a stash back after an
// error: it isn't empty, it's unknown, and that would lose what's in it.
func (m *Manager) readStash(ctx context.Context, key string) ([]stashItem, error) {
	blob, err := m.store.GetStr(ctx, stashKey(key))
	if err != nil || blob == "" {
		return nil, err
	}
	var items []stashItem
	if err := json.Unmarshal([]byte(blob), &items); err != nil {
		return nil, err
	}
	return items, nil
}

// packStash is a stash as it's stored: "" when there's nothing in it.
func packStash(items []stashItem) (string, error) {
	if len(items) == 0 {
		return "", nil
	}
	blob, err := json.Marshal(items)
	return string(blob), err
}

func stashLabel(it stashItem) string {
	s := fmt.Sprintf("%s %s lvl %d", rarityName(it.Rarity), it.Slot, it.Level) + affixSuffix(it.Affix)
	if it.Name != "" {
		s += " “" + it.Name + "”"
	}
	return s
}

// stash handles !rpg stash [slot] — list the stash, or bank an equipped item.
func (m *Manager) stash(msg chat.Message, fields []string) {
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	m.out.Say(msg.Network, msg.Channel, m.bank(msg.Nick, pkey, fields))
}

func (m *Manager) bank(nick, pkey string, fields []string) string {
	m.smu.Lock()
	defer m.smu.Unlock()
	ctx := context.Background()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey))
	if len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	items, err := m.readStash(ctx, pkey)
	if err != nil {
		m.log.Warn("stash read failed", "err", err)
		return stashStuck
	}

	if len(fields) < 3 { // list the stash
		if len(items) == 0 {
			return nick + "'s stash is empty. !rpg stash <slot> to bank an equipped item."
		}
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = fmt.Sprintf("%d) %s", i+1, stashLabel(it))
		}
		return fmt.Sprintf("🎒 %s's stash (%d/%d): %s — !rpg equip <#>",
			nick, len(items), stashCap, strings.Join(parts, " · "))
	}

	slot := strings.ToLower(fields[2])
	if !isItemSlot(slot) {
		return "usage: !rpg stash <slot>. slots: " + strings.Join(itemSlots, ", ")
	}
	if sheet[itemField(slot)] <= 0 {
		return nick + " has no " + slot + " equipped to bank."
	}
	if len(items) >= stashCap {
		return fmt.Sprintf("%s's stash is full (%d). equip something first.", nick, stashCap)
	}
	name, err := m.store.GetStr(ctx, nameKey(pkey, slot))
	if err != nil {
		return notSaved // it'd go in without its name
	}
	items = append(items, stashItem{Slot: slot, Level: sheet[itemField(slot)], Rarity: sheet[rarityField(slot)], Affix: sheet[affixField(slot)], Name: name})
	c := m.change()
	c.stash(ctx, pkey, items)
	c.wear(ctx, pkey, sheet, stashItem{Slot: slot})
	if m.undone(ctx, c) {
		return notSaved
	}
	return fmt.Sprintf("🎒 %s banks their %s (%d/%d stashed).", nick, slot, len(items), stashCap)
}

// stashPick names a stashed item for the page: its number, then what it is, so a
// stash that's changed since can't hand over something else.
func stashPick(i int, it stashItem) string {
	return fmt.Sprintf("%d %s %s %d", i+1, rarityName(it.Rarity), it.Slot, it.Level)
}

// toss throws a stashed item away, for nothing: gold for it would make buying and
// tossing a trade.
func (m *Manager) toss(nick, pkey string, which []string) string {
	m.smu.Lock()
	defer m.smu.Unlock()
	ctx := context.Background()
	if len(which) == 0 {
		return "usage: !rpg toss <#> — see !rpg stash for the numbers."
	}
	items, err := m.readStash(ctx, pkey)
	if err != nil {
		m.log.Warn("stash read failed", "err", err)
		return stashStuck
	}
	n, err := strconv.Atoi(which[0])
	if err != nil || n < 1 || n > len(items) {
		return "no such stash item. !rpg stash to see yours."
	}
	it := items[n-1]
	if len(which) == 4 && strings.Join(which, " ") != stashPick(n-1, it) {
		return stashMoved
	}
	c := m.change()
	c.stash(ctx, pkey, slices.Delete(items, n-1, n))
	if m.undone(ctx, c) {
		return notSaved
	}
	return fmt.Sprintf("%s throws away the %s.", nick, stashLabel(it))
}

// equip handles !rpg equip <#> — equip a stashed item, swapping the current one
// in that slot back into the stash.
func (m *Manager) equip(msg chat.Message, fields []string) {
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	m.out.Say(msg.Network, msg.Channel, m.wear(msg.Nick, pkey, fields))
}

func (m *Manager) wear(nick, pkey string, fields []string) string {
	m.smu.Lock()
	defer m.smu.Unlock()
	ctx := context.Background()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey))
	if len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	if len(fields) < 3 {
		return "usage: !rpg equip <#> — see !rpg stash for the numbers."
	}
	n, err := strconv.Atoi(fields[2])
	items, stuck := m.readStash(ctx, pkey)
	if stuck != nil {
		m.log.Warn("stash read failed", "err", stuck)
		return stashStuck
	}
	if err != nil || n < 1 || n > len(items) {
		return "no such stash item. !rpg stash to see yours."
	}
	it := items[n-1]
	if len(fields) == 6 && strings.Join(fields[2:], " ") != stashPick(n-1, it) {
		return stashMoved
	}
	c := m.change()

	// swap the currently-equipped item in that slot back into the stash
	if sheet[itemField(it.Slot)] > 0 {
		curName, err := m.store.GetStr(ctx, nameKey(pkey, it.Slot))
		if err != nil {
			return notSaved // it'd go in without its name
		}
		items = append(items, stashItem{Slot: it.Slot, Level: sheet[itemField(it.Slot)], Rarity: sheet[rarityField(it.Slot)], Affix: sheet[affixField(it.Slot)], Name: curName})
	}
	// The chosen item leaves the stash last, so stopping dead at any point here loses
	// neither of them.
	c.stash(ctx, pkey, items)
	c.wear(ctx, pkey, sheet, it)
	c.stash(ctx, pkey, slices.Delete(items, n-1, n))
	if m.undone(ctx, c) {
		return notSaved
	}
	return fmt.Sprintf("🎒 %s equips the %s from the stash.", nick, stashLabel(it))
}
