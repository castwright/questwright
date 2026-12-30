package game

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/castwright/questwright/store"
)

// GuildPerk is a perk as a guild has it.
type GuildPerk struct {
	Name  string `json:"name"`
	Desc  string `json:"desc"`
	Level int64  `json:"level"`
	Max   int64  `json:"max"`
	Price int64  `json:"price"` // of the next level, from the vault; 0 once there isn't one
}

// OwnGuild is a guild as its members see it.
type OwnGuild struct {
	Name      string      `json:"name"`
	Members   []string    `json:"members"` // sorted
	Vault     int64       `json:"vault"`
	Perks     []GuildPerk `json:"perks"`
	Raid      string      `json:"raid"`       // who they're fighting, empty if nobody
	RaidPct   int64       `json:"raid_pct"`   // how much of it is left
	RaidPrice int64       `json:"raid_price"` // to call one, from the vault
	Raided    int64       `json:"raided"`     // unix, when they last did. On stream there are two hours between them
}

// ReadOwnGuild is the guild of the hero under key, or nil if they're in none.
func ReadOwnGuild(ctx context.Context, st store.Store, key string) (*OwnGuild, error) {
	blob, err := st.GetStr(ctx, guildsKey())
	if err != nil || blob == "" {
		return nil, err
	}
	var b guildBook
	if err := json.Unmarshal([]byte(blob), &b); err != nil {
		return nil, err
	}
	for _, g := range b.Guilds {
		if !slices.Contains(g.Members, key) {
			continue
		}
		out := &OwnGuild{Name: g.Name, Vault: g.Vault, RaidPrice: guildRaidCost, Raided: g.Raided}
		for _, member := range g.Members {
			out.Members = append(out.Members, HeroName(ctx, st, member))
		}
		slices.Sort(out.Members)
		for _, p := range guildPerkList {
			has := GuildPerk{Name: p.name, Desc: p.desc, Level: g.Perks[p.name], Max: p.max}
			if has.Level < p.max {
				has.Price = perkCost(p, has.Level)
			}
			out.Perks = append(out.Perks, has)
		}
		if g.Raid != nil {
			out.Raid = g.Raid.Name
			if g.Raid.MaxHP > 0 {
				out.RaidPct = max(0, g.Raid.HP*100/g.Raid.MaxHP)
			}
		}
		return out, nil
	}
	return nil, nil
}

// guildQuietly is !rpg guild from the page: "join <name>", "leave", "deposit <gold>",
// "perk <name>" or "raid". Chat isn't told, except how a raid goes. Founding one stays
// in chat: the name is anybody's choice, and that's where moderators would see it.
func (m *Manager) guildQuietly(p player, what string) string {
	words := strings.Fields(what)
	do := ""
	if len(words) > 0 {
		do = words[0]
	}
	ctx := context.Background()
	if _, ok := m.HeroLevel(p.key); !ok {
		return "you're not playing. !rpg to start the grind."
	}
	args := append([]string{"!rpg", "guild"}, words...)
	switch do {
	case "join":
		return m.guildJoin(ctx, p.nick, p.key, strings.Join(words[1:], " "))
	case "leave":
		return m.guildLeave(ctx, p.nick, p.key)
	case "deposit":
		return m.guildDeposit(ctx, p.nick, p.key, args)
	case "perk":
		return m.perkCmd(ctx, p.nick, p.key, args)
	case "raid":
		if !m.IsOnline(p.key) {
			return p.nick + " has to be online to call a raid."
		}
		line, refusal := m.summonRaid(ctx, p.network, p.channel, p.nick, p.key)
		if refusal != "" {
			return refusal
		}
		m.record(line)
		return line
	}
	return "join, leave, deposit, perk or raid? found one in chat, with !rpg guild create <name>."
}
