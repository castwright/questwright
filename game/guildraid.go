package game

import (
	"cmp"
	"context"
	"fmt"
	"maps"
)

// A guild raid is the world boss made personal: a guild spends its vault to call
// down a champion, and only that guild's members can fight it. Damage is tracked
// per member, the spoils are split, and the biggest contributor takes a bonus —
// so a guild's gold turns into a shared story instead of sitting in a chest.
//
// The raid rides inside the guild blob, so it persists with everything else.

const (
	guildRaidCost     = 1000        // vault gold to call a raid
	guildRaidDuration = 900         // seconds before the champion departs
	guildRaidFight    = 360         // seconds the members online should take to beat it, on stream
	guildRaidRest     = 2 * 60 * 60 // seconds from one raid to the next, on stream
)

var guildRaidFoes = []string{
	"the Iron Sepulchre",
	"Ymirrath, the Frost Colossus",
	"the Choir of Ashes",
	"Vharos, Herald of the Deep",
	"the Sunken Titan",
	"Malgrith the Oathbreaker",
}

// guildRaid is one guild's active raid. Exported fields round-trip through JSON.
type guildRaid struct {
	Name     string            `json:"name"`
	HP       int64             `json:"hp"`
	MaxHP    int64             `json:"maxhp"`
	Deadline int64             `json:"deadline"`
	Network  string            `json:"net"`
	Channel  string            `json:"chan"`
	Damage   map[string]int64  `json:"dmg"`
	Names    map[string]string `json:"names"`
	LastPct  int64             `json:"lastpct"`
	Purse    int64             `json:"purse"` // what the spoils are worked out from; 0 in one saved before it had its own
}

// callRaid answers "!rpg guild raid": spend the vault to summon a champion.
func (m *Manager) callRaid(ctx context.Context, network, channel, nick, key string) string {
	line, refusal := m.summonRaid(ctx, network, channel, nick, key)
	if refusal == "" {
		m.answer(network, channel, "%s", line)
	}
	return refusal
}

// summonRaid is what callRaid does, all but the telling. News of the raid goes to
// that channel.
func (m *Manager) summonRaid(ctx context.Context, network, channel, nick, key string) (line, refusal string) {
	g := m.guildOf(key)
	if g == nil {
		return "", nick + " belongs to no guild."
	}
	m.gmu.Lock()
	if why := m.cantRaid(g); why != "" {
		m.gmu.Unlock()
		return "", why
	}
	members := append([]string(nil), g.Members...)
	gname := g.Name
	m.gmu.Unlock()

	// Every member counts toward the spoils. On stream it's only the ones here to fight
	// it, for the spoils and the champion's HP alike, or one hero could call raids for the
	// sake of a dozen who are asleep. Whoever calls is here.
	here := map[string]bool{key: true}
	for _, p := range m.snapshot() {
		here[p.key] = true
	}
	var lvlSum, blow int64
	for _, member := range members {
		s, _ := m.store.HGetAll(ctx, sheetKey(member))
		if here[member] || m.rules.Name() != "stream" {
			lvlSum += s["level"] + 1
			blow += worldBossDamage(s)
		}
	}
	purse := 300 + lvlSum*30
	hp := purse
	if m.rules.Name() == "stream" {
		hp = blow * m.ticksIn(guildRaidFight)
	}
	r := &guildRaid{
		Name:     guildRaidFoes[m.roll(len(guildRaidFoes))],
		HP:       hp,
		MaxHP:    hp,
		Deadline: m.now().Unix() + guildRaidDuration,
		Network:  network,
		Channel:  channel,
		Damage:   map[string]int64{},
		Names:    map[string]string{},
		LastPct:  100,
		Purse:    purse,
	}
	m.gmu.Lock()
	if m.guildWith(key) != g {
		m.gmu.Unlock()
		return "", nick + " has just left " + gname + "."
	}
	if why := m.cantRaid(g); why != "" { // another member got there first
		m.gmu.Unlock()
		return "", why
	}
	g.Vault -= guildRaidCost
	g.Raid, g.Raided = r, m.now().Unix()
	m.gmu.Unlock()
	m.saveGuilds(ctx)

	return fmt.Sprintf("🛡️⚔️ %s calls a GUILD RAID — %s answers with %d HP! only %s may strike it.", gname, r.Name, hp, gname), ""
}

// cantRaid is why g can't call a raid now, or "". Callers must hold gmu.
func (m *Manager) cantRaid(g *guild) string {
	if g.Raid != nil {
		return fmt.Sprintf("%s is already fighting %s.", g.Name, g.Raid.Name)
	}
	if wait := g.Raided + guildRaidRest - m.now().Unix(); wait > 0 && m.rules.Name() == "stream" {
		return fmt.Sprintf("%s has to rest another %s before the next raid.", g.Name, dur(wait))
	}
	if g.Vault < guildRaidCost {
		return fmt.Sprintf("calling a raid costs %dg from the vault — %s holds %dg.", guildRaidCost, g.Name, g.Vault)
	}
	return ""
}

