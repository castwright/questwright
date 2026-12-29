package game

import (
	"maps"
	"slices"
	"sort"
	"sync"
)

// The live API (internal/live) needs to know what just happened without
// scraping announcement text. The Manager publishes structured events to one
// in-process hook as they fire. Publishing is fire-and-forget: the hook must
// not block, and with no hook set nothing is built.

// Event kinds.
const (
	EventFeed    = "feed"    // a feed line was recorded (Text)
	EventLevel   = "level"   // a hero levelled up (Hero, Level) — the boards moved
	EventBoss    = "boss"    // the world boss changed: spawned, took damage, fell or left
	EventOnline  = "online"  // a hero came online (Hero)
	EventOffline = "offline" // a hero went offline (Hero)
	EventMoves   = "moves"   // a tick is over: anyone online may have moved
	EventHero    = "hero"    // a hero's sheet changed (Hero); private to that hero's viewer
	EventLook    = "look"    // a hero picked how they look (Hero)
	EventFight   = "fight"   // a hero fought something (Hero, Fight)
	EventDelve   = "delve"   // a hero found a dungeon or settled a room of one (Hero, Delve)
	EventRaid    = "raid"    // a world boss fell or left (Raid)
	EventTown    = "town"    // a hero got something done in a town (Hero, Visit)
	EventDuel    = "duel"    // two heroes sparred (Hero did the challenging, Duel)
)

// Event is one structured game event.
type Event struct {
	Kind  string
	Hero  string   // character key, when the event is about one hero
	Text  string   // the feed line, for EventFeed
	Who   []string // the HeroIDs it's about, for EventFeed; none if it's everyone's business
	Level int64    // the new level, for EventLevel
	Fight *Fight   // how it went, for EventFight
	Delve *Delve   // the room, for EventDelve
	Raid  *RaidEnd // how it ended, for EventRaid
	Visit *Visit   // what they did, for EventTown
	Duel  *Duel    // how it went, for EventDuel
	Ts    int64    // unix seconds
}

// pubHook guards the publish hook; it lives outside Manager so the zero value works.
type pubHook struct {
	mu sync.RWMutex
	fn func(Event)
}

// SetPublisher installs the hook every structured event goes to. fn must
// return quickly and must not call back into the Manager.
func (m *Manager) SetPublisher(fn func(Event)) {
	m.pub.mu.Lock()
	m.pub.fn = fn
	m.pub.mu.Unlock()
}

func (m *Manager) publish(e Event) {
	m.pub.mu.RLock()
	fn := m.pub.fn
	m.pub.mu.RUnlock()
	if fn == nil {
		return
	}
	e.Ts = m.now().Unix()
	fn(e)
}

// Online lists the keys of every online hero, sorted, each once (a hero can
// be online through several nicks).
func (m *Manager) Online() []string {
	m.mu.Lock()
	seen := map[string]bool{}
	for _, p := range m.online {
		seen[p.key] = true
	}
	m.mu.Unlock()
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// OnlineIn is Online for the heroes who are here through chat somewhere in picks.
// It gets a person, by presence.SharedNicks.Key, and the last channel we saw them
// in. An open game tab doesn't say whose viewer someone is: where their news goes
// is a guess. So a hero with one counts only if inChat, which gets their key, knows
// they're in one of the right chats too.
func (m *Manager) OnlineIn(in func(who, network, channel string) bool, inChat func(key string) bool) []string {
	m.mu.Lock()
	online := maps.Clone(m.online)
	m.mu.Unlock()
	var out []string
	for who, p := range online {
		if p.web && inChat(p.key) || !p.web && in(who, p.network, p.channel) {
			out = append(out, p.key)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// IsOnline reports whether the hero with key is online through any nick.
func (m *Manager) IsOnline(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onlineKeyLocked(key)
}

func (m *Manager) onlineKeyLocked(key string) bool {
	for _, p := range m.online {
		if p.key == key {
			return true
		}
	}
	return false
}
