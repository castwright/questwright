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
		_ = m.store.HSet(ctx, sheetKey(key), "retired", 0) // back in use after an !unlink
	}
	_ = m.store.SetStr(ctx, shownKey(key), nick)
	_ = m.store.SetStr(ctx, wearsKey(network, key), foldNick(nick))
	_ = m.store.HSet(ctx, wornByKey(network, nick), key, m.now().Unix())
}

// named finds the heroes name could mean to someone on network, likeliest
// first. Whoever is online by that name wins outright; otherwise it's every
// hero last seen wearing it, most recent first. A full hero key also works,
// for telling two apart.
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
	if len(keys) == 0 && strings.Contains(name, "|") && m.playing(ctx, name) {
		return []string{name}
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

// sayWhich asks for a full key, since name fits every hero in keys.
func (m *Manager) sayWhich(msg chat.Message, name string, keys []string) {
	more := ""
	if len(keys) > 3 {
		keys, more = keys[:3], ", …"
	}
	m.out.Say(msg.Network, msg.Channel, "more than one hero goes by "+name+". use the full key: "+strings.Join(keys, ", ")+more)
}
