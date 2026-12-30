package game

import (
	"context"
	"fmt"
	"strings"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// What a hero's own player can have them do from the play page. All but
// the look are chat commands too, and both run the same code.
const (
	ActTravel  = "travel"  // to the town called what
	ActQuaff   = "quaff"   // a healing draught, anywhere
	ActRest    = "rest"    // at an inn
	ActBuy     = "buy"     // a slot, "potion" or "mount", at a market
	ActEnchant = "enchant" // a slot, at a market
	ActBless   = "bless"   // at a temple
	ActRevive  = "revive"
	ActClass   = "class"   // become a what
	ActRace    = "race"    // be born a what, once
	ActAlign   = "align"   // one of Alignments
	ActStash   = "stash"   // bank what they wear in a slot
	ActEquip   = "equip"   // wear something from the stash; see stashPick
	ActToss    = "toss"    // throw it away instead
	ActRebirth = "rebirth" // start over, for good
	ActDuel    = "duel"    // the hero with the ID what
	ActGive    = "give"    // see giveQuietly
	ActGuild   = "guild"   // see guildQuietly
	ActParty   = "party"   // "open", "join <hero ID>", "ask <hero ID>", "go" or "leave"
	ActLook    = "look"    // drawn as what says; see lookKey. The one with no command
)

// asker is the hero behind a chat command, answered where they asked.
func (m *Manager) asker(msg chat.Message) player {
	return player{network: msg.Network, nick: msg.Nick, channel: msg.Channel, key: m.resolve(msg.Network, msg.Account, msg.Nick)}
}

// Act has the hero under key do something, and returns what came of it in
// words. ok is false for something no hero can do. Chat isn't told.
func (m *Manager) Act(key, do, what string) (said string, ok bool) {
	p := player{nick: HeroName(context.Background(), m.store, key), key: key}
	m.mu.Lock()
	for _, on := range m.rosterLocked() {
		if on.key == key {
			p.network, p.channel = on.network, on.channel // a feat they earn is announced as ever
			break
		}
	}
	m.mu.Unlock()
	switch do {
	case ActTravel:
		return m.setTravel(p, what), true
	case ActQuaff:
		return m.quaff(p), true
	case ActRest:
		return m.rest(p), true
	case ActBuy:
		return m.buy(p, what), true
	case ActEnchant:
		return m.enchant(p, what), true
	case ActBless:
		return m.bless(p), true
	case ActRevive:
		return m.revive(p), true
	case ActClass:
		return m.setClass(p, what), true
	case ActRace:
		return m.setRace(p, what), true
	case ActAlign:
		return m.setAlign(p, strings.Fields(what)), true
	case ActStash:
		return m.bank(p.nick, p.key, []string{"!rpg", ActStash, what}), true
	case ActEquip:
		return m.wear(p.nick, p.key, append([]string{"!rpg", ActEquip}, strings.Fields(what)...)), true
	case ActToss:
		return m.toss(p.nick, p.key, strings.Fields(what)), true
	case ActRebirth:
		return m.rebirthQuietly(p), true
	case ActDuel:
		return m.sparQuietly(p, what), true
	case ActGive:
		return m.giveQuietly(p, what), true
	case ActGuild:
		return m.guildQuietly(p, what), true
	case ActParty:
		return m.partyDo(p, strings.Fields(what), func(id string) (string, string) {
			if key, ok := HeroByID(context.Background(), m.store, id); ok {
				return key, ""
			}
			return "", "they aren't playing."
		}), true
	case ActLook:
		if !lookOK(what) {
			return "", false
		}
		return m.setLook(p, what), true
	}
	return "", false
}

// Offer is something a hero could do where they are.
type Offer struct {
	Do     string `json:"do"`
	What   string `json:"what,omitempty"`   // the slot, "potion", "mount", or which of the stash
	Level  int64  `json:"level,omitempty"`  // of what's for sale
	Rarity string `json:"rarity,omitempty"` // what enchanting makes it
	Price  int64  `json:"price,omitempty"`  // gold
	No     string `json:"no,omitempty"`     // why they can't, if they can't
}

// ReadOffers lists what the hero under key could do right now, besides travel and
// choosing who they are: whatever the town they're in is for, a draught if they
// carry one, what they wear into the stash and what's in it back out, and rebirth.
// Gear that wouldn't be an improvement isn't listed at the market.
//
// stash is theirs, from ReadStash: the offers about it are in the same order.
func ReadOffers(ctx context.Context, st store.Store, key string, stash []ItemView) []Offer {
	sheet, _ := st.HGetAll(ctx, sheetKey(key))
	out := []Offer{}
	if _, ok := sheet["level"]; !ok {
		return out
	}
	class, _ := st.GetStr(ctx, classKey(key))
	lvl := sheet["level"]
	add := func(o Offer, no string) {
		if no == "" && sheet["gold"] < o.Price {
			no = "not enough gold"
		}
		o.No = no
		out = append(out, o)
	}
	unless := func(ok bool, why string) string {
		if ok {
			return ""
		}
		return why
	}
	hurt := curHP(sheet, class) < maxHP(sheet, class) || poisoned(sheet)
	if sheet["pots"] > 0 && hurt {
		add(Offer{Do: ActQuaff}, "")
	}
	for _, slot := range itemSlots {
		if sheet[itemField(slot)] > 0 {
			add(Offer{Do: ActStash, What: slot}, unless(len(stash) < stashCap, "the stash is full"))
		}
	}
	for i, it := range stash {
		add(Offer{Do: ActEquip, What: fmt.Sprintf("%d %s %s %d", i+1, it.Rarity, it.Slot, it.Level)}, "") // as stashPick has it
	}
	if lvl >= rebirthLevel {
		add(Offer{Do: ActRebirth}, "")
	}
	x, y, placed := playerPos(sheet)
	t := atTown(x, y)
	if !placed || t == nil {
		return out
	}
	switch t.Service {
	case "inn":
		add(Offer{Do: ActRest}, unless(sheet["dmg"] != 0 || poisoned(sheet), "already at full health"))
	case "temple":
		add(Offer{Do: ActRevive, Price: revivePrice(lvl)}, unless(isDowned(sheet, class), "not downed"))
		add(Offer{Do: ActBless, Price: blessPrice(lvl)}, unless(!blessed(sheet), "already blessed"))
	case "market":
		mount, _ := st.GetStr(ctx, mountKey(key))
		add(Offer{Do: ActBuy, What: "potion", Price: potionPrice(lvl)}, "")
		add(Offer{Do: ActBuy, What: "mount", Price: mountPrice(lvl)}, unless(mount == "", "already have one"))
		for _, s := range itemSlots {
			if improves(sheet, s, lvl+1) {
				add(Offer{Do: ActBuy, What: s, Level: lvl + 1, Price: shopPrice(lvl)}, "")
			}
		}
		for _, s := range itemSlots {
			if have, cur := sheet[itemField(s)], sheet[rarityField(s)]; have > 0 && int(cur) < len(rarities)-1 {
				add(Offer{Do: ActEnchant, What: s, Rarity: rarityName(cur + 1), Price: enchantCost(have, cur)}, "")
			}
		}
	}
	return out
}
