package game

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/store"
)

// This file exposes a read-only projection of the game state for readers
// outside the package (the live API). It deliberately lives in the idlerpg package so
// the Redis key schema (sheetKey/boardKey/classKey/itemField) stays in one place
// — a consumer never reconstructs raw keys.

// Ability is one D&D ability score and its modifier, for display.
type Ability struct {
	Name  string `json:"name"` // "STR", "DEX", …
	Score int64  `json:"score"`
	Mod   int64  `json:"mod"`
}

// ItemView is one equipped item, for display.
type ItemView struct {
	Slot   string   `json:"slot"`
	Level  int64    `json:"level"`
	Rarity string   `json:"rarity"` // "common" … "legendary"
	Name   string   `json:"name"`   // magic-item name, empty if unnamed
	Affix  []string `json:"affix"`  // magical properties, empty if plain
}

// CharView is a read-only snapshot of one character's sheet.
type CharView struct {
	Key        string          `json:"-"`           // canonical character key; private, so it's never sent
	ID         string          `json:"key"`         // the HeroID, which is what the public gets instead
	Name       string          `json:"name"`        // public name: see HeroName
	Level      int64           `json:"level"`       // current level
	Rebirths   int64           `json:"rebirths"`    // prestige count (times reborn)
	HP         int64           `json:"hp"`          // current hit points
	MaxHP      int64           `json:"max_hp"`      // hit-point ceiling
	Poisoned   bool            `json:"poisoned"`    // carrying venom (damage-over-time)
	Blessed    bool            `json:"blessed"`     // under a temple blessing (combat buff)
	Gold       int64           `json:"gold"`        // coin from monster kills
	Kills      int64           `json:"kills"`       // monsters slain
	TTL        int64           `json:"ttl"`         // seconds to the next level
	Power      int64           `json:"power"`       // total equipment power (sum of item levels)
	Title      string          `json:"title"`       // earned honorific (e.g. "the Dragonslayer"), empty if none yet
	Align      string          `json:"align"`       // full 9-point alignment, e.g. "chaotic evil" / "true neutral"
	AlignClass string          `json:"align_class"` // moral axis only ("good"/"neutral"/"evil"), for color styling
	Race       string          `json:"race"`        // chosen race, empty if unset
	Class      string          `json:"class"`       // class, empty if unset
	Look       string          `json:"look"`        // what they picked to look like, empty for the one they were dealt
	Pet        string          `json:"pet"`         // companion's kind (e.g. "wolf"), empty if none
	Mount      string          `json:"mount"`       // steed's name, empty if none
	Guild      string          `json:"guild"`       // guild name, empty if unaffiliated
	Dungeon    string          `json:"dungeon"`     // the dungeon being delved, empty if not underground
	Rooms      int64           `json:"rooms"`       // rooms left in that delve
	RoomsTotal int64           `json:"rooms_total"` // and how many it started with
	Draughts   int64           `json:"draughts"`    // healing draughts carried
	DuelWins   int64           `json:"duel_wins"`   // career spar wins
	Streams    int64           `json:"streams"`     // how many streams they've played in, where streamers share the world
	X          int             `json:"x"`           // map position; 0 until first placed
	Y          int             `json:"y"`           //
	Biome      string          `json:"biome"`       // the terrain there, empty until placed
	Location   string          `json:"location"`    // where on the map: at/travelling-to a town, or roaming
	Items      []ItemView      `json:"items"`       // equipped items (only non-empty slots), in slot order
	Abilities  []Ability       `json:"abilities"`   // the six ability scores, in canonical order (empty if unrolled)
	Feats      []string        `json:"feats"`       // earned one-time achievements, in display order
	Species    int             `json:"species"`     // distinct bestiary species slain
	SpeciesAll int             `json:"species_all"` // how many species exist
	Collection []BestiaryEntry `json:"collection"`  // items found, by rarity
}

