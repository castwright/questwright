package game

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

// SetStreams splits a world between several streamers. of says whose stream a
// channel is, as any name that's the same for all of that streamer's channels.
// What happens on a stream then rewards its own viewers and is announced only
// there. The exception is a raid's world boss, which belongs to the whole world:
// everyone online fights it and shares the spoils, whoever they watch. It still
// takes one of the raided streamer's own viewers being here to raise it. Without
// SetStreams, every channel is one stream. of returns "" for a channel that's
// nobody's. Call it before the world starts.
func (m *Manager) SetStreams(of func(network, channel string) string) { m.streams = of }

// StreamEvent is the hook platform adapters call when the audience does
// something: a sub, a raid, a cheer. The world's Ruleset decides what happens;
// in classic, nothing does. It reports whether anything happened.
func (m *Manager) StreamEvent(ev StreamEvent) bool {
	return m.streamEvent(ev, m.streamTarget)
}

// StreamEventAmong is StreamEvent for a caller that knows better than the game
// whose viewers it's for: it can only reward heroes with these keys who are
// online. It's for events with no Actor.
func (m *Manager) StreamEventAmong(ev StreamEvent, keys []string) bool {
	return m.streamEvent(ev, func(context.Context, StreamEvent) (player, bool) {
		p, ok := m.pick(slices.DeleteFunc(m.snapshot(), func(p player) bool { return !slices.Contains(keys, p.key) }))
		p.network, p.channel = ev.Network, ev.Channel
		return p, ok
	})
}

func (m *Manager) streamEvent(ev StreamEvent, target func(context.Context, StreamEvent) (player, bool)) bool {
	eff := m.rules.OnStreamEvent(ev)
	ctx := context.Background()
	switch eff.Kind {
	case WorldBoss:
		return m.raidBoss(ctx, ev, eff.Scale)
	case LootDrop:
		dropped := false
		for i := int64(0); i < eff.Scale; i++ {
			if p, ok := target(ctx, ev); ok {
				m.streamLoot(ctx, p, ev)
				dropped = true
			}
		}
		return dropped
	case Godsend:
		if p, ok := target(ctx, ev); ok {
			return m.streamGodsend(ctx, p, ev, eff.Scale)
		}
	}
	return false
}

// streamTarget is the hero a stream event rewards: the actor if they're an
// enrolled hero, else a random present one. In a world several streamers share,
// the news stays where the event happened, wherever the hero is.
func (m *Manager) streamTarget(ctx context.Context, ev StreamEvent) (player, bool) {
	p, ok := m.pickStreamTarget(ctx, ev)
	if m.streams != nil {
		p.network, p.channel = ev.Network, ev.Channel
	}
	return p, ok
}

func (m *Manager) pickStreamTarget(ctx context.Context, ev StreamEvent) (player, bool) {
	if ev.Actor != "" {
		if p, ok := m.onlinePlayer(ev.Network, ev.Actor, ev.Account); ok {
			return p, true
		}
		key := m.resolve(ev.Network, ev.Account, ev.Actor)
		if sheet, _ := m.store.HGetAll(ctx, sheetKey(key)); len(sheet) > 0 {
			return player{network: ev.Network, nick: ev.Actor, channel: ev.Channel, key: key}, true
		}
	}
	if m.streams != nil {
		return m.randomViewer(m.streams(ev.Network, ev.Channel))
	}
	return m.randomOnline()
}

// randomViewer picks a random hero online in one of stream's channels.
func (m *Manager) randomViewer(stream string) (player, bool) {
	return m.pick(m.viewers(stream))
}

func (m *Manager) pick(all []player) (player, bool) {
	if len(all) == 0 {
		return player{}, false
	}
	return all[m.roll(len(all))], true
}

// viewers is every hero online in one of stream's channels, once each. A channel
// that was just unbound is nobody's stream, "", and so has none: heroes we can't
// place aren't its viewers.
func (m *Manager) viewers(stream string) []player {
	if stream == "" {
		return nil
	}
	seen := map[string]bool{}
	var all []player
	for _, p := range m.entries() {
		if !seen[p.key] && m.streams(p.network, p.channel) == stream {
			seen[p.key] = true
			all = append(all, p)
		}
	}
	return all
}

// entries is every way anyone is online, so a hero in two channels is here
// twice.
func (m *Manager) entries() []player {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := slices.Sorted(maps.Keys(m.online))
	out := make([]player, len(keys))
	for i, k := range keys {
		out[i] = m.online[k]
	}
	return out
}

// raidBoss raises a world boss sized for the present crowd plus the raiders.
// A boss already in the field keeps its fight; with nobody present, there's
// nobody to fight it. In a world several streamers share, somebody means one of
// the raided streamer's viewers, but the whole world fights.
func (m *Manager) raidBoss(ctx context.Context, ev StreamEvent, raiders int64) bool {
	m.bmu.Lock()
	active := m.boss != nil
	m.bmu.Unlock()
	here := m.snapshot()
	if m.streams != nil {
		here = m.viewers(m.streams(ev.Network, ev.Channel))
	}
	if active || len(here) == 0 {
		return false
	}
	who := ev.Actor
	if who == "" {
		who = "a raid"
	}
	m.drama(ev.Network, ev.Channel, "⚔️ %s storms in with %d raiders — and something follows them…", who, raiders)
	m.spawnRaidBoss(ctx, ev.Network, ev.Channel, raiders)
	return true
}

// streamLoot always gives something: an item if the roll is an upgrade, gold
// if it isn't.
func (m *Manager) streamLoot(ctx context.Context, p player, ev StreamEvent) {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	level := sheet["level"]
	m.out.Say(ev.Network, ev.Channel, fmt.Sprintf("🎁 a supply drop for %s!", p.nick))
	if m.findItem(ctx, p, level+1) {
		return
	}
	gold := 10 + level*5
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", gold)
	m.bumpStat("gold", gold)
	m.out.Say(ev.Network, ev.Channel, fmt.Sprintf("%s finds nothing better to wear and pockets %dg instead.", p.nick, gold))
}

// streamGodsend pulls a hero toward their next level: 3% of their remaining
// time plus 1% per dollar, capped at 30%.
func (m *Manager) streamGodsend(ctx context.Context, p player, ev StreamEvent, cents int64) bool {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	ttl := sheet["ttl"]
	if ttl <= 0 {
		return false
	}
	pct := min(3+cents/100, 30)
	amt := max(ttl*pct/100, 1)
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", -amt)
	why := "godsend!"
	if ev.Kind == Tip {
		why = "a tip reaches the gods!"
	}
	m.drama(ev.Network, ev.Channel, "🍀 %s the gods smile on %s — %ds closer to the next level.", why, p, amt)
	return true
}
