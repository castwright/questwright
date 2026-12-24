package game

import (
	"context"
	"sort"
	"strings"

	"github.com/castwright/questwright/chat"
)

// Players name each other by nick, but most heroes are keyed by a user ID or
// an account. Every nick a hero is seen under is indexed per network, both
// ways: nick → the heroes seen with it, and hero → the nick they wear now. The
// second is what catches a name that has since moved on to someone else.

func wornByKey(network, nick string) string {
	return "rpg:wornby:" + strings.ToLower(network) + "|" + foldNick(nick)
}

func wearsKey(network, key string) string {
	return "rpg:wears:" + strings.ToLower(network) + "|" + key
}

// foldNick is how a nick is compared: as a mention or not, in any case, with
// spaces (Discord allows them) as underscores so it fits in one word.
func foldNick(nick string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimPrefix(nick, "@")), "_"))
}

// sawNick records that the hero under key goes by nick on network.
func (m *Manager) sawNick(network, nick, key string) {
	if nick == "" {
		return
	}
	ctx := context.Background()
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(key)); sheet["retired"] != 0 {
		m.unretire(ctx, key, sheet["level"]) // back in use after an !unlink
	}
	_ = m.store.SetStr(ctx, wearsKey(network, key), foldNick(nick))
	_ = m.store.HSet(ctx, wornByKey(network, nick), key, m.now().Unix())
	_ = m.store.HSet(ctx, nicksKey(key), strings.ToLower(network)+"|"+foldNick(nick), 1)
}

// unretire undoes Retire, except for the guild the hero left.
func (m *Manager) unretire(ctx context.Context, key string, level int64) {
	_ = m.store.HSet(ctx, sheetKey(key), "retired", 0)
	m.rank(ctx, key, level)
	_ = m.store.ZRem(ctx, retiredKey(), key)
	m.publish(Event{Kind: EventLevel, Hero: key})
}

// rank puts a hero on the leaderboard at level, wherever they were on it before.
func (m *Manager) rank(ctx context.Context, key string, level int64) {
	if score, err := m.store.ZScore(ctx, boardKey(), key); err == nil {
		_, _ = m.store.ZIncr(ctx, boardKey(), key, level-score)
	}
}

// nicksKey lists every "network|nick" a hero has been seen under, so wiping it
// can clear the index above.
func nicksKey(player string) string { return "rpg:nicks:" + player }

// retiredKey ranks every hero a link has retired. They're off the board, so
// this is how a wipe finds them.
func retiredKey() string { return "rpg:retired" }

// eraseHero deletes everything the store keeps under a hero's key. A new kind of
// per-hero key has to be deleted here.
func (m *Manager) eraseHero(ctx context.Context, key string) {
	m.forgetNicks(ctx, key)
	for _, s := range itemSlots {
		_ = m.store.Del(ctx, nameKey(key, s))
	}
	for _, k := range []string{
		shownKey(key), namedByKey(key), classKey(key), raceKey(key), stashKey(key), mountKey(key),
		petKey(key), dungeonKey(key), bestiaryKey(key), collectionKey(key), sheetKey(key),
	} {
		if k != realmBestiaryKey() { // a hero called "realm" would share it
			_ = m.store.Del(ctx, k)
		}
	}
}

// forgetNicks takes a hero out of the nick index. Call it while namedByKey is
// still there.
func (m *Manager) forgetNicks(ctx context.Context, key string) {
	nicks, _ := m.store.HGetAll(ctx, nicksKey(key))
	networks := map[string]bool{}
	for id := range nicks {
		network, _, _ := strings.Cut(id, "|")
		networks[network] = true
	}
	// Heroes from before nicksKey: try each network we can still tell they use.
	namer, _ := m.store.GetStr(ctx, namedByKey(key))
	for _, id := range []string{key, namer} {
		if network, _, ok := strings.Cut(id, "|"); ok {
			networks[strings.ToLower(network)] = true
		}
	}
	m.mu.Lock()
	for _, p := range m.online {
		if p.key == key {
			networks[strings.ToLower(p.network)] = true
		}
	}
	m.mu.Unlock()

	for network := range networks {
		if nick, _ := m.store.GetStr(ctx, wearsKey(network, key)); nick != "" {
			m.unwear(ctx, network, nick, key)
		}
		_ = m.store.Del(ctx, wearsKey(network, key))
	}
	for id := range nicks {
		network, nick, _ := strings.Cut(id, "|")
		m.unwear(ctx, network, nick, key)
	}
	_ = m.store.Del(ctx, nicksKey(key))
}

