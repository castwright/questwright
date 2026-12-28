package game

// What a hero can find in a dungeon.
const (
	RoomFound = "found" // the way in: they've only just come across it
	RoomFoe   = "foe"
	RoomChest = "chest"
	RoomTrap  = "trap"
	RoomLord  = "lord" // the last room
)

// How a delve ended.
const (
	DelveCleared = "cleared"
	DelveLost    = "lost" // felled and dragged out, or ran from its lord
)

// Delve is one room of a dungeon, told once it's settled. A room with a foe in it
// has a Fight too, published just before.
type Delve struct {
	Dungeon string `json:"dungeon"`
	Room    string `json:"room"`
	Left    int64  `json:"left"`  // rooms still ahead
	Rooms   int64  `json:"rooms"` // how many there were to start with
	Foe     string `json:"foe,omitempty"`
	Gold    int64  `json:"gold,omitempty"`   // found here, not what a foe dropped
	Damage  int64  `json:"damage,omitempty"` // done by a trap
	HP      int64  `json:"hp"`               // the hero's, after
	MaxHP   int64  `json:"max_hp"`
	End     string `json:"end,omitempty"` // "cleared" or "lost", once it's over
}

// delved publishes a room, with the hero's health as the sheet has it.
func (m *Manager) delved(key, class string, sheet map[string]int64, d Delve) {
	d.Rooms = max(roomsIn(sheet), d.Left)
	d.HP, d.MaxHP = max(curHP(sheet, class), 0), maxHP(sheet, class)
	m.publish(Event{Kind: EventDelve, Hero: key, Delve: &d})
}

// What a hero can have done in town.
const (
	DidRest    = "rest"
	DidBuy     = "buy"
	DidEnchant = "enchant"
	DidBless   = "bless"
	DidRevive  = "revive"
)

// Visit is something a hero got done in a town.
type Visit struct {
	Town    string `json:"town"`
	Service string `json:"service"` // "inn", "market" or "temple"
	Did     string `json:"did"`
	Item    string `json:"item,omitempty"` // the slot, "potion" or "mount"
	Paid    int64  `json:"paid,omitempty"` // gold
}

func (m *Manager) visited(key string, t *town, did, item string, paid int64) {
	m.publish(Event{Kind: EventTown, Hero: key, Visit: &Visit{Town: t.Name, Service: t.Service, Did: did, Item: item, Paid: paid}})
}
