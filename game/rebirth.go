package game

import (
	"context"
	"fmt"

	"github.com/castwright/questwright/chat"
)

// Rebirth is the prestige / new-game-plus layer. At rebirthLevel you may be
// reborn: your level (and leaderboard rank) reset to 0, but you keep your gold,
// gear, kills, feats, and titles — and gain a permanent leveling-speed bonus plus
// prestige stars by your name. It rewards the dedicated with a faster re-climb.

const rebirthLevel = 50 // minimum level required to be reborn

// rebSpeed is the leveling-time multiplier (percent) for a rebirth count: each
// rebirth shaves 5% off the time to level, floored at 50% (10 rebirths).
func rebSpeed(reb int64) int64 {
	s := 100 - reb*5
	if s < 50 {
		s = 50
	}
	return s
}

// ttlForReb is ttlFor scaled by a player's rebirth speed bonus.
func (m *Manager) ttlForReb(level, reb int64) int64 {
	t := m.ttlFor(level) * rebSpeed(reb) / 100
	if t < 1 {
		t = 1
	}
	return t
}

// stars renders a rebirth count as prestige stars (e.g. "★3 "), or "" for none.
func stars(reb int64) string {
	if reb <= 0 {
		return ""
	}
	return fmt.Sprintf("★%d ", reb)
}

const rebornLine = "🌟 %s is REBORN — prestige ★%d! their level falls to 0, but they keep their gold, gear, and glory, and now grind %d%% faster forever. a legend begins anew."

// rebirth handles !rpg rebirth — the prestige reset, available at high level.
func (m *Manager) rebirth(msg chat.Message) {
	p := m.asker(msg)
	reb, refusal := m.reborn(context.Background(), p.nick, p.key)
	if refusal != "" {
		m.out.Say(msg.Network, msg.Channel, refusal)
		return
	}
	m.answer(p.network, p.channel, rebornLine, p, reb, 100-rebSpeed(reb))
}

// rebirthQuietly is rebirth from the page: it makes the feed, and chat isn't told.
func (m *Manager) rebirthQuietly(p player) string {
	reb, refusal := m.reborn(context.Background(), p.nick, p.key)
	if refusal != "" {
		return refusal
	}
	m.recordPublic(rebornLine, p, reb, 100-rebSpeed(reb))
	return fmt.Sprintf(rebornLine, p, reb, 100-rebSpeed(reb))
}

// reborn starts a hero over, and returns how many times they have. If they can't,
// refusal says why.
func (m *Manager) reborn(ctx context.Context, nick, key string) (reb int64, refusal string) {
	m.smu.Lock()
	defer m.smu.Unlock()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	if len(sheet) == 0 {
		return 0, "you're not playing. !rpg to start the grind."
	}
	if sheet["level"] < rebirthLevel {
		return 0, fmt.Sprintf("%s must reach level %d to be reborn — you're only level %d.", nick, rebirthLevel, sheet["level"])
	}
	reb = sheet["reb"] + 1
	c := m.change()
	c.add(ctx, key, "reb", 1)
	c.set(ctx, key, "ttl", m.ttlForReb(0, reb), sheet["ttl"])
	c.set(ctx, key, "level", 0, sheet["level"])
	if m.undone(ctx, c) {
		return 0, notSaved
	}
	_, _ = m.store.ZIncr(ctx, boardKey(), key, -sheet["level"]) // rank falls back to 0
	m.freshen(ctx, key)
	return reb, ""
}
