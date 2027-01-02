package game

import (
	"context"
	"slices"
	"sort"

	"github.com/castwright/questwright/chat"
)

// A hero can be online several ways at once: chatting on two linked
// platforms, or chatting with the game tab open. Each way is its own entry in
// m.online, so losing one leaves the others, and the roster counts the hero
// once.

// webEntry is the m.online key for a hero's open game tab. No chat entry can
// collide with it: network names never start with a NUL.
func webEntry(key string) string { return "\x00web|" + key }

// PresentHero marks the hero under key online through an open game tab, and
// reports whether there is such a hero. Announcements about them go to channel
// on network.
func (m *Manager) PresentHero(key, network, channel string) bool {
	if _, ok := m.HeroLevel(key); !ok {
		return false
	}
	nick := HeroName(context.Background(), m.store, key)
	m.mu.Lock()
	fresh := !m.onlineKeyLocked(key)
	m.online[webEntry(key)] = player{network: network, nick: nick, channel: channel, key: key, web: true}
	m.mu.Unlock()
	if fresh {
		m.publish(Event{Kind: EventOnline, Hero: key})
		m.arrive(key)
	}
	return true
}

// AbsentHero ends what PresentHero started. It costs nothing under any
// ruleset, and a hero still here through chat stays online.
func (m *Manager) AbsentHero(key string) {
	m.mu.Lock()
	_, was := m.online[webEntry(key)]
	delete(m.online, webEntry(key))
	gone := was && !m.onlineKeyLocked(key)
	m.mu.Unlock()
	if gone {
		m.publish(Event{Kind: EventOffline, Hero: key})
	}
}

// enroll makes a fresh level 0 hero under key.
func (m *Manager) enroll(ctx context.Context, key string) {
	_ = m.store.HSet(ctx, sheetKey(key), "level", 0)
	_ = m.store.HSet(ctx, sheetKey(key), "ttl", m.ttlFor(0))
	_, _ = m.store.ZIncr(ctx, boardKey(), key, 0)
	m.ensureAbilities(ctx, key) // roll the D&D ability scores at creation
	m.publish(Event{Kind: EventLevel, Hero: key})
}

// Enlist makes a hero for key without a word in chat, known as name on
// network, and reports whether it made one. It doesn't bring them online.
func (m *Manager) Enlist(key, network, name string) bool {
	ctx := context.Background()
	// Not knowing isn't the same as no hero: enrolling over one starts them again.
	if _, ok, err := ReadHeroLevel(ctx, m.store, key); ok || err != nil {
		return false
	}
	m.enroll(ctx, key)
	m.sawNick(network, name, key)
	_ = m.store.SetStr(ctx, shownKey(key), name)
	_ = m.store.SetStr(ctx, namedByKey(key), "web") // no chat account's, so none can change it
	return true
}

// RequireTab makes the chats fn picks stop putting heroes online:
// they need PresentHero. Chat there still enrolls, commands and earns the
// ruleset's chat bonus. Call it before the world starts. If fn's answer can
// change after that, call DropChat when it does.
func (m *Manager) RequireTab(fn func(network, channel string) bool) { m.needsTab = fn }

// DropChat takes everyone offline who's only here through a chat that
// RequireTab now picks. It costs them nothing.
func (m *Manager) DropChat() {
	if m.needsTab == nil {
		return
	}
	need := map[[2]string]bool{}
	for _, p := range m.entries() { // it may look things up, so not under m.mu
		at := [2]string{p.network, p.channel}
		if _, asked := need[at]; !asked && !p.web {
			need[at] = m.needsTab(p.network, p.channel)
		}
	}
	var gone []string
	m.mu.Lock()
	for entry, p := range m.online {
		if !p.web && need[[2]string{p.network, p.channel}] {
			delete(m.online, entry)
			gone = append(gone, p.key)
		}
	}
	gone = slices.DeleteFunc(gone, m.onlineKeyLocked)
	m.mu.Unlock()
	slices.Sort(gone)
	for _, key := range slices.Compact(gone) {
		m.publish(Event{Kind: EventOffline, Hero: key})
	}
}

// speaker is the online hero behind a chat line.
func (m *Manager) speaker(msg chat.Message) (player, bool) {
	if p, ok := m.onlinePlayer(msg.Network, msg.Nick, msg.Account); ok {
		return p, true
	}
	if m.needsTab == nil || !m.needsTab(msg.Network, msg.Channel) {
		return player{}, false
	}
	key := m.resolve(msg.Network, msg.Account, msg.Nick)
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.online[webEntry(key)]
	return p, ok
}

// rosterLocked is every online hero once, chat entries first so announcements
// land where they talk. Caller holds m.mu.
func (m *Manager) rosterLocked() []player {
	entries := make([]string, 0, len(m.online))
	for k := range m.online {
		entries = append(entries, k)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := m.online[entries[i]], m.online[entries[j]]
		if a.web != b.web {
			return b.web
		}
		return entries[i] < entries[j]
	})
	seen := make(map[string]bool, len(entries))
	out := make([]player, 0, len(entries))
	for _, k := range entries {
		if p := m.online[k]; !seen[p.key] {
			seen[p.key] = true
			out = append(out, p)
		}
	}
	return out
}
