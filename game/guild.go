package game

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// Guilds are the durable social layer: heroes band together under a name, pool
// gold into a shared vault, and level a little faster whenever guildmates idle
// side by side. A guild's level is simply the sum of its members' levels, so a
// guild rises exactly as fast as the people in it.
//
// The whole roster lives in one JSON blob (like the quest and world boss), with
// an in-memory copy behind a mutex. Membership is a player key, so it follows a
// linked account across networks.

const (
	guildFoundCost = 500 // gold to found a guild — a real sink
	guildNameMax   = 24
	guildBonusPer  = 3  // % idle bonus per guildmate idling with you
	guildBonusCap  = 15 // ceiling on that bonus
	guildMaxSize   = 12
)

func guildsKey() string { return "rpg:guilds" }

// guild is one band of heroes. Members are player keys; Founder is one of them.
type guild struct {
	Name    string           `json:"name"`
	Founder string           `json:"founder"`
	Members []string         `json:"members"`
	Vault   int64            `json:"vault"`
	Perks   map[string]int64 `json:"perks,omitempty"`  // perk name -> level
	Raid    *guildRaid       `json:"raid,omitempty"`   // the active guild raid, if any
	Raided  int64            `json:"raided,omitempty"` // unix, when they last called one
}

// guildBook is every guild in the realm, keyed by the guild's slug.
type guildBook struct {
	Guilds map[string]*guild `json:"guilds"`
}

// GuildView is a read-only view of a guild.
type GuildView struct {
	Name    string `json:"name"`
	Founder string `json:"founder"`
	Members int    `json:"members"`
	Level   int64  `json:"level"` // summed levels of every member
	Vault   int64  `json:"vault"`
	Perks   string `json:"perks"`    // e.g. "swiftness 2, might 1"; empty when none bought
	Raid    string `json:"raid"`     // the active raid's name; empty when not raiding
	RaidPct int64  `json:"raid_pct"` // that raid's remaining HP percentage
}

