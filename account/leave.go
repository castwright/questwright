package account

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/castwright/questwright/chat"
)

// Leaving an account. An account's key is usually its first identity, so that
// identity can't just go back to playing as itself after an !unlink: that's
// still the account, and still the hero of everyone who stayed. So every
// identity has a home, the key it plays under when it's on nobody else's
// account. It starts as the identity itself. When an identity walks out of its
// own home and others stay, the home is theirs and it gets a fresh one. If just
// one stays, the home is as good as its own: it's where that identity goes when
// it leaves whatever it's on next.

// changing is held while links change: take it with begin. It's one lock for the
// process because every world has a Manager of its own, all over the same store.
var changing sync.Mutex

// begin takes changing, and carries out a link that broke off part way before
// anything else changes. Call done when finished, unless there's an error.
func (m *Manager) begin(ctx context.Context) (done func(), err error) {
	changing.Lock()
	defer func() {
		if done == nil { // it failed, or panicked
			changing.Unlock()
		}
	}()
	broken, err := m.resume(ctx)
	if err != nil {
		return nil, err
	}
	return func() {
		changing.Unlock()
		if broken != "" {
			m.departed(broken)
		}
	}, nil
}

// homeKey holds an identity's home once it isn't the identity itself.
func homeKey(ident string) string { return "acct:home:" + ident }

// keptKey holds the account an identity had to itself when it last moved on,
// if that isn't its home already. It goes back there, unless somebody else has it.
func keptKey(ident string) string { return "acct:kept:" + ident }

// leftKey counts the identities that have left an account, merges included, so
// a link code made before one did stops working.
func leftKey(acct string) string { return "acct:left:" + acct }

// nextHome is the home after key: the identity, then identity#2, #3 and so on.
// No platform ID or IRC nick has a # in it.
func nextHome(ident, key string) string {
	n := 1
	if s, ok := strings.CutPrefix(key, ident+"#"); ok {
		n, _ = strconv.Atoi(s)
	}
	return ident + "#" + strconv.Itoa(n+1)
}

