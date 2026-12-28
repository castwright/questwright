package game

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/castwright/questwright/store"
)

// A world boss is a realm-wide raid event: rarely a colossus appears with a huge
// shared HP pool and a time limit, and every online idler automatically chips
// damage at it each tick. Slay it before the deadline and all participants share
// the spoils; let it run out and it departs. State is persisted (like a quest) so
// it survives a restart, and the play page shows a live HP bar. The single
// IdleRPG game bot drives it — damage is applied once per tick from its roster.

const (
	worldBossOdds     = 250 // ~1-in-N chance per tick a world boss appears (when none is active)
	worldBossDuration = 600 // seconds a world boss lingers before departing
	worldBossFight    = 240 // seconds the heroes online should take to beat one, on stream
	worldBossLongest  = 480 // and the most a stream raid can stretch that to
)

// worldBosses are the colossi a raid draws from.
var worldBosses = []string{
	"Aurendrax the World-Wyrm",
	"the Kraken Sovereign",
	"Ossivar the Hollow",
	"the Mountain That Woke",
	"Ithrissa, the Spinner Below",
	"the Unlit Archivist",
	"the Worldsmÿður, Devourer of Stars",
	"Gorvulk, Drummer of the Dead",
	"the Mind Beneath the Marsh",
}

// WorldBosses lists every colossus there is, the midwinter one last.
func WorldBosses() []string { return append(slices.Clone(worldBosses), midwinterBoss) }

// RaidEnd is how a world boss's visit ended.
type RaidEnd struct {
	Name    string `json:"name"`
	Won     bool   `json:"won"`                // slain, or it ran out the clock
	Players int    `json:"players"`            // how many heroes struck it
	TopName string `json:"top_name,omitempty"` // who hit hardest
}

func (m *Manager) raidOver(b *worldBoss, won bool) {
	topKey, _ := topDamager(b.Damage)
	m.publish(Event{Kind: EventRaid, Raid: &RaidEnd{Name: b.Name, Won: won, Players: len(b.Players), TopName: b.Players[topKey]}})
}

func bossKey() string { return "rpg:wboss" }

// WorldBossView is a read-only view of an active raid.
type WorldBossView struct {
	Name    string `json:"name"`
	HP      int64  `json:"hp"`
	MaxHP   int64  `json:"max_hp"`
	Pct     int64  `json:"pct"`      // remaining HP as a percentage, for the bar
	Players int    `json:"players"`  // how many heroes have struck it
	TopName string `json:"top_name"` // the current biggest contributor
	TopDmg  int64  `json:"top_dmg"`  // their damage so far
}

// ReadWorldBoss returns the active raid, or nil if none.
func ReadWorldBoss(ctx context.Context, store store.Store) (*WorldBossView, error) {
	blob, err := store.GetStr(ctx, bossKey())
	if err != nil || blob == "" {
		return nil, err
	}
	var b worldBoss
	if json.Unmarshal([]byte(blob), &b) != nil {
		return nil, nil
	}
	pct := int64(0)
	if b.MaxHP > 0 && b.HP > 0 {
		pct = b.HP * 100 / b.MaxHP
	}
	topKey, topDmg := topDamager(b.Damage)
	return &WorldBossView{
		Name: b.Name, HP: b.HP, MaxHP: b.MaxHP, Pct: pct, Players: len(b.Players),
		TopName: b.Players[topKey], TopDmg: topDmg,
	}, nil
}

// worldBoss is the active raid. Exported fields round-trip through JSON.
type worldBoss struct {
	Name     string            `json:"name"`
	HP       int64             `json:"hp"`
	MaxHP    int64             `json:"maxhp"`
	Deadline int64             `json:"deadline"` // unix seconds
	Network  string            `json:"net"`      // where it was raised / is announced
	Channel  string            `json:"chan"`
	Players  map[string]string `json:"players"` // participant key -> display nick
	Damage   map[string]int64  `json:"dmg"`     // participant key -> total damage dealt
	LastPct  int64             `json:"lastpct"` // last announced HP percentage milestone
	Purse    int64             `json:"purse"`   // what the spoils are worked out from; 0 in one saved before it had its own
}

// loadBoss rehydrates an in-flight raid from the store at startup.
func (m *Manager) loadBoss(ctx context.Context) error {
	blob, err := m.store.GetStr(ctx, bossKey())
	if err != nil || blob == "" {
		return err
	}
	var b worldBoss
	if json.Unmarshal([]byte(blob), &b) != nil {
		return nil
	}
	if b.Damage == nil { // tolerate pre-damage-tracking blobs
		b.Damage = map[string]int64{}
	}
	m.bmu.Lock()
	m.boss = &b
	m.bmu.Unlock()
	return nil
}

