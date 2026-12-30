package game

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Hunting parties are quests players make themselves: two to four heroes who find each
// other, then have half an hour to fell so many monsters between them. Every kill by any
// of them counts. The gods' quests (quest.go) go on as they always have, and a hero can
// be on both. Only stream worlds have parties: in classic, a word from one of them would
// ruin it for the rest.

const (
	partyMax  = questPartyMax
	partyMin  = questPartyMin
	huntSecs  = 30 * 60          // how long a hunt has
	huntRest  = 2 * 60 * 60      // between one hero's hunts, from start to start
	partyIdle = 10 * 60          // offline this long while a party's still gathering, and they're out of it
	askAgain  = 10 * time.Minute // before the same hero can ask the same one along again
	askMost   = 6                // heroes one can ask in that time
)

func partiesKey() string { return "rpg:parties" }

// partyMember is a hero in a party. Key is private; ID and Nick are what others see.
type partyMember struct {
	Key  string `json:"key"`
	ID   string `json:"id"`
	Nick string `json:"nick"`
	Rest int64  `json:"rest"` // unix, when they can hunt again
	Here int64  `json:"here"` // ticks of this hunt they've been online for
	seen int64  // unix, when they were last online
}

// party is a few heroes together. The first one leads.
type party struct {
	Members []partyMember `json:"members"`
	Asked   []string      `json:"asked,omitempty"` // the keys of heroes asked along

	// Once they've set off:
	Target   int64 `json:"target,omitempty"`
	Progress int64 `json:"progress,omitempty"`
	Deadline int64 `json:"deadline,omitempty"`
	Ticks    int64 `json:"ticks,omitempty"`
}

func (y *party) hunting() bool { return y.Target > 0 }

func (y *party) member(key string) int {
	return slices.IndexFunc(y.Members, func(o partyMember) bool { return o.Key == key })
}

func (y *party) nicks() string {
	out := make([]string, len(y.Members))
	for i, o := range y.Members {
		out[i] = o.Nick
	}
	return strings.Join(out, ", ")
}

// players is the party for the feed, which files news under the heroes in it.
func (y *party) players() []player {
	out := make([]player, len(y.Members))
	for i, o := range y.Members {
		out[i] = player{key: o.Key, nick: o.Nick}
	}
	return out
}

// huntShare is how many monsters one hero adds to a hunt's target. It's about two
// thirds of what one of that level fells in half an hour: they fight less as they climb,
// because they take longer to mend.
func huntShare(level int64) int64 { return max(24-level*3/10, 3) }

func huntGold(level int64) int64 { return 20 + level*5 }

func (m *Manager) loadParties(ctx context.Context) error {
	blob, err := m.store.GetStr(ctx, partiesKey())
	if err != nil || blob == "" {
		return err
	}
	var ps []*party
	if json.Unmarshal([]byte(blob), &ps) != nil {
		return nil
	}
	for _, y := range ps {
		for i := range y.Members {
			y.Members[i].seen = m.now().Unix() // they get their ten minutes to come back
		}
	}
	m.pmu.Lock()
	m.parties = ps
	m.pmu.Unlock()
	return nil
}

// saveParties makes the store match the parties in memory. Change them first, then call
// this without pmu. Saves take turns, like saveQuest's.
func (m *Manager) saveParties(ctx context.Context) {
	m.partySave.Lock()
	defer m.partySave.Unlock()
	m.pmu.Lock()
	n := len(m.parties)
	blob, err := json.Marshal(m.parties)
	m.pmu.Unlock()
	switch {
	case n == 0:
		_ = m.store.Del(ctx, partiesKey())
	case err == nil:
		_ = m.store.SetStr(ctx, partiesKey(), string(blob))
	}
}

// partyOf is the party the hero under key is in, or nil. Hold pmu.
func (m *Manager) partyOf(key string) *party {
	for _, y := range m.parties {
		if y.member(key) >= 0 {
			return y
		}
	}
	return nil
}

