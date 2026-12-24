package game

import (
	"context"
	"time"
)

// Midwinter is a holiday season that comes round by the calendar: 18 December to
// 5 January, UTC, on the stream ruleset. Snow falls nearly everywhere, and about
// half the world bosses are a snowman who brings presents. Nothing about it is
// saved, so it starts and stops by itself, and a restart can't lose it.

const (
	midwinterBoss = "Old Frostbite, the Snowman Who Stayed"
	midwinterFeat = 1 << 11
	giftLevels    = 12 // a gift rolls as if you were this much higher, like a dungeon's hoard
)

// SeasonView is the season a world is in.
type SeasonView struct {
	Kind string `json:"kind"` // "midwinter"
	Name string `json:"name"`
	Desc string `json:"desc"`
	Left int64  `json:"left"` // seconds remaining
}

// midwinterEnds returns when the midwinter that t falls in is over. It's false
// the rest of the year.
func midwinterEnds(t time.Time) (time.Time, bool) {
	t = t.UTC()
	switch y, mon, d := t.Date(); {
	case mon == time.December && d >= 18:
		return time.Date(y+1, time.January, 6, 0, 0, 0, 0, time.UTC), true
	case mon == time.January && d <= 5:
		return time.Date(y, time.January, 6, 0, 0, 0, 0, time.UTC), true
	}
	return time.Time{}, false
}

// Season is what season it is in this world, or nil. Classic has none.
func (m *Manager) Season() *SeasonView {
	now := m.now()
	ends, on := midwinterEnds(now)
	if !on || m.rules.Name() != "stream" {
		return nil
	}
	return &SeasonView{
		Kind: "midwinter", Name: "Midwinter",
		Desc: "snow over the realm, and a snowman with presents to win",
		Left: ends.Unix() - now.Unix(),
	}
}

func (m *Manager) midwinter() bool { return m.Season() != nil }

// pickWorldBoss names the colossus that rises.
func (m *Manager) pickWorldBoss() string {
	if m.midwinter() && m.roll(2) == 0 {
		return midwinterBoss
	}
	return worldBosses[m.roll(len(worldBosses))]
}

// giveGift is what each hero who struck the midwinter boss gets when it falls:
// something to wear, or gold when what they have is better.
func (m *Manager) giveGift(ctx context.Context, p player) {
	m.awardFeat(ctx, p, midwinterFeat)
	s, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	if m.findItem(ctx, p, s["level"]+giftLevels) {
		return
	}
	gold := 50 + s["level"]*10
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", gold)
	m.bumpStat("gold", gold)
	m.drama(p.network, p.channel, "🎁 %s unwraps a present — %dg!", p, gold)
}
