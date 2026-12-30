package game

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/castwright/questwright/chat"
)

// Duels are friendly spars between two present players: a best-of-three contest
// of effective power (gear + alignment + class) plus luck. They're bragging
// rights only — no clock changes, no HP, no rewards — so they can't be farmed,
// just enjoyed. A vanity win counter keeps score.

// Duel is how a spar went, for a client to act out.
type Duel struct {
	Rival      string `json:"-"` // the other hero's character key
	Power      int64  `json:"power"`
	RivalPower int64  `json:"-"`
	Rounds     []bool `json:"rounds"` // whether the challenger took each one
	Won        bool   `json:"won"`    // the challenger did
}

func duelWinsField() string { return "duelw" }

// duelPower is a character's standing combat strength for a spar: item power,
// blessed by a good alignment, sharpened or dulled by class.
func (m *Manager) duelPower(ctx context.Context, key string) int64 {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	pow := itemSum(sheet)
	if sheet["align"] == 1 { // good is blessed in combat
		pow = pow * 111 / 100
	}
	class, _ := m.store.GetStr(ctx, classKey(key))
	pow += classAttackMod(sheet, class)
	if pow < 0 {
		pow = 0
	}
	return pow
}

// opponents finds who on network name could mean, by nick or the start
// of a hero ID, leaving out the challenger.
func (m *Manager) opponents(network, name, challenger string) []player {
	byID, _ := heroesByID(context.Background(), m.store, name)
	m.mu.Lock()
	defer m.mu.Unlock()
	found := map[string]player{} // by key: chatting with the tab open is two entries
	for _, p := range m.online {
		if p.network == network && p.key != challenger && (slices.Contains(byID, p.key) || foldNick(p.nick) == foldNick(name)) {
			found[p.key] = p
		}
	}
	out := make([]player, 0, len(found))
	for _, key := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[key])
	}
	return out
}

// duel resolves !rpg duel <name> — a friendly best-of-three spar with a present
// opponent. Bragging rights only.
func (m *Manager) duel(msg chat.Message, fields []string) {
	if len(fields) < 3 {
		m.out.Say(msg.Network, msg.Channel, "usage: !rpg duel <name>")
		return
	}
	ctx := context.Background()
	chKey := m.resolve(msg.Network, msg.Account, msg.Nick)
	if s, _ := m.store.HGetAll(ctx, sheetKey(chKey)); len(s) == 0 {
		m.out.Say(msg.Network, msg.Channel, "you're not playing yet — !rpg to enlist.")
		return
	}
	target := fields[2]
	opps := m.opponents(msg.Network, target, chKey)
	switch {
	case len(opps) == 0 && strings.EqualFold(target, msg.Nick):
		m.out.Say(msg.Network, msg.Channel, msg.Nick+" shadowboxes for a while. it's a draw.")
		return
	case len(opps) == 0:
		m.out.Say(msg.Network, msg.Channel, target+" isn't around to spar.")
		return
	case len(opps) > 1:
		keys := make([]string, len(opps))
		for i, p := range opps {
			keys[i] = p.key
		}
		m.sayWhich(msg, target, keys)
		return
	}
	ch := player{network: msg.Network, nick: msg.Nick, channel: msg.Channel, key: chKey}
	m.answer(msg.Network, msg.Channel, sparLine, m.spar(ctx, ch, opps[0])...)
}

const sparLine = "⚔️ %s [%d] and %s [%d] spar — %s takes it %d–%d! (friendly; %s's %s career win.)"

// spar settles a duel, and returns what goes in sparLine.
func (m *Manager) spar(ctx context.Context, ch, opp player) []any {
	chPow, oppPow := m.duelPower(ctx, ch.key), m.duelPower(ctx, opp.key)
	chWins, oppWins := 0, 0
	rounds := make([]bool, 3)
	for r := range rounds {
		rounds[r] = m.roll(int(chPow)+1) >= m.roll(int(oppPow)+1)
		if rounds[r] {
			chWins++
		} else {
			oppWins++
		}
	}
	winner, ws, ls := ch, chWins, oppWins
	if oppWins > chWins {
		winner, ws, ls = opp, oppWins, chWins
	}
	wins, _ := m.store.HIncr(ctx, sheetKey(winner.key), duelWinsField(), 1)
	m.publish(Event{Kind: EventDuel, Hero: ch.key, Duel: &Duel{Rival: opp.key, Power: chPow, RivalPower: oppPow, Rounds: rounds, Won: chWins > oppWins}})
	return []any{ch, chPow, opp, oppPow, winner, ws, ls, winner, ordinal(wins)}
}

// sparRest is how long a hero takes to get their breath back after a duel from the
// page. In chat, everybody sees who's making a nuisance of themselves.
const sparRest = 30 * time.Second

// sparQuietly is a duel from the page with the hero whose ID that is, on whatever
// network they're here through. It makes the feed, and chat isn't told.
func (m *Manager) sparQuietly(p player, id string) string {
	ctx := context.Background()
	if _, ok := m.HeroLevel(p.key); !ok {
		return "you're not playing yet — !rpg to enlist."
	}
	key, _ := HeroByID(ctx, m.store, id)
	if key == p.key {
		return p.nick + " shadowboxes for a while. it's a draw."
	}
	var opp player
	m.mu.Lock()
	for _, on := range m.online {
		if key != "" && on.key == key {
			opp = on
		}
	}
	now := m.now()
	wait := sparRest - now.Sub(m.sparred[p.key])
	if opp.key != "" && wait <= 0 {
		maps.DeleteFunc(m.sparred, func(_ string, at time.Time) bool { return now.Sub(at) >= sparRest })
		if m.sparred == nil {
			m.sparred = map[string]time.Time{}
		}
		m.sparred[p.key] = now
	}
	m.mu.Unlock()
	switch {
	case opp.key == "":
		return "they aren't around to spar."
	case wait > 0:
		return p.nick + " is still catching their breath. try again in " + dur(int64((wait+time.Second-1)/time.Second)) + "."
	}
	opp.nick = m.publicName(opp) // not whichever of their accounts is here
	args := m.spar(ctx, p, opp)
	m.recordPublic(sparLine, args...)
	return fmt.Sprintf(sparLine, args...)
}

// ordinal renders 1→"1st", 2→"2nd", 3→"3rd", 11→"11th", 21→"21st", …
func ordinal(n int64) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s", n, suffix)
}
