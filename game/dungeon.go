package game

import (
	"context"
	"fmt"

	"github.com/castwright/questwright/chat"
)

// Dungeons are the payoff for wandering the map. While roaming you may stumble on
// one; entering starts a personal, multi-tick **delve**. Each tick you push into
// the next room — a lurking foe, a sprung trap, or a chest — and the final chamber
// holds the dungeon's lord, a fat purse, and guaranteed treasure. Get downed
// inside and you're dragged out, the delve lost.
//
// State is the "dgn" room counter on the sheet, "dgt" for how many there were to
// start with, and a string key with the dungeon's name — so a delve survives a
// restart.

const (
	dungeonOdds     = 60 // ~1-in-N chance per tick a roaming idler finds one
	dungeonMinRooms = 4
	dungeonMaxRooms = 7
)

var dungeonNames = []string{
	"the Sunken Crypt",
	"the Warrens of Ash",
	"the Hollow Spire",
	"the Drowned Vault",
	"the Gloomforge",
	"the Barrow of Kings",
	"the Serpent's Coil",
}

func dungeonKey(player string) string { return "rpg:dgn:" + player }

// dungeonOf returns the name of the dungeon a character is delving, or "".
func (m *Manager) dungeonOf(ctx context.Context, key string) string {
	name, _ := m.store.GetStr(ctx, dungeonKey(key))
	return name
}

// inDungeon reports whether a character is currently delving.
func (m *Manager) inDungeon(ctx context.Context, key string) bool {
	s, _ := m.store.HGetAll(ctx, sheetKey(key))
	return s["dgn"] > 0
}

// roomsIn is how many rooms the dungeon a sheet is in started with. A delve begun
// before that was kept only knows what's left.
func roomsIn(sheet map[string]int64) int64 { return max(sheet["dgt"], sheet["dgn"]) }

// exitDungeon clears the delve state.
func (m *Manager) exitDungeon(ctx context.Context, key string) {
	_ = m.store.HSet(ctx, sheetKey(key), "dgn", 0)
	_ = m.store.HSet(ctx, sheetKey(key), "dgt", 0)
	_ = m.store.Del(ctx, dungeonKey(key))
}

// maybeDiscoverDungeon rarely uncovers a dungeon for a roaming idler.
func (m *Manager) maybeDiscoverDungeon(ctx context.Context, p player) {
	if m.roll(dungeonOdds) != 0 {
		return
	}
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	if sheet["dgn"] > 0 || sheet["dest"] > 0 {
		return // already delving, or marching to a town
	}
	if x, y, _ := playerPos(sheet); atTown(x, y) != nil && m.rules.Name() == "stream" {
		return // in a town, whose inn they could use from down there
	}
	class, _ := m.store.GetStr(ctx, classKey(p.key))
	if isDowned(sheet, class) {
		return
	}
	rooms := int64(dungeonMinRooms + m.roll(dungeonMaxRooms-dungeonMinRooms+1))
	name := dungeonNames[m.roll(len(dungeonNames))]
	_ = m.store.HSet(ctx, sheetKey(p.key), "dgn", rooms)
	_ = m.store.HSet(ctx, sheetKey(p.key), "dgt", rooms)
	sheet["dgt"] = rooms
	_ = m.store.SetStr(ctx, dungeonKey(p.key), name)
	m.drama(p.network, p.channel,
		"🏚 %s stumbles on %s — %d rooms of darkness yawn ahead. they descend…", p, name, rooms)
	m.delved(p.key, class, sheet, Delve{Dungeon: name, Room: RoomFound, Left: rooms})
}

// dungeonTick delves a single room. The last room is the dungeon lord.
func (m *Manager) dungeonTick(ctx context.Context, p player) {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	rooms := sheet["dgn"]
	if rooms <= 0 {
		return
	}
	name := m.dungeonOf(ctx, p.key)
	class, _ := m.store.GetStr(ctx, classKey(p.key))
	lvl := sheet["level"]
	if m.rules.Name() == "stream" && isDowned(sheet, class) {
		return // something in the dark got them: the next room waits until they're up
	}

	if rooms == 1 { // the final chamber
		lord := monster{
			Name:   "the lord of " + name,
			AC:     16 + lvl/6,
			Atk:    6 + lvl/6,
			DmgDie: 10,
			HP:     60 + lvl*4,
			Gold:   120 + lvl*10,
		}
		if m.rules.Name() == "stream" {
			lord.DmgDie += max(lvl-toughest, 0) * 3 / 2
		}
		m.drama(p.network, p.channel, "🕯 %s reaches the final chamber of %s — %s awaits!", p, name, lord.Name)
		result := m.resolveFight(ctx, p, sheet, class, lord)
		after, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		room := Delve{Dungeon: name, Room: RoomLord, Foe: lord.Name, End: DelveLost}
		fled := result == FightFled && m.rules.Name() == "stream" // classic pays whoever's still standing
		if !isDowned(after, class) && !fled {
			plunder := m.harvestGold(200 + lvl*12)
			_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", plunder)
			m.bumpStat("gold", plunder)
			m.drama(p.network, p.channel, "🏆 %s plunders %s — +%dg and treasure hauled from the dark!", p, name, plunder)
			m.findItem(ctx, p, lvl+12) // guaranteed good spoils
			m.bumpStat("delves", 1)
			m.awardFeat(ctx, p, 1<<8) // Delver
			room.Gold, room.End = plunder, DelveCleared
		}
		if fled {
			m.drama(p.network, p.channel, "🏃 %s runs for daylight, and %s keeps its hoard.", p, name)
		}
		m.delved(p.key, class, after, room)
		m.exitDungeon(ctx, p.key)
		return
	}

	room := Delve{Dungeon: name, Left: rooms - 1}
	switch m.roll(3) {
	case 0: // something lurks
		mon := m.wildFoe(lvl, biomeOf(sheet["mx"], sheet["my"]))
		mon.HP += lvl // tougher in the dark
		m.drama(p.network, p.channel, "🕯 deeper into %s, %s meets %s.", name, p, mon.Name)
		m.resolveFight(ctx, p, sheet, class, mon)
		room.Room, room.Foe = RoomFoe, mon.Name
	case 1: // a chest
		g := m.harvestGold(int64(20 + m.roll(int(lvl)*4+30)))
		_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", g)
		m.bumpStat("gold", g)
		m.drama(p.network, p.channel, "💰 %s prises open a chest in %s — +%dg.", p, name, g)
		room.Room, room.Gold = RoomChest, g
	default: // a trap
		dmg := 2 + lvl/8
		m.damage(ctx, p.key, dmg)
		m.drama(p.network, p.channel, "🪤 a trap bites %s in %s — %d damage.", p, name, dmg)
		room.Room, room.Damage = RoomTrap, dmg
	}

	after, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	if isDowned(after, class) {
		m.drama(p.network, p.channel, "💀 %s is dragged senseless from %s — the delve is lost.", p, name)
		m.exitDungeon(ctx, p.key)
		room.End = DelveLost
		m.delved(p.key, class, after, room)
		return
	}
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "dgn", -1)
	m.delved(p.key, class, after, room)
}

// dungeonStatus answers !rpg dungeon.
func (m *Manager) dungeonStatus(msg chat.Message) string {
	ctx := context.Background()
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey))
	if len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	if sheet["dgn"] <= 0 {
		return msg.Nick + " is not delving. wander the wilds and you may find a way down."
	}
	return fmt.Sprintf("🏚 %s is delving %s — %s to go.", msg.Nick, m.dungeonOf(ctx, pkey), count(sheet["dgn"], "room", "rooms"))
}