// guildSlug is the lookup form of a guild name: lowercase, spaces collapsed.
func guildSlug(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func (m *Manager) loadGuilds(ctx context.Context) error {
	blob, err := m.store.GetStr(ctx, guildsKey())
	if err != nil || blob == "" {
		return err
	}
	var b guildBook
	if err := json.Unmarshal([]byte(blob), &b); err != nil {
		return fmt.Errorf("the guild book is damaged: %w", err)
	}
	if b.Guilds == nil {
		return nil
	}
	m.gmu.Lock()
	m.guilds = &b
	m.gmu.Unlock()
	return nil
}

// saveGuilds persists the book. The caller must not hold gmu. If the saved book
// couldn't be read at startup, ours is missing guilds, so it stays in memory.
func (m *Manager) saveGuilds(ctx context.Context) {
	if m.loadErr != nil {
		m.log.Error("guild book not saved: the stored one was never read", "err", m.loadErr)
		return
	}
	m.bookMu.Lock()
	defer m.bookMu.Unlock()
	m.gmu.Lock()
	blob, err := json.Marshal(m.guilds)
	m.gmu.Unlock()
	if err == nil {
		_ = m.store.SetStr(ctx, guildsKey(), string(blob))
	}
}

// book returns the in-memory guild book, creating it on first use. Callers must
// hold gmu.
func (m *Manager) book() *guildBook {
	if m.guilds == nil {
		m.guilds = &guildBook{Guilds: map[string]*guild{}}
	}
	if m.guilds.Guilds == nil {
		m.guilds.Guilds = map[string]*guild{}
	}
	return m.guilds
}

// guildOf returns the guild a player key belongs to, or nil.
func (m *Manager) guildOf(key string) *guild {
	m.gmu.Lock()
	defer m.gmu.Unlock()
	return m.guildWith(key)
}

// guildWith is guildOf for callers who hold gmu. Look again with it before
// touching a vault: they may have left since, and taken the guild with them.
func (m *Manager) guildWith(key string) *guild {
	for _, g := range m.book().Guilds {
		if slices.Contains(g.Members, key) {
			return g
		}
	}
	return nil
}

// guildPct is the idle-speed multiplier (percent) for a player, from how many of
// their guildmates are idling alongside them. Guildless or alone: no change.
func (m *Manager) guildPct(key string, roster []player) int64 {
	g := m.guildOf(key)
	if g == nil {
		return 100
	}
	together := 0
	m.gmu.Lock()
	for _, p := range roster {
		if slices.Contains(g.Members, p.key) {
			together++
		}
	}
	m.gmu.Unlock()
	if together <= 1 {
		return 100
	}
	bonus := int64((together - 1) * guildBonusPer)
	if bonus > guildBonusCap {
		bonus = guildBonusCap
	}
	return 100 + bonus
}

// dropFromGuild removes a player from whatever guild they're in, disbanding it if
// they were the last one out, and returns what was left in its vault if so. Used
// by leave and by character resets.
func (m *Manager) dropFromGuild(ctx context.Context, key string) (left int64) {
	m.gmu.Lock()
	for slug, g := range m.book().Guilds {
		kept := g.Members[:0]
		for _, member := range g.Members {
			if member != key {
				kept = append(kept, member)
			}
		}
		g.Members = kept
		if len(g.Members) == 0 {
			left += g.Vault
			delete(m.book().Guilds, slug)
		} else if g.Founder == key {
			g.Founder = g.Members[0] // the mantle passes
		}
	}
	m.gmu.Unlock()
	m.saveGuilds(ctx)
	return left
}

// ReadGuilds returns every guild, richest in levels first.
func ReadGuilds(ctx context.Context, store store.Store) ([]GuildView, error) {
	blob, err := store.GetStr(ctx, guildsKey())
	if err != nil || blob == "" {
		return nil, err
	}
	var b guildBook
	if json.Unmarshal([]byte(blob), &b) != nil {
		return nil, nil
	}
	out := make([]GuildView, 0, len(b.Guilds))
	for _, g := range b.Guilds {
		var level int64
		for _, member := range g.Members {
			sheet, _ := store.HGetAll(ctx, sheetKey(member))
			level += sheet["level"]
		}
		gv := GuildView{
			Name: g.Name, Founder: HeroName(ctx, store, g.Founder),
			Members: len(g.Members), Level: level, Vault: g.Vault,
			Perks: strings.TrimPrefix(perkSummary(g.Perks), " · perks: "),
		}
		if g.Raid != nil {
			gv.Raid = g.Raid.Name
			if g.Raid.MaxHP > 0 && g.Raid.HP > 0 {
				gv.RaidPct = g.Raid.HP * 100 / g.Raid.MaxHP
			}
		}
		out = append(out, gv)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level > out[j].Level
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// guildNameFor reads a player's guild name straight from the store, for
// readers with no Manager.
func guildNameFor(ctx context.Context, store store.Store, key string) string {
	blob, err := store.GetStr(ctx, guildsKey())
	if err != nil || blob == "" {
		return ""
	}
	var b guildBook
	if json.Unmarshal([]byte(blob), &b) != nil {
		return ""
	}
	for _, g := range b.Guilds {
		for _, member := range g.Members {
			if member == key {
				return g.Name
			}
		}
	}
	return ""
}

// guildLevel sums the levels of the given members.
func (m *Manager) guildLevel(ctx context.Context, members []string) int64 {
	var total int64
	for _, member := range members {
		sheet, _ := m.store.HGetAll(ctx, sheetKey(member))
		total += sheet["level"]
	}
	return total
}

// guildBoard answers !rpg guilds — the guild leaderboard.
func (m *Manager) guildBoard() string {
	views, _ := ReadGuilds(context.Background(), m.store)
	if len(views) == 0 {
		return "no guilds yet. !rpg guild create <name> to found the first."
	}
	if len(views) > 5 {
		views = views[:5]
	}
	parts := make([]string, len(views))
	for i, v := range views {
		parts[i] = fmt.Sprintf("%d. %s (lvl %d, %d members)", i+1, v.Name, v.Level, v.Members)
	}
	return "🛡 guilds — " + strings.Join(parts, " · ")
}

// guildCmd handles the whole !rpg guild <verb> family.
func (m *Manager) guildCmd(msg chat.Message, fields []string) string {
	ctx := context.Background()
	key := m.resolve(msg.Network, msg.Account, msg.Nick)
	if s, _ := m.store.HGetAll(ctx, sheetKey(key)); len(s) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	if len(fields) < 3 {
		return m.guildStatus(ctx, msg.Nick, key)
	}
	switch strings.ToLower(fields[2]) {
	case "create", "found":
		guildless := m.guildOf(key) == nil
		out := m.guildCreate(ctx, msg.Nick, key, strings.Join(fields[3:], " "))
		if guildless && m.guildOf(key) != nil { // the founding took
			m.awardFeat(ctx, player{network: msg.Network, nick: msg.Nick, channel: msg.Channel, key: key}, 1<<9)
		}
		return out
	case "join":
		return m.guildJoin(ctx, msg.Nick, key, strings.Join(fields[3:], " "))
	case "leave":
		return m.guildLeave(ctx, msg.Nick, key)
	case "deposit", "donate":
		return m.guildDeposit(ctx, msg.Nick, key, fields)
	case "raid":
		return m.callRaid(ctx, msg.Network, msg.Channel, msg.Nick, key)
	case "perk", "perks":
		return m.perkCmd(ctx, msg.Nick, key, fields)
	}
	return m.guildStatus(ctx, msg.Nick, key) // "!rpg guild <name>" reads as a lookup
}

func (m *Manager) guildStatus(ctx context.Context, nick, key string) string {
	g := m.guildOf(key)
	if g == nil {
		return nick + " belongs to no guild. !rpg guild create <name>, or join one."
	}
	m.gmu.Lock()
	members := append([]string(nil), g.Members...)
	name, vault := g.Name, g.Vault
	perks := perkSummary(g.Perks)
	raid := raidStatus(g, m.now().Unix())
	m.gmu.Unlock()
	names := make([]string, len(members))
	for i, member := range members {
		names[i] = HeroName(ctx, m.store, member)
	}
	sort.Strings(names)
	return fmt.Sprintf("🛡 %s — level %d · vault %dg%s%s · %s",
		name, m.guildLevel(ctx, members), vault, perks, raid, strings.Join(names, ", "))
}

func (m *Manager) guildCreate(ctx context.Context, nick, key, name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "name your guild: !rpg guild create <name>"
	}
	if utf8.RuneCountInString(name) > guildNameMax {
		return fmt.Sprintf("that name is too long — %d characters at most.", guildNameMax)
	}
	m.smu.Lock()
	defer m.smu.Unlock()
	if m.guildOf(key) != nil {
		return nick + " is already in a guild. !rpg guild leave first."
	}
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	if sheet["gold"] < guildFoundCost {
		return fmt.Sprintf("founding a guild costs %dg — %s has %dg.", guildFoundCost, nick, sheet["gold"])
	}
	slug := guildSlug(name)
	m.gmu.Lock()
	if _, taken := m.book().Guilds[slug]; taken {
		m.gmu.Unlock()
		return "a guild by that name already stands."
	}
	if m.guildWith(key) != nil { // joined one while we looked
		m.gmu.Unlock()
		return nick + " is already in a guild. !rpg guild leave first."
	}
	m.book().Guilds[slug] = &guild{Name: name, Founder: key, Members: []string{key}}
	m.gmu.Unlock()
	c := m.change()
	c.add(ctx, key, "gold", -guildFoundCost)
	if m.undone(ctx, c) {
		m.gmu.Lock()
		delete(m.book().Guilds, slug)
		m.gmu.Unlock()
		return notSaved
	}
	m.saveGuilds(ctx)
	return fmt.Sprintf("🛡 %s founds %s for %dg. !rpg guild join %s to stand with them.", nick, name, guildFoundCost, name)
}

func (m *Manager) guildJoin(ctx context.Context, nick, key, name string) string {
	if name == "" {
		return "join which guild? !rpg guild join <name>"
	}
	slug := guildSlug(name)
	m.gmu.Lock()
	if m.guildWith(key) != nil {
		m.gmu.Unlock()
		return nick + " is already in a guild. !rpg guild leave first."
	}
	g, ok := m.book().Guilds[slug]
	if !ok {
		m.gmu.Unlock()
		return "no guild by that name. !rpg guilds lists them."
	}
	if len(g.Members) >= guildMaxSize {
		m.gmu.Unlock()
		return fmt.Sprintf("%s is full (%d members).", g.Name, guildMaxSize)
	}
	g.Members = append(g.Members, key)
	gname := g.Name
	m.gmu.Unlock()
	m.saveGuilds(ctx)
	return fmt.Sprintf("🛡 %s joins %s. idle together and you both rise faster.", nick, gname)
}

func (m *Manager) guildLeave(ctx context.Context, nick, key string) string {
	g := m.guildOf(key)
	if g == nil {
		return nick + " belongs to no guild."
	}
	name := g.Name
	left := m.dropFromGuild(ctx, key)
	if left > 0 && m.rules.Name() == "stream" { // classic lets it go down with the guild
		if _, err := m.store.HIncr(ctx, sheetKey(key), "gold", left); err != nil {
			m.log.Warn("a vault wasn't paid out, so its guild stands", "err", err)
			m.gmu.Lock()
			if slug := guildSlug(name); m.book().Guilds[slug] == nil {
				g.Members, g.Vault = []string{key}, left
				m.book().Guilds[slug] = g
			}
			m.gmu.Unlock()
			m.saveGuilds(ctx)
			return notSaved
		}
		return fmt.Sprintf("🛡 %s leaves %s, the last one out, and takes the %dg left in its vault.", nick, name, left)
	}
	return fmt.Sprintf("🛡 %s leaves %s.", nick, name)
}

func (m *Manager) guildDeposit(ctx context.Context, nick, key string, fields []string) string {
	if m.guildOf(key) == nil {
		return nick + " belongs to no guild."
	}
	if len(fields) < 4 {
		return "deposit how much? !rpg guild deposit <gold>"
	}
	amt, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || amt <= 0 {
		return "deposit a positive amount of gold."
	}
	m.smu.Lock()
	defer m.smu.Unlock()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	if sheet["gold"] < amt {
		return fmt.Sprintf("%s has only %dg.", nick, sheet["gold"])
	}
	c := m.change()
	c.add(ctx, key, "gold", -amt)
	if m.undone(ctx, c) {
		return notSaved
	}
	m.gmu.Lock()
	g := m.guildWith(key)
	if g == nil { // it broke up while they were paying
		m.gmu.Unlock()
		_, _ = m.store.HIncr(ctx, sheetKey(key), "gold", amt)
		return nick + " belongs to no guild."
	}
	g.Vault += amt
	name, vault := g.Name, g.Vault
	m.gmu.Unlock()
	m.saveGuilds(ctx)
	return fmt.Sprintf("🛡 %s gives %dg to %s — the vault holds %dg.", nick, amt, name, vault)
}