// saveBoss makes the store match the raid in memory, as saveQuest does for the
// quest. Change m.boss first, then call this without bmu: a late save can't bring
// back a boss that's gone.
func (m *Manager) saveBoss(ctx context.Context) {
	m.bossSave.Lock()
	defer m.bossSave.Unlock()
	m.bmu.Lock()
	b := m.boss
	blob, err := json.Marshal(b)
	m.bmu.Unlock()
	switch {
	case b == nil:
		_ = m.store.Del(ctx, bossKey())
	case err == nil:
		_ = m.store.SetStr(ctx, bossKey(), string(blob))
	}
	m.publish(Event{Kind: EventBoss})
}

func (m *Manager) clearBoss(ctx context.Context) {
	m.bmu.Lock()
	m.boss = nil
	m.bmu.Unlock()
	m.saveBoss(ctx)
}

// maybeWorldBoss rarely raises a world boss when none is active and idlers are
// present. The announcement lands in a present player's channel.
func (m *Manager) maybeWorldBoss(ctx context.Context) {
	m.bmu.Lock()
	active := m.boss != nil
	m.bmu.Unlock()
	if active || m.roll(worldBossOdds) != 0 {
		return
	}
	if p, ok := m.randomOnline(); ok {
		m.spawnWorldBoss(ctx, p.network, p.channel)
	}
}

// spawnWorldBoss raises a colossus scaled to the online crowd.
func (m *Manager) spawnWorldBoss(ctx context.Context, network, channel string) {
	m.spawnRaidBoss(ctx, network, channel, 0, m.big)
}

// spawnRaidBoss is spawnWorldBoss with raiders extra level-0 heroes, for a stream
// raid. It says whether one rose: not if nobody's online, or there's one already.
func (m *Manager) spawnRaidBoss(ctx context.Context, network, channel string, raiders int64, say voice) bool {
	online := m.snapshot()
	if len(online) == 0 {
		return false
	}
	var lvlSum, blow int64
	for _, p := range online {
		s, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		lvlSum += s["level"] + 1
		blow += worldBossDamage(s)
	}
	stream := m.rules.Name() == "stream"
	if stream {
		// Raiders count as new heroes, who deal 1 each. They may not all play, so they
		// can't make it more than the heroes already here can beat in time, or worth more.
		raiders = min(raiders, blow*(worldBossLongest-worldBossFight)/worldBossFight)
	}
	purse := 200 + (lvlSum+raiders)*40
	hp := purse
	if stream {
		// As long a fight for one hero as for thirty, whatever they carry.
		hp = (blow + raiders) * m.ticksIn(worldBossFight)
	}
	b := &worldBoss{
		Name:     m.pickWorldBoss(),
		HP:       hp,
		MaxHP:    hp,
		Deadline: m.now().Unix() + worldBossDuration,
		Network:  network,
		Channel:  channel,
		Players:  map[string]string{},
		Damage:   map[string]int64{},
		LastPct:  100,
		Purse:    purse,
	}
	m.bmu.Lock()
	if m.boss != nil { // another rose while we sized this one
		m.bmu.Unlock()
		return false
	}
	m.boss = b
	m.bmu.Unlock()
	m.saveBoss(ctx)
	say(network, channel,
		"🐲 a WORLD BOSS rises — %s, %d HP! every idler strikes it each tick — bring it down before it departs!", b.Name, hp)
	return true
}

// ticksIn is how many ticks fit in secs, at least one.
func (m *Manager) ticksIn(secs int64) int64 {
	return max(int64(time.Duration(secs)*time.Second/m.interval), 1)
}

// worldBossDamage is one idler's per-tick contribution to a raid.
func worldBossDamage(sheet map[string]int64) int64 {
	return 1 + sheet["level"]/2 + itemSum(sheet)/3
}