// QuestView is a read-only snapshot of the active quest.
type QuestView struct {
	Kind     string   `json:"kind"`     // "time" or "map"
	Desc     string   `json:"desc"`     // the objective flavor text
	Members  []string `json:"members"`  // party display nicks, sorted
	Deadline int64    `json:"deadline"` // unix seconds the quest resolves ("time" quests)

	// Map quests: the party's position, the two waypoints, the current leg, and
	// the grid size — everything the play page needs to draw the journey.
	X       int `json:"x"`
	Y       int `json:"y"`
	X1      int `json:"x1"`
	Y1      int `json:"y1"`
	X2      int `json:"x2"`
	Y2      int `json:"y2"`
	Stage   int `json:"stage"`
	MapSize int `json:"map_size"`

	// Hunt quests: foes slain so far, and how many are needed.
	Target   int64 `json:"target"`
	Progress int64 `json:"progress"`
}

// MapDot is a player's position on the world map.
type MapDot struct {
	Key   string `json:"-"`
	ID    string `json:"key"` // the HeroID
	Name  string `json:"name"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	Level int64  `json:"level"`
}

// Town is a named landmark on the world map.
type Town struct {
	Name    string `json:"name"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Service string `json:"service"`
	Terrain string `json:"terrain"`
}

// WorldView is everything the play page needs to draw the world map: every placed
// player's position and the static towns.
type WorldView struct {
	Players []MapDot `json:"players"`
	Towns   []Town   `json:"towns"`
	Size    int      `json:"size"`
}

// ReadWorld returns the world map — up to limit placed players plus the towns.
func ReadWorld(ctx context.Context, store store.Store, limit int) (WorldView, error) {
	top, err := store.ZTop(ctx, boardKey(), limit)
	if err != nil {
		return WorldView{}, err
	}
	w := WorldView{Size: worldSize}
	for _, e := range towns {
		w.Towns = append(w.Towns, Town(e))
	}
	ids := readHeroIDs(ctx, store)
	for _, e := range top {
		sheet, _ := store.HGetAll(ctx, sheetKey(e.Member))
		if sheet["mx"] == 0 || sheet["my"] == 0 {
			continue // not placed on the map yet
		}
		w.Players = append(w.Players, MapDot{
			Key: e.Member, ID: ids.of(e.Member), Name: HeroName(ctx, store, e.Member), X: int(sheet["mx"]), Y: int(sheet["my"]), Level: sheet["level"],
		})
	}
	return w, nil
}

// ReadLeaderboard returns up to n characters ranked by level (highest first).
func ReadLeaderboard(ctx context.Context, store store.Store, n int) ([]CharView, error) {
	top, err := store.ZTop(ctx, boardKey(), n)
	if err != nil {
		return nil, err
	}
	out := make([]CharView, 0, len(top))
	for _, e := range top {
		out = append(out, readChar(ctx, store, e.Member))
	}
	return out, nil
}

// ReadChar returns one character's view by its canonical key, and whether that
// character is enrolled. Someone outside only has an ID: see HeroByID.
func ReadChar(ctx context.Context, store store.Store, key string) (CharView, bool) {
	sheet, err := store.HGetAll(ctx, sheetKey(key))
	if err != nil {
		return CharView{}, false
	}
	if _, ok := sheet["level"]; !ok {
		return CharView{}, false
	}
	return readChar(ctx, store, key), true
}