// guildRaidTick advances every guild's raid: guildmates present chip damage,
// milestones are announced, and victory or the deadline resolves it.
func (m *Manager) guildRaidTick(ctx context.Context) {
	type active struct {
		guild *guild
		raid  *guildRaid
		late  bool
	}
	var running []active
	m.gmu.Lock()
	for _, g := range m.book().Guilds {
		if g.Raid != nil {
			running = append(running, active{g, g.Raid, m.now().Unix() >= g.Raid.Deadline})
		}
	}
	m.gmu.Unlock()
	if len(running) == 0 {
		return
	}
	roster := m.snapshot()
	changed := false

	for _, a := range running {
		r := a.raid
		if a.late {
			m.drama(r.Network, r.Channel,
				"🌑 %s departs unbroken — %s's vault bought only a story.", r.Name, a.guild.Name)
			m.gmu.Lock()
			a.guild.Raid = nil
			m.gmu.Unlock()
			changed = true
			continue
		}
		// Only this guild's online members land blows. Work them out first: gmu
		// isn't held while reading the store.
		type blow struct {
			key, name string
			dmg       int64
		}
		var blows []blow
		var total int64
		for _, p := range roster {
			if m.guildOf(p.key) != a.guild {
				continue
			}
			s, _ := m.store.HGetAll(ctx, sheetKey(p.key))
			dmg := worldBossDamage(s)
			total += dmg
			blows = append(blows, blow{p.key, m.publicName(p), dmg})
		}
		if total == 0 {
			continue // no guildmates around this tick
		}
		changed = true
		m.gmu.Lock()
		for _, b := range blows {
			r.Damage[b.key] += b.dmg
			r.Names[b.key] = b.name
		}
		r.HP -= total
		hp, last, pct := r.HP, r.LastPct, int64(0)
		if hp > 0 {
			pct = hp * 100 / r.MaxHP
		}
		r.LastPct = pct
		m.gmu.Unlock()
		for _, milestone := range []int64{75, 50, 25} {
			if last > milestone && pct <= milestone {
				m.drama(r.Network, r.Channel, "⚔️ %s is at %d%% — %s presses on!", r.Name, milestone, a.guild.Name)
			}
		}
		if hp <= 0 {
			m.rewardGuildRaid(ctx, a.guild, r)
			m.gmu.Lock()
			a.guild.Raid = nil
			m.gmu.Unlock()
		}
	}
	if changed {
		m.saveGuilds(ctx)
	}
}

// rewardGuildRaid splits the spoils: everyone who struck it shares gold and
// progress, and the top contributor takes a champion's cut.
func (m *Manager) rewardGuildRaid(ctx context.Context, g *guild, r *guildRaid) {
	m.gmu.Lock()
	damage, names := maps.Clone(r.Damage), maps.Clone(r.Names)
	m.gmu.Unlock()
	topKey, topDmg := topDamager(damage)
	purse := cmp.Or(r.Purse, r.MaxHP)
	share := purse
	if len(damage) > 0 {
		share = purse / int64(len(damage))
	}
	for key := range damage {
		_, _ = m.store.HIncr(ctx, sheetKey(key), "gold", share)
		m.bumpStat("gold", share)
		reward := m.pctOfTTL(ctx, key, 12, 20)
		_, _ = m.store.HIncr(ctx, sheetKey(key), "ttl", -reward)
	}
	m.big(r.Network, r.Channel,
		"🏆 %s falls to %s! %s split %dg and a march toward glory.",
		r.Name, g.Name, count(int64(len(damage)), "guildmate", "guildmates"), share*int64(len(damage)))
	if topKey != "" {
		bonus := purse / 2
		_, _ = m.store.HIncr(ctx, sheetKey(topKey), "gold", bonus)
		m.bumpStat("gold", bonus)
		m.drama(r.Network, r.Channel,
			"⭐ %s struck hardest (%d damage) — a champion's cut of %dg.", names[topKey], topDmg, bonus)
	}
	// The guild keeps a share of the hoard in its vault.
	m.gmu.Lock()
	g.Vault += purse / 4
	m.gmu.Unlock()
}

// raidStatus describes a guild's active raid for !rpg guild.
func raidStatus(g *guild, now int64) string {
	if g.Raid == nil {
		return ""
	}
	pct := int64(0)
	if g.Raid.MaxHP > 0 && g.Raid.HP > 0 {
		pct = g.Raid.HP * 100 / g.Raid.MaxHP
	}
	return fmt.Sprintf(" · ⚔️ raiding %s (%d%%, %s left)", g.Raid.Name, pct, dur(g.Raid.Deadline-now))
}