// members are the identities on an account, sorted. The account's own list can
// be behind, so each has to point back.
func (m *Manager) members(ctx context.Context, acct string) ([]string, error) {
	links, err := m.store.HGetAll(ctx, memKey(acct))
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(links))
	for id, v := range links {
		if v != 1 {
			continue
		}
		on, err := m.store.GetStr(ctx, linkKey(id))
		if err != nil {
			return nil, err
		}
		if on == acct {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// home is the key ident plays under on its own. The caller holds changing.
func (m *Manager) home(ctx context.Context, ident string) (string, error) {
	kept, err := m.store.GetStr(ctx, keptKey(ident))
	if err != nil {
		return "", err
	}
	if kept != "" {
		if taken, err := m.taken(ctx, kept, ident); err != nil {
			return "", err
		} else if !taken {
			return kept, nil
		}
		if err := m.store.Del(ctx, keptKey(ident)); err != nil { // theirs for good
			return "", err
		}
	}
	return m.ownHome(ctx, ident)
}

// keep makes acct the home of the one identity on it, if there's just one. Call
// it before that changes. A password account isn't anybody's: whoever knows the
// password can get in. The caller holds changing.
func (m *Manager) keep(ctx context.Context, acct string) error {
	ids, err := m.members(ctx, acct)
	if err != nil || len(ids) != 1 {
		return err
	}
	if h, err := m.store.GetStr(ctx, pwKey(acct)); err != nil || h != "" {
		return err
	}
	if home, err := m.home(ctx, ids[0]); err != nil || home == acct {
		return err
	}
	// Whoever it's named after left it. If that was before homes were kept, it
	// may still be down as theirs, and this is the last chance to tell.
	first, _, _ := strings.Cut(acct, "#")
	if _, err := m.ownHome(ctx, first); err != nil {
		return err
	}
	return m.store.SetStr(ctx, keptKey(ids[0]), acct)
}

// ownHome is ident's home among the keys named after it, picking a fresh one if
// somebody else has the last. The caller holds changing.
func (m *Manager) ownHome(ctx context.Context, ident string) (string, error) {
	key, err := m.store.GetStr(ctx, homeKey(ident))
	if err != nil {
		return "", err
	}
	if key == "" {
		key = ident
	}
	taken, err := m.taken(ctx, key, ident)
	if err != nil || !taken {
		return key, err
	}
	key = nextHome(ident, key)
	return key, m.store.SetStr(ctx, homeKey(ident), key)
}

// taken reports whether the account at key belongs to somebody other than ident.
func (m *Manager) taken(ctx context.Context, key, ident string) (bool, error) {
	ids, err := m.members(ctx, key)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(ids, func(id string) bool { return id != ident }) {
		return true, nil
	}
	// Merged into another account, but not with ident on it: whoever stayed
	// took it there. Only links from before homes were kept look like this.
	into, err := m.store.GetStr(ctx, mergedKey(key))
	if err != nil || into == "" {
		return false, err
	}
	links, err := m.store.HGetAll(ctx, memKey(into))
	if err != nil {
		return false, err
	}
	_, went := links[ident]
	return !went, nil
}

// goHome puts ident on its own again and returns its key. Whatever its home was
// merged into, it isn't any more. The caller holds changing.
func (m *Manager) goHome(ctx context.Context, ident, display string) (string, error) {
	key, err := m.home(ctx, ident)
	if err != nil {
		return "", err
	}
	if into, err := m.store.GetStr(ctx, mergedKey(key)); err != nil {
		return "", err
	} else if into != "" {
		if err := m.store.Del(ctx, mergedKey(key)); err != nil {
			return "", err
		}
	}
	if key == ident {
		return key, m.store.Del(ctx, linkKey(ident)) // unlinked identities are their own key
	}
	if d, _ := m.store.GetStr(ctx, displayKey(key)); d == "" && display != "" {
		if err := m.store.SetStr(ctx, displayKey(key), display); err != nil {
			return "", err
		}
	}
	return key, m.claim(ctx, key, ident)
}

// leaving stops acct's link codes. Call it before an identity's link moves, so
// one that fails after that has only cost somebody a new code.
func (m *Manager) leaving(ctx context.Context, acct string) error {
	_, err := m.store.Incr(ctx, leftKey(acct), 1)
	return err
}

// left takes ident off acct's list. Call it after ident's link has moved: until
// then acct would look like it had fewer identities than it does.
func (m *Manager) left(ctx context.Context, acct, ident string) error {
	return m.store.HSet(ctx, memKey(acct), ident, 0)
}

// settle is the key for an identity with no link but with a past: it was
// unlinked, maybe before homes were kept.
func (m *Manager) settle(ctx context.Context, ident, display string) (string, error) {
	done, err := m.begin(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	if acct, err := m.store.GetStr(ctx, linkKey(ident)); err != nil || acct != "" {
		return acct, err
	}
	return m.goHome(ctx, ident, display)
}

func (m *Manager) unlink(msg chat.Message) {
	ctx := context.Background()
	id := m.identity(msg.Network, msg.Account, msg.Nick)
	from, reply := m.leave(ctx, id, msg.Nick)
	m.reply(msg, reply)
	if from != "" {
		m.departed(from)
	}
}

// leave takes id off its account. It returns the account it left, or "" if it
// didn't, and what to tell them.
func (m *Manager) leave(ctx context.Context, id, nick string) (from, reply string) {
	const broke = "couldn't unlink this identity, try again."
	done, err := m.begin(ctx)
	if err != nil {
		return "", broke
	}
	defer done()
	from, err = m.store.GetStr(ctx, linkKey(id))
	if err != nil {
		return "", broke
	}
	if from == "" {
		return "", "this identity isn't linked."
	}
	ids, err := m.members(ctx, from)
	if err != nil {
		return "", broke
	}
	alone := !slices.ContainsFunc(ids, func(other string) bool { return other != id })
	if h, err := m.store.GetStr(ctx, pwKey(from)); err != nil {
		return "", broke
	} else if alone && h == "" {
		// Nobody could ever get back in to what it left.
		return "", "this is the only identity on its account, so there's nothing to unlink it from."
	}
	if err := m.leaving(ctx, from); err != nil {
		return "", broke
	}
	if _, err := m.goHome(ctx, id, nick); err != nil {
		m.log.Error("unlink failed part way", "identity", id, "account", from, "err", err)
		return "", broke
	}
	if err := m.left(ctx, from, id); err != nil {
		// It has left all the same: a list entry counts only if the link agrees.
		m.log.Warn("an unlinked identity is still on its old account's list", "identity", id, "account", from, "err", err)
	}
	m.log.Info("identity unlinked", "identity", id, "account", from)
	return from, "unlinked this identity from '" + from + "'. Heroes on that account stay with it."
}

// SetOnLeave wires in what to do once an identity has left an account, or a link
// has merged the account away: anything open that still has somebody down as
// acct should look again. It's called with no locks held.
func (m *Manager) SetOnLeave(fn func(acct string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onLeave = fn
}

func (m *Manager) departed(acct string) {
	m.mu.RLock()
	fn := m.onLeave
	m.mu.RUnlock()
	if fn != nil {
		fn(acct)
	}
}

// SessionAccount is the account a web session is for now, and whether it's still
// good. ident is the identity that signed in: the session goes where it goes,
// and ends when it's unlinked. Sessions from before that was kept have acct
// alone. Any identity on it could have opened one, so they end once one leaves.
func (m *Manager) SessionAccount(ctx context.Context, acct, ident string) (string, bool) {
	if ident != "" {
		now, err := m.store.GetStr(ctx, linkKey(ident))
		return now, err == nil && now != ""
	}
	acct = m.Current(ctx, acct)
	links, err := m.store.HGetAll(ctx, memKey(acct))
	if err != nil {
		return "", false
	}
	ids, err := m.members(ctx, acct)
	return acct, err == nil && len(ids) > 0 && len(ids) == len(links)
}