// unwear drops key from the heroes seen as nick. A store can't delete one field
// of a hash, so this puts the others back. One it loses to a crash is indexed
// again the next time they're seen.
func (m *Manager) unwear(ctx context.Context, network, nick, key string) {
	worn, err := m.store.HGetAll(ctx, wornByKey(network, nick))
	if _, ok := worn[key]; err != nil || !ok {
		return
	}
	_ = m.store.Del(ctx, wornByKey(network, nick))
	for other, ts := range worn {
		if other != key {
			_ = m.store.HSet(ctx, wornByKey(network, nick), other, ts)
		}
	}
}

// namedByKey holds the chat account a hero's public name belongs to.
func namedByKey(player string) string { return "rpg:namedby:" + player }

// nameHero makes nick the hero's public name, if this chat account is the one
// that names them: the first they were seen under. If the name followed
// whichever linked account spoke last, watching it change would show which
// accounts belong together.
func (m *Manager) nameHero(network, nick, account, key string) {
	if nick == "" {
		return
	}
	ctx := context.Background()
	who := strings.ToLower(network) + "|" + account
	if account == "" {
		who += foldNick(nick)
	}
	shown, _ := m.store.GetStr(ctx, shownKey(key))
	switch owner, _ := m.store.GetStr(ctx, namedByKey(key)); {
	case owner == who:
	case owner != "":
		return
	default:
		// Named before owners were kept. The account the key is made of may
		// claim it, or one that's already using it.
		_, own, _ := strings.Cut(key, "|")
		if shown != "" && (account == "" || own != account) && foldNick(shown) != foldNick(nick) {
			return
		}
		_ = m.store.SetStr(ctx, namedByKey(key), who)
	}
	if shown != nick {
		_ = m.store.SetStr(ctx, shownKey(key), nick)
	}
}

// publicName is what p is called outside chat.
func (m *Manager) publicName(p player) string {
	if n := shownName(context.Background(), m.store, p.key); n != "" {
		return n
	}
	return p.nick
}

// named finds the heroes name could mean to someone on network, likeliest
// first. Whoever is online by that name wins outright; otherwise it's every
// hero last seen wearing it, most recent first. The start of a hero's ID also
// works, for telling two apart.
func (m *Manager) named(ctx context.Context, network, name string) []string {
	want := foldNick(name)
	if want == "" {
		return nil
	}
	seen := map[string]int64{}
	worn, _ := m.store.HGetAll(ctx, wornByKey(network, name))
	for key, ts := range worn {
		if now, _ := m.store.GetStr(ctx, wearsKey(network, key)); now == want {
			seen[key] = ts
		}
	}
	// The name may be the key itself: an IRC nick, or a linked one.
	if key := m.resolve(network, "", strings.TrimPrefix(name, "@")); seen[key] == 0 {
		seen[key] = 0
	}
	here := map[string]bool{}
	m.mu.Lock()
	for _, p := range m.online {
		if _, ok := seen[p.key]; ok || !p.web && p.network == network && foldNick(p.nick) == want {
			here[p.key] = true
		}
	}
	m.mu.Unlock()

	var keys []string
	if len(here) > 0 {
		for key := range here {
			keys = append(keys, key)
		}
	} else {
		for key := range seen {
			if m.playing(ctx, key) {
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		keys, _ = heroesByID(ctx, m.store, name)
	}
	sort.Slice(keys, func(i, j int) bool {
		if seen[keys[i]] != seen[keys[j]] {
			return seen[keys[i]] > seen[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

// playing reports whether key has a hero that hasn't been retired by a link.
func (m *Manager) playing(ctx context.Context, key string) bool {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	_, enrolled := sheet["level"]
	return enrolled && sheet["retired"] == 0
}

// lookup is the likeliest hero for name, for commands that only read. It's ""
// when nobody by that name plays.
func (m *Manager) lookup(ctx context.Context, network, name string) string {
	if keys := m.named(ctx, network, name); len(keys) > 0 {
		return keys[0]
	}
	return ""
}

// lookupOne is the one hero name means, for commands that change them. When
// nobody fits, or more than one does, it says so in the channel instead.
func (m *Manager) lookupOne(ctx context.Context, msg chat.Message, name string) (string, bool) {
	keys := m.named(ctx, msg.Network, name)
	switch len(keys) {
	case 0:
		m.out.Say(msg.Network, msg.Channel, name+" isn't playing.")
		return "", false
	case 1:
		return keys[0], true
	}
	m.sayWhich(msg, name, keys)
	return "", false
}

// sayWhich asks for a hero ID, since name fits every hero in keys.
func (m *Manager) sayWhich(msg chat.Message, name string, keys []string) {
	more := ""
	if len(keys) > 3 {
		keys, more = keys[:3], ", …"
	}
	ids := readHeroIDs(context.Background(), m.store)
	short := make([]string, len(keys))
	for i, k := range keys {
		short[i] = ids.of(k)[:shortID]
	}
	m.out.Say(msg.Network, msg.Channel, "more than one hero goes by "+name+". use one of these instead: "+strings.Join(short, ", ")+more)
}
