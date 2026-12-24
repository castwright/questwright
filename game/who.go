package game

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/castwright/questwright/chat"
)

// who lists the idlers currently online on the sender's network, highest level
// first — handy for finding someone to duel, trade with, or party for a quest.
func (m *Manager) who(msg chat.Message) string {
	m.mu.Lock()
	var keys, nicks []string
	listed := map[string]bool{}
	for _, p := range m.online {
		if p.network == msg.Network && !listed[p.key] {
			listed[p.key] = true
			keys = append(keys, p.key)
			nicks = append(nicks, p.nick)
		}
	}
	world := len(m.rosterLocked())
	m.mu.Unlock()
	if len(nicks) == 0 {
		return "no one is idling right now. (are they present and enrolled?)"
	}
	ctx := context.Background()
	type row struct {
		nick  string
		level int64
	}
	rows := make([]row, len(nicks))
	for i := range nicks {
		s, _ := m.store.HGetAll(ctx, sheetKey(keys[i]))
		rows[i] = row{nicks[i], s["level"]}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].level != rows[j].level {
			return rows[i].level > rows[j].level
		}
		return rows[i].nick < rows[j].nick
	})
	parts := make([]string, len(rows))
	for i, r := range rows {
		parts[i] = fmt.Sprintf("%s (lvl %d)", r.nick, r.level)
	}
	fellow := ""
	if b := fellowshipPct(m.rules.Fellows(len(rows), world)) - 100; b > 0 {
		fellow = fmt.Sprintf(" — 🤝 fellowship: +%d%% leveling for all", b)
	}
	return fmt.Sprintf("🧍 idling now (%d): %s%s", len(rows), strings.Join(parts, ", "), fellow)
}
