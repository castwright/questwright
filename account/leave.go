package account

import (
	"context"
	"errors"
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

// home is the key ident plays under on its own, and makes a note of what
// findHome worked out. The caller holds changing.
func (m *Manager) home(ctx context.Context, ident string) (string, error) {
	h, err := m.findHome(ctx, ident)
	if err != nil {
		return "", err
	}
	if h.lost {
		if err := m.store.Del(ctx, keptKey(ident)); err != nil { // theirs for good
			return "", err
		}
	}
	if h.fresh {
		return h.key, m.store.SetStr(ctx, homeKey(ident), h.key)
	}
	return h.key, nil
}

// foundHome is where an identity's home is, and what has changed about it.
type foundHome struct {
	key   string
	lost  bool // somebody else has the account it kept
	fresh bool // somebody else has its last home, so this is a new one
}

// findHome works out home without writing anything. The caller holds changing.
func (m *Manager) findHome(ctx context.Context, ident string) (foundHome, error) {
	kept, err := m.store.GetStr(ctx, keptKey(ident))
	if err != nil {
		return foundHome{}, err
	}
	if kept != "" {
		if taken, err := m.taken(ctx, kept, ident); err != nil || !taken {
			return foundHome{key: kept}, err
		}
	}
	key, fresh, err := m.findOwnHome(ctx, ident)
	return foundHome{key: key, lost: kept != "", fresh: fresh}, err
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
	key, fresh, err := m.findOwnHome(ctx, ident)
	if err != nil || !fresh {
		return key, err
	}
	return key, m.store.SetStr(ctx, homeKey(ident), key)
}

func (m *Manager) findOwnHome(ctx context.Context, ident string) (key string, fresh bool, err error) {
	key, err = m.store.GetStr(ctx, homeKey(ident))
	if err != nil {
		return "", false, err
	}
	if key == "" {
		key = ident
	}
	taken, err := m.taken(ctx, key, ident)
	if err != nil || !taken {
		return key, false, err
	}
	return nextHome(ident, key), true, nil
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

var (
	// ErrNotLinked: the identity isn't on that account. Whose it is, if anyone's,
	// is their business.
	ErrNotLinked = errors.New("that identity isn't linked to this account")
	// ErrOnlyIdentity: nobody could ever get back in to the account it'd leave,
	// or not from the web.
	ErrOnlyIdentity = errors.New("that's the only identity on its account")
)

func (m *Manager) unlink(msg chat.Message) {
	id := m.identity(msg.Network, msg.Account, msg.Nick)
	from, err := m.leave(context.Background(), nil, id, msg.Nick)
	switch {
	case errors.Is(err, ErrNotLinked):
		m.reply(msg, "this identity isn't linked.")
	case errors.Is(err, ErrOnlyIdentity):
		m.reply(msg, "this is the only identity on its account, so there's nothing to unlink it from.")
	case err != nil:
		m.reply(msg, "couldn't unlink this identity, try again.")
	default:
		m.reply(msg, "unlinked this identity from '"+from+"'. Heroes on that account stay with it.")
		m.departed(from)
	}
}

// LeavePlan is what unlinking an identity from its account will do. The account
// and its heroes stay with whoever's left on it.
type LeavePlan struct {
	Account, Identity string
	Home              string           // the key it plays under afterwards
	Heroes            map[string]int64 // the heroes waiting for it there, world → level
	Password          bool             // the account has one, so whoever knows it can link back

	by   string // the identity whose session asked
	left int64  // how many had left the account by then
}

// EndsSessions reports whether browsers signed in with the identity are signed
// out. Otherwise it takes them along to an account of its own.
func (p LeavePlan) EndsSessions() bool { return p.Home == p.Identity }

// PlanLeave works out what taking ident off acct does, without doing it, for a
// web session on acct. by is the identity that signed in, or "" if the session
// doesn't say.
func (m *Manager) PlanLeave(ctx context.Context, acct, by, ident string) (LeavePlan, error) {
	p, err := m.whereNext(ctx, acct, by, ident)
	if err != nil {
		return LeavePlan{}, err
	}
	p.Heroes, err = m.heroesOf(ctx, p.Home)
	if err != nil {
		return LeavePlan{}, err
	}
	return p, nil
}

func (m *Manager) whereNext(ctx context.Context, acct, by, ident string) (LeavePlan, error) {
	done, err := m.begin(ctx)
	if err != nil {
		return LeavePlan{}, err
	}
	defer done()
	return m.next(ctx, acct, by, ident)
}

// next is PlanLeave without the heroes. The caller holds changing.
func (m *Manager) next(ctx context.Context, acct, by, ident string) (LeavePlan, error) {
	acct, err := m.asker(ctx, acct, by)
	if err != nil {
		return LeavePlan{}, err
	}
	if _, err := m.canLeave(ctx, acct, ident); err != nil {
		return LeavePlan{}, err
	}
	h, err := m.findHome(ctx, ident)
	if err != nil {
		return LeavePlan{}, err
	}
	hash, err := m.store.GetStr(ctx, pwKey(acct))
	if err != nil {
		return LeavePlan{}, err
	}
	left, err := m.store.Get(ctx, leftKey(acct))
	return LeavePlan{Account: acct, Identity: ident, Home: h.key, Password: hash != "", by: by, left: left}, err
}

// Leave carries out a plan from PlanLeave, or returns ErrStalePlan if links have
// changed since. It doesn't read the heroes again, so plan right before.
func (m *Manager) Leave(ctx context.Context, p LeavePlan) error {
	// Chat shows a hero's name, so its new account can only be called what this
	// one is if this one is named after it.
	name := ""
	if first, _, _ := strings.Cut(p.Account, "#"); first == p.Identity {
		name = m.Display(ctx, p.Account)
	}
	from, err := m.leave(ctx, &p, p.Identity, name)
	if err == nil {
		m.departed(from)
	}
	return err
}

// canLeave is the account id is on, and an error if it can't leave it. From the
// web it has to be acct, and somebody has to stay. In chat acct is "", and an
// account with a password can be left empty. The caller holds changing.
func (m *Manager) canLeave(ctx context.Context, acct, id string) (from string, err error) {
	from, err = m.store.GetStr(ctx, linkKey(id))
	if err != nil {
		return "", err
	}
	if from == "" || acct != "" && from != acct {
		return "", ErrNotLinked
	}
	ids, err := m.members(ctx, from)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(ids, func(other string) bool { return other != id }) {
		return from, nil
	}
	if acct != "" {
		return "", ErrOnlyIdentity
	}
	if h, err := m.store.GetStr(ctx, pwKey(from)); err != nil {
		return "", err
	} else if h == "" {
		return "", ErrOnlyIdentity
	}
	return from, nil
}

// leave takes id off its account, and returns which that was. A plan has to still
// be right; from chat there isn't one. name is for its new account, if it gets one.
func (m *Manager) leave(ctx context.Context, p *LeavePlan, id, name string) (from string, err error) {
	done, err := m.begin(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	if p != nil {
		now, err := m.next(ctx, p.Account, p.by, id)
		if err != nil {
			return "", err
		}
		if now.Account != p.Account || now.Home != p.Home || now.left != p.left {
			return "", ErrStalePlan
		}
		from = now.Account
	} else if from, err = m.canLeave(ctx, "", id); err != nil {
		return "", err
	}
	if err := m.leaving(ctx, from); err != nil {
		return "", err
	}
	if _, err := m.goHome(ctx, id, name); err != nil {
		m.log.Error("unlink failed part way", "identity", id, "account", from, "err", err)
		return "", err
	}
	if err := m.left(ctx, from, id); err != nil {
		// It has left all the same: a list entry counts only if the link agrees.
		m.log.Warn("an unlinked identity is still on its old account's list", "identity", id, "account", from, "err", err)
	}
	m.log.Info("identity unlinked", "identity", id, "account", from)
	return from, nil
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
	acct, ok, err := m.CheckSession(ctx, acct, ident)
	return acct, ok && err == nil
}

// CheckSession is SessionAccount for callers who need to tell a session that's
// over from one that couldn't be looked up.
func (m *Manager) CheckSession(ctx context.Context, acct, ident string) (string, bool, error) {
	if ident != "" {
		now, err := m.store.GetStr(ctx, linkKey(ident))
		return now, now != "", err
	}
	acct = m.Current(ctx, acct)
	links, err := m.store.HGetAll(ctx, memKey(acct))
	if err != nil {
		return "", false, err
	}
	ids, err := m.members(ctx, acct)
	return acct, len(ids) > 0 && len(ids) == len(links), err
}