// dropMember takes a hero out of whatever party they're in. The next one leads if they
// did, and an empty party is gone. Hold pmu.
func (m *Manager) dropMember(key string) (was *party) {
	y := m.partyOf(key)
	if y == nil {
		return nil
	}
	y.Members = slices.Delete(y.Members, y.member(key), y.member(key)+1)
	if len(y.Members) == 0 {
		m.parties = slices.DeleteFunc(m.parties, func(o *party) bool { return o == y })
	}
	return y
}

// forgetParty is for a hero who's going away: out of their party, and off every list of
// who's been asked.
func (m *Manager) forgetParty(ctx context.Context, key string) {
	m.pmu.Lock()
	was := m.dropMember(key) != nil
	for _, y := range m.parties {
		n := len(y.Asked)
		y.Asked = slices.DeleteFunc(y.Asked, func(k string) bool { return k == key })
		was = was || len(y.Asked) != n
	}
	m.pmu.Unlock()
	if was {
		m.saveParties(ctx)
	}
}

const (
	partyUsage  = "usage: !rpg party open, join <name>, ask <name>, go or leave"
	alreadyIn   = "you're in a party already. leave it first."
	alreadyGone = "they've set off already. catch them after the hunt."
)

// partyDo is everything a hero can do about parties. find turns what they called
// somebody into that hero's key, or says why it can't.
func (m *Manager) partyDo(p player, words []string, find func(string) (key, no string)) string {
	ctx := context.Background()
	if m.rules.Name() != "stream" {
		return "there are no hunting parties in this world."
	}
	if _, ok := m.HeroLevel(p.key); !ok {
		return "you're not playing. !rpg to start the grind."
	}
	do, who := "", ""
	if len(words) > 0 {
		do, who = strings.ToLower(words[0]), strings.Join(words[1:], " ")
	}
	other := ""
	if do == "join" || do == "ask" {
		if who == "" {
			return partyUsage
		}
		var no string
		if other, no = find(who); no != "" {
			return no
		}
		if other == p.key {
			return "that's you."
		}
	}
	if do != "" && do != "leave" && do != "decline" && do != "no" && !m.IsOnline(p.key) {
		return p.nick + " has to be online for that."
	}
	defer m.saveParties(ctx)
	switch do {
	case "":
		return m.partyStatus(p)
	case "open", "new", "create":
		return m.partyOpen(ctx, p)
	case "join":
		return m.partyJoin(ctx, p, other)
	case "ask", "invite":
		return m.partyAsk(ctx, p, other)
	case "go", "hunt", "start":
		return m.partyGo(ctx, p)
	case "leave":
		return m.partyLeave(p)
	case "decline", "no":
		return m.partyDecline(p)
	}
	return partyUsage
}

// asMember is a hero about to be in a party.
func (m *Manager) asMember(ctx context.Context, p player) partyMember {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	rest := int64(0)
	if at := sheet["hunted"]; at > 0 {
		rest = at + huntRest
	}
	return partyMember{Key: p.key, ID: HeroID(ctx, m.store, p.key), Nick: m.publicName(p), Rest: rest, seen: m.now().Unix()}
}

func (m *Manager) partyStatus(p player) string {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	y := m.partyOf(p.key)
	if y == nil {
		return p.nick + " isn't in a hunting party. !rpg party open to start one, or join <name>."
	}
	if y.hunting() {
		return fmt.Sprintf("🏹 %s have felled %d of %d, with %s left.", y.nicks(), y.Progress, y.Target, dur(max(y.Deadline-m.now().Unix(), 0)))
	}
	return fmt.Sprintf("🏹 in the party: %s. %s sets off with !rpg party go.", y.nicks(), y.Members[0].Nick)
}

func (m *Manager) partyOpen(ctx context.Context, p player) string {
	me := m.asMember(ctx, p)
	m.pmu.Lock()
	if m.partyOf(p.key) != nil {
		m.pmu.Unlock()
		return alreadyIn
	}
	m.parties = append(m.parties, &party{Members: []partyMember{me}})
	fresh := m.asksOf(p.key, p.key) == 0 // or opening and leaving would fill the feed
	if fresh {
		m.asks[[2]string{p.key, p.key}] = m.now()
	}
	m.pmu.Unlock()
	if fresh {
		m.recordPublic("🏹 %s is getting a hunting party together.", p)
	}
	return fmt.Sprintf("🏹 %s is getting a hunting party together. !rpg party join %s to come along.", p.nick, p.nick)
}