func readChar(ctx context.Context, store store.Store, key string) CharView {
	sheet, _ := store.HGetAll(ctx, sheetKey(key))
	class, _ := store.GetStr(ctx, classKey(key))
	race, _ := store.GetStr(ctx, raceKey(key))
	look, _ := store.GetStr(ctx, lookKey(key))
	pet, _ := store.GetStr(ctx, petKey(key))
	mount, _ := store.GetStr(ctx, mountKey(key))
	dgn, _ := store.GetStr(ctx, dungeonKey(key))
	gld := guildNameFor(ctx, store, key)
	var items []ItemView
	for _, s := range itemSlots {
		lvl := sheet[itemField(s)]
		if lvl <= 0 {
			continue
		}
		name, _ := store.GetStr(ctx, nameKey(key, s))
		items = append(items, ItemView{
			Slot: s, Level: lvl, Rarity: rarityName(sheet[rarityField(s)]), Name: name,
			Affix: affixNames(sheet[affixField(s)]),
		})
	}
	seen, speciesTotal := BestiaryProgress(ctx, store, key)
	var abil []Ability
	if sheet["str"] != 0 { // scores rolled
		for _, a := range abilityLabels {
			abil = append(abil, Ability{Name: a.label, Score: sheet[a.field], Mod: abilityMod(sheet[a.field])})
		}
	}
	biome := ""
	x, y, placed := playerPos(sheet)
	if placed {
		biome = biomeOf(x, y)
	}
	return CharView{
		Key:        key,
		ID:         HeroID(ctx, store, key),
		Name:       HeroName(ctx, store, key),
		Level:      sheet["level"],
		Rebirths:   sheet["reb"],
		HP:         curHP(sheet, class),
		MaxHP:      maxHP(sheet, class),
		Poisoned:   poisoned(sheet),
		Blessed:    blessed(sheet),
		Gold:       sheet["gold"],
		Kills:      sheet["kills"],
		TTL:        sheet["ttl"],
		Power:      itemSum(sheet),
		Title:      titleFor(sheet),
		Align:      fullAlign(sheet["law"], sheet["align"]),
		AlignClass: alignName(sheet["align"]),
		Race:       race,
		Look:       look,
		Class:      class,
		Pet:        pet,
		Mount:      mount,
		Guild:      gld,
		Dungeon:    dgn,
		Rooms:      sheet["dgn"],
		RoomsTotal: roomsIn(sheet),
		Draughts:   sheet["pots"],
		DuelWins:   sheet["duelw"],
		Streams:    sheet["streams"],
		X:          int(x),
		Y:          int(y),
		Biome:      biome,
		Location:   mapLocation(sheet),
		Items:      items,
		Abilities:  abil,
		Feats:      featList(sheet["feats"]),
		Species:    seen,
		SpeciesAll: speciesTotal,
		Collection: CollectionOf(ctx, store, key),
	}
}

// ReadStash returns the items a hero has banked, in the order !rpg equip
// numbers them.
func ReadStash(ctx context.Context, store store.Store, key string) []ItemView {
	blob, _ := store.GetStr(ctx, stashKey(key))
	var items []stashItem
	if blob == "" || json.Unmarshal([]byte(blob), &items) != nil {
		return []ItemView{}
	}
	out := make([]ItemView, 0, len(items))
	for _, it := range items {
		out = append(out, ItemView{
			Slot: it.Slot, Level: it.Level, Rarity: rarityName(it.Rarity), Name: it.Name, Affix: affixNames(it.Affix),
		})
	}
	return out
}

// mapLocation describes where a character is on the world map, for display.
func mapLocation(sheet map[string]int64) string {
	x, y, placed := playerPos(sheet)
	if !placed {
		return "not on the map yet"
	}
	if dest := sheet["dest"]; dest > 0 && int(dest) <= len(towns) {
		return "travelling to " + towns[dest-1].Name
	}
	if t := atTown(x, y); t != nil {
		return "at " + t.Name + " (" + t.Service + ")"
	}
	nt, _ := nearestTown(x, y)
	return "roaming, near " + nt.Name
}

// shownKey holds a hero's public name.
func shownKey(player string) string { return "rpg:shown:" + player }

// nameless is what a hero with no public name is called.
const nameless = "Hero"

// HeroName is how the hero under key is shown in public: the nick of the chat
// account that first named them, whichever linked one they're using now. For
// heroes nobody has seen since names were kept, an IRC hero's key is their
// nick, so it will do. A platform user ID or a linked account is private.
func HeroName(ctx context.Context, store store.Store, key string) string {
	if n := shownName(ctx, store, key); n != "" {
		return n
	}
	network, nick, found := strings.Cut(key, "|")
	if !found || account.IsPlatform(network) {
		return nameless
	}
	return nick
}

func shownName(ctx context.Context, store store.Store, key string) string {
	n, _ := store.GetStr(ctx, shownKey(key))
	return n
}

// Brief is the little of a hero it takes to draw them.
type Brief struct {
	Name        string // their public name, or "": never the key
	Class, Race string
	Level       int64
	HP, MaxHP   int64
}

