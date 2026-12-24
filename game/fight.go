package game

// How a fight ended.
const (
	FightWon  = "won"
	FightFled = "fled" // neither side fell
	FightLost = "lost" // the hero was felled
)

// Fight is one hero's fight, kept as it's fought so a client can act it out.
// Keeping it never rolls a die: the game plays the same with nobody watching.
type Fight struct {
	Foe     string  `json:"foe"`               // as the feed names it: "a dire wolf"
	Boss    bool    `json:"boss"`              // a named boss, or the lord of a dungeon
	Biome   string  `json:"biome"`             // the terrain it's fought in
	Dungeon string  `json:"dungeon,omitempty"` // the dungeon, when it's fought underground
	HP      int64   `json:"hp"`                // the hero's health going in
	MaxHP   int64   `json:"max_hp"`
	FoeHP   int64   `json:"foe_hp"` // the foe's, which is also its most
	Rounds  []Round `json:"rounds"`
	Result  string  `json:"result"`           // "won", "fled" or "lost"
	Gold    int64   `json:"gold,omitempty"`   // coin won
	Closer  int64   `json:"closer,omitempty"` // seconds won off the next level
}

// Round is one exchange of blows: what each side lost to the other, then where
// that left them. A hero can heal in a round, so HP isn't only what Taken left.
type Round struct {
	Dealt int64 `json:"dealt"` // to the foe, by any means
	Taken int64 `json:"taken"` // by the hero
	Crit  bool  `json:"crit,omitempty"`
	HP    int64 `json:"hp"`     // the hero's, after
	FoeHP int64 `json:"foe_hp"` // the foe's, after
}