func (m *Manager) partyJoin(ctx context.Context, p player, other string) string {
	me := m.asMember(ctx, p)
	m.pmu.Lock()
	defer m.pmu.Unlock()
	y := m.partyOf(other)
	switch {
	case m.partyOf(p.key) != nil:
		return alreadyIn
	case y == nil:
		return "they aren't in a party."
	case y.hunting():
		return alreadyGone
	case len(y.Members) >= partyMax:
		return "that party's full."
	case me.Rest > m.now().Unix(): // the others would have to wait for them
		return fmt.Sprintf("%s has to rest another %s before the next hunt.", p.nick, dur(me.Rest-m.now().Unix()))
	}
	y.Members = append(y.Members, me)
	y.Asked = slices.DeleteFunc(y.Asked, func(k string) bool { return k == p.key })
	return fmt.Sprintf("🏹 %s joins the party: %s.", p.nick, y.nicks())
}

func (m *Manager) partyAsk(ctx context.Context, p player, other string) string {
	name := HeroName(ctx, m.store, other)
	if !m.IsOnline(other) {
		return name + " isn't around."
	}
	me := m.asMember(ctx, p)
	m.pmu.Lock()
	y := m.partyOf(p.key)
	no := ""
	switch {
	case y != nil && y.hunting():
		no = "you've set off already. ask them after the hunt."
	case y != nil && len(y.Members) >= partyMax:
		no = "your party's full."
	case m.partyOf(other) != nil:
		no = name + " is in a party already."
	case m.asksOf(p.key, other) > 0:
		no = "you've just asked " + name + ". give them a moment."
	case m.asksOf(p.key, "") >= askMost:
		no = "you've asked a lot of people. give them a moment."
	}
	if no != "" {
		m.pmu.Unlock()
		return no
	}
	if y == nil {
		y = &party{Members: []partyMember{me}}
		m.parties = append(m.parties, y)
	}
	if !slices.Contains(y.Asked, other) {
		y.Asked = append(y.Asked, other)
	}
	m.asks[[2]string{p.key, other}] = m.now()
	m.pmu.Unlock()
	m.recordPublic("🏹 %s asks %s along on a hunt.", p, player{key: other, nick: name})
	return fmt.Sprintf("🏹 %s asks %s along on a hunt. !rpg party join %s to go.", p.nick, name, p.nick)
}

// asksOf counts who the hero under key has asked along lately: other, or anyone if
// that's "". Opening a party counts as asking yourself. Hold pmu.
func (m *Manager) asksOf(key, other string) (n int) {
	if m.asks == nil {
		m.asks = map[[2]string]time.Time{}
	}
	for pair, at := range m.asks {
		if m.now().Sub(at) >= askAgain {
			delete(m.asks, pair)
		} else if pair[0] == key && (pair[1] == other || other == "" && pair[1] != key) {
			n++
		}
	}
	return n
}

// partyDecline takes the hero off the list of whoever's asked them.
func (m *Manager) partyDecline(p player) string {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	for _, y := range m.parties {
		y.Asked = slices.DeleteFunc(y.Asked, func(k string) bool { return k == p.key })
	}
	return p.nick + " stays home this time."
}

func (m *Manager) partyLeave(p player) string {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	if m.dropMember(p.key) == nil {
		return p.nick + " isn't in a hunting party."
	}
	return "🏹 " + p.nick + " leaves the hunting party."
}