// ReadBrief returns the brief for key, and whether there is such a hero. It
// reads far less than ReadChar, for callers that want many at once.
func ReadBrief(ctx context.Context, store store.Store, key string) (Brief, bool) {
	sheet, err := store.HGetAll(ctx, sheetKey(key))
	if err != nil {
		return Brief{}, false
	}
	level, ok := sheet["level"]
	if !ok {
		return Brief{}, false
	}
	class, _ := store.GetStr(ctx, classKey(key))
	race, _ := store.GetStr(ctx, raceKey(key))
	return Brief{
		Name: shownName(ctx, store, key), Class: class, Race: race,
		Level: level, HP: curHP(sheet, class), MaxHP: maxHP(sheet, class),
	}, true
}

// Figure is what it takes to draw a hero on the map.
type Figure struct {
	Class string `json:"class"`
	Race  string `json:"race"`            // empty if unset
	Look  string `json:"look,omitempty"`  // what they picked, if they did
	Pet   string `json:"pet"`             // companion's kind, empty if none
	Mount string `json:"mount,omitempty"` // steed's name
	Level int64  `json:"level"`
	X     int    `json:"x"` // 0 until first placed
	Y     int    `json:"y"`

	Dungeon    string `json:"dungeon,omitempty"`     // the one being delved
	Rooms      int64  `json:"rooms,omitempty"`       // rooms left in it
	RoomsTotal int64  `json:"rooms_total,omitempty"` // and how many it started with
}

// ReadFigure returns the figure for key, and whether there is such a hero.
func ReadFigure(ctx context.Context, store store.Store, key string) (Figure, bool) {
	sheet, err := store.HGetAll(ctx, sheetKey(key))
	if err != nil {
		return Figure{}, false
	}
	level, ok := sheet["level"]
	if !ok {
		return Figure{}, false
	}
	class, _ := store.GetStr(ctx, classKey(key))
	race, _ := store.GetStr(ctx, raceKey(key))
	pet, _ := store.GetStr(ctx, petKey(key))
	look, _ := store.GetStr(ctx, lookKey(key))
	mount, _ := store.GetStr(ctx, mountKey(key))
	f := Figure{Class: class, Race: race, Look: look, Pet: pet, Mount: mount, Level: level, X: int(sheet["mx"]), Y: int(sheet["my"])}
	if sheet["dgn"] > 0 {
		f.Dungeon, _ = store.GetStr(ctx, dungeonKey(key))
		f.Rooms, f.RoomsTotal = sheet["dgn"], roomsIn(sheet)
	}
	return f, true
}

// ReadPlace returns where on the map key's hero is, and whether they're on it.
func ReadPlace(ctx context.Context, store store.Store, key string) (x, y int, ok bool) {
	sheet, err := store.HGetAll(ctx, sheetKey(key))
	if err != nil {
		return 0, 0, false
	}
	px, py, placed := playerPos(sheet)
	return int(px), int(py), placed
}

// ReadQuest returns the active quest, or nil when none is running.
func ReadQuest(ctx context.Context, store store.Store) (*QuestView, error) {
	blob, err := store.GetStr(ctx, questKey())
	if err != nil {
		return nil, err
	}
	if blob == "" {
		return nil, nil
	}
	var q quest
	if json.Unmarshal([]byte(blob), &q) != nil {
		return nil, nil
	}
	members := questNicks(&q)
	sort.Strings(members)
	return &QuestView{
		Kind: q.Kind, Desc: q.Desc, Members: members, Deadline: q.Deadline,
		X: q.X, Y: q.Y, X1: q.X1, Y1: q.Y1, X2: q.X2, Y2: q.Y2,
		Stage: q.Stage, MapSize: mapSize,
		Target: q.Target, Progress: q.Progress,
	}, nil
}

