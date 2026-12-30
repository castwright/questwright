package game

import (
	"context"
	"time"
)

// In a world several streamers share, one hero goes along to every stream. Playing in
// one that's new to them gets a welcome, once each, so there's a reason to wander.

// wanderStay is how long they have to be there. Looking in doesn't count.
const wanderStay = 10 * time.Minute

const (
	wandererFeat  = 1 << 12
	wanderstar    = 1 << 13
	wandererNeeds = 3 // streams
	starNeeds     = 10
)

// beenKey counts a hero's stays, by stream. It's private: the sheet only says how many
// streams there were.
func beenKey(hero string) string { return "rpg:been:" + hero }

// stay is a hero in one stream's chat.
type stay struct{ hero, stream string }

func welcomeGold(level int64) int64 { return 25 + level*10 }

// wanderTick welcomes whoever has been somewhere new for long enough. Only Tick calls
// it, and stays is only its own. A restart starts the 10 minutes again.
func (m *Manager) wanderTick(ctx context.Context) {
	if m.streams == nil || m.rules.Name() != "stream" {
		return
	}
	now, still := m.now(), map[stay]time.Time{}
	for _, p := range m.entries() {
		if p.web { // which stream an open tab goes with is only a guess
			continue
		}
		at := stay{p.key, m.streams(p.network, p.channel)}
		if _, twice := still[at]; twice || at.stream == "" {
			continue
		}
		since, ok := m.stays[at]
		if !ok {
			since = now
		}
		if !since.IsZero() && now.Sub(since) >= wanderStay {
			since = time.Time{} // counted, for as long as they stay
			m.beenTo(ctx, p, at.stream)
		}
		still[at] = since
	}
	m.stays = still
}

func (m *Manager) beenTo(ctx context.Context, p player, stream string) {
	if times, err := m.store.HIncr(ctx, beenKey(p.key), stream, 1); err != nil || times != 1 {
		return
	}
	n, err := m.store.HIncr(ctx, sheetKey(p.key), "streams", 1)
	if err != nil || n < 2 { // the first is where they started
		return
	}
	level, _ := m.HeroLevel(p.key)
	gold := welcomeGold(level)
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", gold)
	m.bumpStat("gold", gold)
	m.aside(p.network, p.channel, "🧭 %s is new to this stream, and gets a welcome: %dg. that's %d streams they've played in.", p, gold, n)
	if n >= wandererNeeds {
		m.awardFeat(ctx, p, wandererFeat)
	}
	if n >= starNeeds {
		m.awardFeat(ctx, p, wanderstar)
	}
}