// partyGo sets the party off, without anyone who's gone offline.
func (m *Manager) partyGo(ctx context.Context, p player) string {
	m.pmu.Lock()
	y := m.partyOf(p.key)
	var keys []string
	if y != nil {
		for _, o := range y.Members {
			keys = append(keys, o.Key)
		}
	}
	m.pmu.Unlock()
	level, here := map[string]int64{}, map[string]bool{}
	for _, k := range keys { // looked up without pmu: it isn't held while reading the store
		level[k], _ = m.HeroLevel(k)
		here[k] = m.IsOnline(k)
	}

	now := m.now().Unix()
	m.pmu.Lock()
	switch y = m.partyOf(p.key); {
	case y == nil:
		m.pmu.Unlock()
		return p.nick + " isn't in a hunting party. !rpg party open to start one."
	case y.hunting():
		m.pmu.Unlock()
		return "you've set off already."
	case y.Members[0].Key != p.key:
		lead := y.Members[0].Nick
		m.pmu.Unlock()
		return lead + " leads the party, so it's theirs to start."
	}
	var going []partyMember
	target := int64(0)
	for _, o := range y.Members {
		if _, known := here[o.Key]; !known {
			m.pmu.Unlock()
			return o.Nick + " has just joined. say that again to set off together."
		}
		if !here[o.Key] {
			continue
		}
		if o.Rest > now {
			m.pmu.Unlock()
			return fmt.Sprintf("%s has to rest another %s before the next hunt.", o.Nick, dur(o.Rest-now))
		}
		o.Rest, o.Here = now+huntRest, 0
		going = append(going, o)
		target += huntShare(level[o.Key])
	}
	if len(going) < partyMin {
		m.pmu.Unlock()
		return fmt.Sprintf("a hunt takes at least %d of you, online.", partyMin)
	}
	y.Members, y.Asked = slices.Clone(going), nil                     // ours to go through below
	y.Target = max(target*m.ticksIn(huntSecs)/180, int64(len(going))) // huntShare is for a tick every ten seconds
	y.Progress, y.Ticks, y.Deadline = 0, 0, now+huntSecs
	line, who := fmt.Sprintf("🏹 %s set off on a hunt: %d monsters between them, in %s.", y.nicks(), y.Target, dur(huntSecs)), y.players()
	m.pmu.Unlock()
	for _, o := range going {
		_ = m.store.HSet(ctx, sheetKey(o.Key), "hunted", now)
	}
	m.record(line, who...)
	return line
}

// partyKill counts a monster felled by the hero under key toward their party's hunt.
func (m *Manager) partyKill(ctx context.Context, key string) {
	m.pmu.Lock()
	y := m.partyOf(key)
	if y == nil || !y.hunting() {
		m.pmu.Unlock()
		return
	}
	y.Progress++ // the next tick saves it
	if y.Progress < y.Target {
		m.pmu.Unlock()
		return
	}
	target, nicks, who := y.Target, y.nicks(), y.players()
	var paid []string
	for _, o := range y.Members {
		if o.Here*2 >= y.Ticks { // there for half of it
			paid = append(paid, o.Key)
		}
	}
	y.over()
	m.pmu.Unlock()
	m.saveParties(ctx)
	for _, k := range paid {
		level, ok := m.HeroLevel(k)
		if !ok {
			continue
		}
		_, _ = m.store.HIncr(ctx, sheetKey(k), "ttl", -m.pctOfTTL(ctx, k, 20, 25))
		_, _ = m.store.HIncr(ctx, sheetKey(k), "gold", huntGold(level))
		m.bumpStat("gold", huntGold(level))
	}
	m.record(fmt.Sprintf("🏆 the hunt is done! %s felled %d monsters together, and come home richer and closer to their next level.", nicks, target), who...)
}

// putOffHunts gives every hunt secs more, after a pause.
func (m *Manager) putOffHunts(ctx context.Context, secs int64) {
	m.pmu.Lock()
	for _, y := range m.parties {
		if y.hunting() {
			y.Deadline += secs
		}
	}
	m.pmu.Unlock()
	m.saveParties(ctx)
}

// over ends a hunt. The party stays together. Hold pmu.
func (y *party) over() { y.Target, y.Progress, y.Deadline, y.Ticks = 0, 0, 0, 0 }