// worldBossTick advances an active raid: applies the roster's damage, announces
// milestones, and resolves victory or the deadline. Called every Tick.
func (m *Manager) worldBossTick(ctx context.Context) {
	m.bmu.Lock()
	b := m.boss
	late := b != nil && m.now().Unix() >= b.Deadline
	if late {
		m.boss = nil
	}
	m.bmu.Unlock()
	if b == nil {
		return
	}
	if late {
		m.big(b.Network, b.Channel, "🌑 %s departs unbroken — the realm exhales, and lives to fight another day.", b.Name)
		m.saveBoss(ctx)
		m.raidOver(b, false)
		return
	}
	// Work the blows out first: bmu isn't held while reading the store.
	type blow struct {
		key, name string
		dmg       int64
	}
	var blows []blow
	var total int64
	for _, p := range m.snapshot() {
		s, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		dmg := worldBossDamage(s)
		total += dmg
		blows = append(blows, blow{p.key, m.publicName(p), dmg})
	}
	if total == 0 {
		return // nobody around to fight this tick
	}
	m.bmu.Lock()
	if m.boss != b { // the realm was wiped meanwhile
		m.bmu.Unlock()
		return
	}
	if b.Damage == nil {
		b.Damage = map[string]int64{}
	}
	for _, w := range blows {
		b.Players[w.key] = w.name
		b.Damage[w.key] += w.dmg
	}
	b.HP -= total
	pct := int64(0)
	if b.HP > 0 {
		pct = b.HP * 100 / b.MaxHP
	}
	was, won := b.LastPct, b.HP <= 0
	b.LastPct = pct
	if won {
		m.boss = nil // it's ours alone from here
	}
	m.bmu.Unlock()
	for _, milestone := range []int64{75, 50, 25} {
		if was > milestone && pct <= milestone {
			m.drama(b.Network, b.Channel, "⚔️ %s is at %d%% HP — press the attack!", b.Name, milestone)
		}
	}
	if won {
		m.rewardWorldBoss(ctx, b)
	}
	m.saveBoss(ctx)
	if won {
		m.raidOver(b, true)
	}
}

// rewardWorldBoss pays every participant when a raid is won.
func (m *Manager) rewardWorldBoss(ctx context.Context, b *worldBoss) {
	n := int64(len(b.Players))
	if n < 1 {
		n = 1
	}
	purse := b.Purse
	if purse == 0 {
		purse = b.MaxHP
	}
	share := purse/(n*2) + 100
	m.big(b.Network, b.Channel,
		"🏆 %s is SLAIN by %s! the spoils are shared — +%dg and a great leap forward to each.", b.Name, slayers(b), share)
	if b.Name == midwinterBoss {
		m.big(b.Network, b.Channel, "🎁 the snow settles, and there's a present for everyone who fought!")
	}
	topKey, topDmg := topDamager(b.Damage)
	for key, nick := range b.Players {
		_, _ = m.store.HIncr(ctx, sheetKey(key), "gold", share)
		_, _ = m.store.HIncr(ctx, sheetKey(key), "kills", 1)
		reward := m.pctOfTTL(ctx, key, 18, 28)
		_, _ = m.store.HIncr(ctx, sheetKey(key), "ttl", -reward)
		p := player{network: b.Network, nick: nick, channel: b.Channel, key: key}
		m.checkCombatFeats(ctx, p, true) // a world boss counts toward Giant-Slayer
		if b.Name == midwinterBoss {
			m.giveGift(ctx, p)
		}
	}
	m.bumpStat("bosses", 1)
	m.bumpStat("gold", share*n)
	// crown the top contributor with a bonus purse for landing the most damage.
	if topKey != "" && topDmg > 0 {
		bonus := share
		_, _ = m.store.HIncr(ctx, sheetKey(topKey), "gold", bonus)
		m.bumpStat("gold", bonus)
		m.drama(b.Network, b.Channel,
			"⭐ %s struck the hardest (%d damage) and claims the champion's purse — +%dg extra!", b.Players[topKey], topDmg, bonus)
	}
}

// slayers names the heroes who brought a boss down, hardest hitter first, or
// counts them when there are too many to name.
func slayers(b *worldBoss) string {
	if len(b.Players) > 3 {
		return count(int64(len(b.Players)), "hero", "heroes")
	}
	keys := slices.SortedFunc(maps.Keys(b.Players), func(x, y string) int {
		return cmp.Or(cmp.Compare(b.Damage[y], b.Damage[x]), cmp.Compare(x, y))
	})
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = b.Players[k]
	}
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// topDamager returns the key and damage of the biggest contributor to a raid.
func topDamager(dmg map[string]int64) (string, int64) {
	var bestKey string
	var best int64
	for k, v := range dmg {
		if v > best || (v == best && k < bestKey) {
			bestKey, best = k, v
		}
	}
	return bestKey, best
}
