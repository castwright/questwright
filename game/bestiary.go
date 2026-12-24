package game

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// The bestiary is the completionist's thread: every species you slay is recorded,
// so "level up" stops being the only goal. A character can chase the last few
// unseen beasts for years. The collection log does the same for loot rarity.
//
// Two hashes per character — species → kills, rarity → finds — plus a realm-wide
// species tally the play page renders as a field guide.

func realmBestiaryKey() string           { return "rpg:bt:realm" }
func collectionKey(player string) string { return "rpg:coll:" + player }

func bestiaryKey(player string) string {
	if player == "realm" { // an account can be called that, and the realm's tally had the key first
		return "rpg:bt-hero:realm"
	}
	return "rpg:bt:" + player
}

// speciesNames lists every foe in the bestiary table, sorted: the ones it takes to
// complete the guide. Legends are recorded too, but nobody's guide waits on
// one. Dynamic foes (dungeon lords, world bosses) are neither.
func speciesNames() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(bestiary))
	for _, mon := range bestiary {
		if !seen[mon.Name] {
			seen[mon.Name] = true
			out = append(out, mon.Name)
		}
	}
	sort.Strings(out)
	return out
}

// Legends that used to go by another name. Kills are kept under the name of the
// day, so slain counts them for whoever it is now.
var renamed = map[string]string{
	"the Tarrasque":                    "the Unmoved Mountain",
	"the Lich-King Vol'kresh":          "Old Vathrek, the Grave Regent",
	"Tiamat, Queen of Dragons":         "Skarnveth, Mother of Wyrms",
	"Asmodeus, Lord of the Nine Hells": "Malgrath, Keeper of the Pit",
}

// slain reads a tally of kills by foe.
func slain(ctx context.Context, store store.Store, key string) (map[string]int64, error) {
	counts, err := store.HGetAll(ctx, key)
	for old, now := range renamed {
		if n, ok := counts[old]; ok {
			counts[now] += n
			delete(counts, old)
		}
	}
	return counts, err
}

// isLegend reports whether a name is one of the named bosses.
func isLegend(name string) bool {
	return slices.ContainsFunc(bosses, func(b monster) bool { return b.Name == name })
}

// isCatalogued reports whether a name belongs in the guide: a species or a
// legend, not a generated foe.
func isCatalogued(name string) bool {
	return isLegend(name) || slices.ContainsFunc(bestiary, func(b monster) bool { return b.Name == name })
}

// recordKill credits a slain species or legend to the character and the realm.
func (m *Manager) recordKill(ctx context.Context, key, name string) {
	if !isCatalogued(name) {
		return // a dungeon lord or world boss
	}
	_, _ = m.store.HIncr(ctx, bestiaryKey(key), name, 1)
	_, _ = m.store.HIncr(ctx, realmBestiaryKey(), name, 1)
}

// recordFind credits a found item's rarity to the character's collection log.
func (m *Manager) recordFind(ctx context.Context, key, rarity string) {
	_, _ = m.store.HIncr(ctx, collectionKey(key), rarity, 1)
}

// BestiaryEntry is one species or legend and how often it's fallen.
type BestiaryEntry struct {
	Name  string `json:"name"`
	Kills int64  `json:"kills"`
	Boss  bool   `json:"boss"`
}

// ReadBestiary returns the realm's field guide: every species by name, then every
// legend from the weakest up, with how many have fallen realm-wide (0 for the ones
// nobody has beaten yet).
func ReadBestiary(ctx context.Context, store store.Store) ([]BestiaryEntry, error) {
	counts, err := slain(ctx, store, realmBestiaryKey())
	if err != nil {
		return nil, err
	}
	names := speciesNames()
	out := make([]BestiaryEntry, 0, len(names)+len(bosses))
	for _, n := range names {
		out = append(out, BestiaryEntry{Name: n, Kills: counts[n]})
	}
	legends := slices.SortedFunc(slices.Values(bosses), func(a, b monster) int { return cmp.Compare(a.MinLvl, b.MinLvl) })
	for _, b := range legends {
		out = append(out, BestiaryEntry{Name: b.Name, Kills: counts[b.Name], Boss: true})
	}
	return out, nil
}

// charBestiary returns how many distinct species a character has slain, and the
// total number that exist.
func (m *Manager) charBestiary(ctx context.Context, key string) (seen, total int) {
	counts, _ := slain(ctx, m.store, bestiaryKey(key))
	for _, n := range speciesNames() {
		if counts[n] > 0 {
			seen++
		}
	}
	return seen, len(speciesNames())
}

// BestiaryProgress reports a character's species progress for their sheet.
func BestiaryProgress(ctx context.Context, store store.Store, key string) (seen, total int) {
	counts, _ := slain(ctx, store, bestiaryKey(key))
	for _, n := range speciesNames() {
		if counts[n] > 0 {
			seen++
		}
	}
	return seen, len(speciesNames())
}

// CollectionOf returns a character's rarity find-counts, commonest tier first.
func CollectionOf(ctx context.Context, store store.Store, key string) []BestiaryEntry {
	counts, _ := store.HGetAll(ctx, collectionKey(key))
	out := make([]BestiaryEntry, 0, len(rarities))
	for _, r := range rarities {
		if n := counts[r.name]; n > 0 {
			out = append(out, BestiaryEntry{Name: r.name, Kills: n})
		}
	}
	return out
}

// bestiaryStatus answers !rpg bestiary — species progress, the favourite prey,
// and the rarest thing you've dug up.
func (m *Manager) bestiaryStatus(msg chat.Message, fields []string) string {
	ctx := context.Background()
	name := msg.Nick
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	if len(fields) >= 3 {
		name = fields[2]
		pkey = m.lookup(ctx, msg.Network, name)
	}
	if s, _ := m.store.HGetAll(ctx, sheetKey(pkey)); len(s) == 0 {
		return name + " isn't playing. !rpg to start the grind."
	}
	seen, total := m.charBestiary(ctx, pkey)
	counts, _ := slain(ctx, m.store, bestiaryKey(pkey))

	out := fmt.Sprintf("📖 %s's bestiary — %d/%d species", name, seen, total)
	legends := 0
	for _, b := range bosses {
		if counts[b.Name] > 0 {
			legends++
		}
	}
	if legends > 0 {
		out += fmt.Sprintf(" · legends: %d/%d", legends, len(bosses))
	}
	if top, n := topCount(counts); top != "" {
		out += fmt.Sprintf(" · favourite prey: %s (%d)", top, n)
	}
	if coll := CollectionOf(ctx, m.store, pkey); len(coll) > 0 {
		parts := make([]string, len(coll))
		for i, c := range coll {
			parts[i] = fmt.Sprintf("%s %d", c.Name, c.Kills)
		}
		out += " · finds: " + strings.Join(parts, ", ")
	}
	if seen == total && total > 0 {
		out += " — the guide is complete!"
	}
	return out
}

// topCount returns the highest-counted key in a tally, ties broken by name.
func topCount(counts map[string]int64) (string, int64) {
	best, bestN := "", int64(0)
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if counts[n] > bestN {
			best, bestN = n, counts[n]
		}
	}
	return best, bestN
}