// ReadFeed returns the most recent activity-feed events, newest first.
func ReadFeed(ctx context.Context, store store.Store, n int) ([]FeedEvent, error) {
	raw, err := store.ListRange(ctx, feedKey, n)
	if err != nil {
		return nil, err
	}
	out := make([]FeedEvent, 0, len(raw))
	for _, s := range raw {
		var e FeedEvent
		if json.Unmarshal([]byte(s), &e) == nil && e.Text != "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// RankRow is one entry in a Hall-of-Fame ranking.
type RankRow struct {
	Name  string `json:"name"`
	Key   string `json:"-"`
	ID    string `json:"key"` // the HeroID
	Value int64  `json:"value"`
}

// ReadRanking ranks every character by a sheet field, descending. "level" uses the
// leaderboard score directly; any other field (kills, gold, duelw, reb) is read
// from each sheet. Returns at most n rows.
func ReadRanking(ctx context.Context, store store.Store, field string, n int) ([]RankRow, error) {
	members, err := store.ZTop(ctx, boardKey(), 5000)
	if err != nil {
		return nil, err
	}
	rows := make([]RankRow, 0, len(members))
	ids := readHeroIDs(ctx, store)
	for _, e := range members {
		v := e.Score
		if field != "level" {
			s, _ := store.HGetAll(ctx, sheetKey(e.Member))
			v = s[field]
		}
		rows = append(rows, RankRow{Name: HeroName(ctx, store, e.Member), Key: e.Member, ID: ids.of(e.Member), Value: v})
	}
	return topRows(rows, n), nil
}

// ReadHeroKeys is everyone with a hero in the world kept in store.
func ReadHeroKeys(ctx context.Context, store store.Store) (map[string]bool, error) {
	members, err := store.ZTop(ctx, boardKey(), math.MaxInt32)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool, len(members))
	for _, e := range members {
		keys[e.Member] = true
	}
	return keys, nil
}

// topRows sorts rows highest first, ties by name, and keeps the first n.
func topRows(rows []RankRow, n int) []RankRow {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Value != rows[j].Value {
			return rows[i].Value > rows[j].Value
		}
		return rows[i].Name < rows[j].Name
	})
	if n > 0 && len(rows) > n {
		rows = rows[:n]
	}
	return rows
}

// HallBoard is one of the Hall of Fame's rankings.
type HallBoard struct {
	Title string    `json:"title"`
	Rows  []RankRow `json:"rows"` // best first; empty until someone has scored
}

// ReadHall returns the Hall of Fame: the top n heroes by level, kills, gold,
// duel wins and rebirths. Every hero has a level, but the other boards leave out
// anyone still on zero.
func ReadHall(ctx context.Context, store store.Store, n int) ([]HallBoard, error) {
	members, err := store.ZTop(ctx, boardKey(), 5000)
	if err != nil {
		return nil, err
	}
	boards := []struct{ title, field string }{
		{"Level", "level"}, {"Kills", "kills"}, {"Gold", "gold"}, {"Duel wins", "duelw"}, {"Rebirths", "reb"},
	}
	rows := make([][]RankRow, len(boards))
	ids := readHeroIDs(ctx, store)
	for _, e := range members {
		sheet, err := store.HGetAll(ctx, sheetKey(e.Member))
		if err != nil {
			return nil, err
		}
		name := HeroName(ctx, store, e.Member)
		for i, b := range boards {
			v := sheet[b.field]
			if b.field == "level" {
				v = e.Score
			} else if v <= 0 {
				continue
			}
			rows[i] = append(rows[i], RankRow{Name: name, Key: e.Member, ID: ids.of(e.Member), Value: v})
		}
	}
	out := make([]HallBoard, len(boards))
	for i, b := range boards {
		out[i] = HallBoard{Title: b.title, Rows: append([]RankRow{}, topRows(rows[i], n)...)}
	}
	return out, nil
}

// ReadHeroFeed returns up to n recent feed events that matter to the hero with this
// HeroID, newest first: their own news, and everyone's.
func ReadHeroFeed(ctx context.Context, store store.Store, id string, n int) ([]FeedEvent, error) {
	all, err := ReadFeed(ctx, store, feedCap)
	if err != nil {
		return nil, err
	}
	out := make([]FeedEvent, 0, n)
	for _, e := range all {
		if len(e.Who) == 0 || slices.Contains(e.Who, id) {
			if out = append(out, e); len(out) == n {
				break
			}
		}
	}
	return out, nil
}

// HasHeroes reports whether anyone has ever played in this world-scoped store.
func HasHeroes(ctx context.Context, st store.Store) (bool, error) {
	top, err := st.ZTop(ctx, boardKey(), 1)
	return len(top) > 0, err
}