// partyTick notes who's there, ends the hunts that ran out of time, and lets go of
// anyone who wandered off from a party that's still gathering.
func (m *Manager) partyTick(ctx context.Context) {
	m.pmu.Lock()
	if len(m.parties) == 0 {
		m.pmu.Unlock()
		return
	}
	m.pmu.Unlock()
	here := map[string]bool{}
	for _, p := range m.snapshot() {
		here[p.key] = true
	}
	type news struct {
		text string
		who  []player
	}
	var tell []news
	now, changed := m.now().Unix(), false
	m.pmu.Lock()
	for _, y := range slices.Clone(m.parties) {
		var gone []string
		for i := range y.Members {
			o := &y.Members[i]
			if here[o.Key] {
				o.seen = now
				o.Here++
			} else if now-o.seen >= partyIdle {
				gone = append(gone, o.Key)
			}
		}
		if y.hunting() {
			y.Ticks++
			changed = true
			if now >= y.Deadline {
				tell = append(tell, news{fmt.Sprintf("🌑 the hunt is over: %s felled %d of %d before time ran out.", y.nicks(), y.Progress, y.Target), y.players()})
				y.over()
			}
			continue
		}
		for _, k := range gone {
			m.dropMember(k)
			changed = true
		}
	}
	m.pmu.Unlock()
	if changed {
		m.saveParties(ctx)
	}
	for _, n := range tell {
		m.record(n.text, n.who...)
	}
}

// PartyMemberView is a hero in a party, as anyone can see them.
type PartyMemberView struct {
	ID     string `json:"key"` // a HeroID
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Rest   int64  `json:"rest,omitempty"` // seconds until they can hunt again
}

// PartyView is a hunting party. The first member leads it.
type PartyView struct {
	Members  []PartyMemberView `json:"members"`
	Asked    bool              `json:"asked,omitempty"`  // whoever's looking has been asked along
	Target   int64             `json:"target,omitempty"` // monsters to fell, once they've set off
	Progress int64             `json:"progress,omitempty"`
	Left     int64             `json:"left,omitempty"` // seconds
}

// Parties is the party the hero under key is in, or nil, and the ones they could join.
func (m *Manager) Parties(key string) (mine *PartyView, open []PartyView) {
	open = []PartyView{}
	here := map[string]bool{}
	for _, p := range m.snapshot() {
		here[p.key] = true
	}
	now := m.now().Unix()
	m.pmu.Lock()
	defer m.pmu.Unlock()
	for _, y := range m.parties {
		v := PartyView{Asked: slices.Contains(y.Asked, key), Target: y.Target, Progress: y.Progress}
		if y.hunting() {
			v.Left = max(y.Deadline-now, 0)
		}
		for _, o := range y.Members {
			v.Members = append(v.Members, PartyMemberView{ID: o.ID, Name: o.Nick, Online: here[o.Key], Rest: max(o.Rest-now, 0)})
		}
		if y.member(key) >= 0 {
			mine = &v
		} else if !y.hunting() && len(y.Members) < partyMax {
			open = append(open, v)
		}
	}
	slices.SortStableFunc(open, func(a, b PartyView) int { // the ones that asked for you first
		switch {
		case a.Asked == b.Asked:
			return 0
		case a.Asked:
			return -1
		}
		return 1
	})
	return mine, open
}

// PartyNote is the short of it, for a hero's own sheet: it changes when Parties would
// say something new that matters to them.
type PartyNote struct {
	By       string `json:"by,omitempty"` // who's asking them along
	Members  int    `json:"members,omitempty"`
	Target   int64  `json:"target,omitempty"`
	Progress int64  `json:"progress,omitempty"`
}

// PartyNote is nil when there's nothing to say.
func (m *Manager) PartyNote(key string) *PartyNote {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	if y := m.partyOf(key); y != nil {
		return &PartyNote{Members: len(y.Members), Target: y.Target, Progress: y.Progress}
	}
	for _, y := range m.parties {
		if slices.Contains(y.Asked, key) && !y.hunting() {
			return &PartyNote{By: y.Members[0].Nick}
		}
	}
	return nil
}
