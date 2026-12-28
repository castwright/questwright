// Package account links a person's per-network identities (IRC, Twitch,
// Discord, YouTube, Kick) into one shared account, so the game treats them as
// a single player. Viewers sign in on the web with a platform and link the
// others there (SignIn, PlanLink, Link); IRC links with a one-time code from
// the web (!link <code>). The older password flow (!register, then !link from
// other networks) still works, and can be closed to new accounts. State lives
// in a store.Store.
//
// The verbs are !register / !link rather than !login, which bots commonly
// reserve for admin sessions.
package account

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// Manager handles account commands and resolves identities to accounts.
type Manager struct {
	store store.Store
	out   chat.Sender
	log   *slog.Logger
	now   func() time.Time

	mu     sync.RWMutex
	types  map[string]string // network name → platform type
	heroes Heroes
	closed string // non-empty: !register is closed, and this says where to go

	onLeave func(acct string)
}

// New returns a Manager backed by store, replying via out.
//
// Accounts are global: pass the unscoped store, not store.Scoped, so one
// account and its linked identities serve every world. Each world keeps its own
// hero for the account.
func New(store store.Store, out chat.Sender, log *slog.Logger) *Manager {
	return &Manager{store: store, out: out, log: log, now: time.Now, types: map[string]string{}}
}

// SetNetworkType records which platform a network (an adapter's name) is. On
// twitch, youtube, kick and discord, an identity is the platform and its user
// ID, so two adapters on one platform, and a web sign-in, all agree on who a
// viewer is.
func (m *Manager) SetNetworkType(network, typ string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.types[strings.ToLower(network)] = strings.ToLower(typ)
}

// CloseRegistration stops !register from creating accounts; the reply says
// where to go instead. Existing password accounts still !link.
func (m *Manager) CloseRegistration(where string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = where
}

// platforms have stable, global user IDs.
var platforms = map[string]bool{"twitch": true, "youtube": true, "kick": true, "discord": true}

// IsPlatform reports whether typ has global user IDs, so its identities are
// the platform and the ID.
func IsPlatform(typ string) bool { return platforms[typ] }

// PlatformIdentity is the identity key for a platform user ID: the same key a
// chat message from that user resolves through.
func PlatformIdentity(typ, id string) string { return strings.ToLower(typ) + "|" + id }

// identity is the stable per-network key for a sender. On a platform with
// global user IDs it's the platform and the ID (case kept: YouTube IDs are
// case-sensitive). Elsewhere it's the network and the verified account (an IRC
// services account) or else the nick, lowercased.
//
// A nick on a platform isn't an ID, though it can look like one: a login can be all
// digits. It gets a key nobody has, since an adapter's name may be its platform's.
func (m *Manager) identity(network, account, nick string) string {
	m.mu.RLock()
	typ := m.types[strings.ToLower(network)]
	m.mu.RUnlock()
	if platforms[typ] {
		if account != "" {
			return PlatformIdentity(typ, account)
		}
		return strings.ToLower(network) + "|@" + strings.ToLower(nick)
	}
	id := account
	if id == "" {
		id = nick
	}
	return strings.ToLower(network) + "|" + strings.ToLower(id)
}

func linkKey(id string) string  { return "acct:id:" + id }
func pwKey(name string) string  { return "acct:pw:" + name }
func memKey(name string) string { return "acct:links:" + name }

// Resolve returns the canonical player key for a sender: their linked account
// name if any, else their raw network identity (so unlinked users stay per-network).
// An identity that was unlinked from the account it's the key of gets a key of
// its own.
//
// It returns "" when the store can't say. The raw identity would be a guess, and
// for somebody who left the account it's the key of, the wrong one: do nothing.
func (m *Manager) Resolve(network, account, nick string) string {
	id := m.identity(network, account, nick)
	key, err := m.resolve(context.Background(), id, nick)
	if err != nil {
		m.log.Warn("can't tell who a message is from", "identity", id, "err", err)
		return ""
	}
	return key
}

func (m *Manager) resolve(ctx context.Context, id, nick string) (string, error) {
	if acct, err := m.store.GetStr(ctx, linkKey(id)); err != nil || acct != "" {
		return acct, err
	}
	if past, err := m.store.HGetAll(ctx, memKey(id)); err != nil || len(past) == 0 {
		return id, err // never an account: nearly everyone
	}
	return m.settle(ctx, id, nick)
}

// Handle processes account commands (DM-only). Returns true if it consumed one.
func (m *Manager) Handle(msg chat.Message) bool {
	if !msg.Private {
		return false
	}
	fields := strings.Fields(msg.Text)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "!register":
		m.register(msg, fields)
	case "!link":
		m.link(msg, fields)
	case "!whoami":
		m.whoami(msg)
	case "!unlink":
		m.unlink(msg)
	default:
		return false
	}
	return true
}

func (m *Manager) register(msg chat.Message, fields []string) {
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed != "" {
		m.reply(msg, "new accounts aren't made here any more: "+closed)
		return
	}
	if len(fields) < 3 {
		m.reply(msg, "usage: !register <name> <password>")
		return
	}
	name := normName(fields[1])
	if name == "" {
		m.reply(msg, "name must be letters/numbers/_- (1-32 chars).")
		return
	}
	ctx := context.Background()
	const taken = "that account name is taken."
	if is, err := m.nameTaken(ctx, name); err == nil && is { // open checks again; this saves the slow hash
		m.reply(msg, taken)
		return
	}
	id := m.identity(msg.Network, msg.Account, msg.Nick)
	if on, err := m.store.GetStr(ctx, linkKey(id)); err != nil {
		m.log.Error("can't tell whether an identity is linked", "identity", id, "err", err)
		m.reply(msg, unsure)
		return
	} else if on != "" { // open checks again; this saves the slow hash
		m.reply(msg, linkedAlready(on))
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(fields[2]), bcrypt.DefaultCost)
	if err != nil {
		m.log.Warn("bcrypt failed", "err", err)
		m.reply(msg, "couldn't create the account, try again.")
		return
	}
	err = m.open(ctx, id, name, string(hash))
	if errors.Is(err, errTaken) {
		m.reply(msg, taken)
		return
	}
	if linked := (errLinked{}); errors.As(err, &linked) {
		m.reply(msg, linkedAlready(linked.to))
		return
	}
	if err != nil {
		m.log.Error("register failed part way", "identity", id, "account", name, "err", err)
		m.reply(msg, "couldn't finish making the account. Try !link "+name+" <password>, or !register again if there's no such account.")
		return
	}
	m.reply(msg, "registered '"+name+"' and linked this identity. From your other networks, DM me: !link "+name+" <password>")
}

var errTaken = errors.New("that account name is taken")

// errLinked is that an identity is on an account already.
type errLinked struct{ to string }

func (e errLinked) Error() string { return "already linked to " + e.to }

func linkedAlready(to string) string {
	return "this identity is already linked to '" + to + "'. !unlink first."
}

const unsure = "couldn't check that just now, try again."

// nameTaken reports whether there is, or ever was, an account with this name. One
// that's lost its password still has whoever's on it.
func (m *Manager) nameTaken(ctx context.Context, name string) (bool, error) {
	if h, err := m.store.GetStr(ctx, pwKey(name)); err != nil || h != "" {
		return h != "", err
	}
	links, err := m.store.HGetAll(ctx, memKey(name))
	return len(links) > 0, err
}

// open makes a password account and puts ident on it.
func (m *Manager) open(ctx context.Context, ident, name, hash string) error {
	done, err := m.begin(ctx)
	if err != nil {
		return err
	}
	defer done()
	if is, err := m.nameTaken(ctx, name); err != nil {
		return err
	} else if is {
		return errTaken
	}
	if on, err := m.store.GetStr(ctx, linkKey(ident)); err != nil {
		return err
	} else if on != "" {
		return errLinked{on}
	}
	if err := m.store.SetStr(ctx, pwKey(name), hash); err != nil {
		return err
	}
	_, err = m.joinLocked(ctx, ident, name, hash)
	return err
}

func (m *Manager) link(msg chat.Message, fields []string) {
	ctx := context.Background()
	if len(fields) >= 2 && m.redeemCode(ctx, msg, fields) {
		return
	}
	if len(fields) < 3 {
		m.reply(msg, "usage: !link <code> (get one on the web), or !link <name> <password>")
		return
	}
	name := normName(fields[1])
	hash, err := m.store.GetStr(ctx, pwKey(name))
	if err != nil {
		m.log.Error("can't read an account's password", "account", name, "err", err)
		m.reply(msg, "couldn't check that account just now, try again.")
		return
	}
	const none = "no such account."
	if hash == "" {
		m.reply(msg, none)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(fields[2])) != nil {
		m.reply(msg, "wrong password.")
		return
	}
	id := m.identity(msg.Network, msg.Account, msg.Nick)
	from, err := m.join(ctx, id, name, hash)
	if errors.Is(err, ErrNoPassword) {
		m.reply(msg, none)
		return
	}
	if errors.Is(err, errMerged) {
		m.reply(msg, "'"+name+"' was merged into another account, so its password doesn't work any more. Sign in on the web and get a code for !link <code>.")
		return
	}
	if err != nil {
		m.log.Error("password link failed", "identity", id, "account", name, "err", err)
		m.reply(msg, "couldn't link this identity, try again.")
		return
	}
	if from != "" {
		m.departed(from)
	}
	m.reply(msg, "linked this identity to '"+name+"'. you're now one player across networks.")
}

var errMerged = errors.New("that account was merged into another")

// join puts ident on a password account, and returns the account it left to do
// that, if any. It doesn't follow a merge: the password was for that account, and
// whoever set it may have been unlinked from the survivor since.
//
// hash is the one their password matched. Checking that is too slow to do with
// changing held, and it may have been removed since.
func (m *Manager) join(ctx context.Context, ident, acct, hash string) (from string, err error) {
	done, err := m.begin(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	return m.joinLocked(ctx, ident, acct, hash)
}

// joinLocked is join for a caller that holds changing.
func (m *Manager) joinLocked(ctx context.Context, ident, acct, hash string) (from string, err error) {
	if now, err := m.store.GetStr(ctx, pwKey(acct)); err != nil {
		return "", err
	} else if now != hash {
		return "", ErrNoPassword
	}
	from, err = m.store.GetStr(ctx, linkKey(ident))
	if err != nil || from == acct {
		return "", err
	}
	if merged, err := m.merged(ctx, acct); err != nil {
		return "", err
	} else if merged {
		return "", errMerged
	}
	if from != "" {
		if err := m.keep(ctx, from); err != nil {
			return "", err
		}
		if _, err := m.home(ctx, ident); err != nil { // the old account may be its home, with others on it
			return "", err
		}
		if err := m.leaving(ctx, from); err != nil {
			return "", err
		}
	}
	if err := m.claim(ctx, acct, ident); err != nil || from == "" {
		return "", err
	}
	if err := m.left(ctx, from, ident); err != nil { // only the list: the link has moved
		m.log.Warn("an identity is still on its old account's list", "identity", ident, "account", from, "err", err)
	}
	return from, nil
}

func (m *Manager) whoami(msg chat.Message) {
	ctx := context.Background()
	id := m.identity(msg.Network, msg.Account, msg.Nick)
	name, err := m.store.GetStr(ctx, linkKey(id))
	if err != nil {
		m.log.Error("can't tell whether an identity is linked", "identity", id, "err", err)
		m.reply(msg, unsure)
		return
	}
	if name == "" {
		m.reply(msg, "this identity isn't linked. !register <name> <password> to start, or !link <name> <password>.")
		return
	}
	m.reply(msg, "account '"+name+"' — linked: "+strings.Join(m.Identities(ctx, name), ", "))
}

func (m *Manager) reply(msg chat.Message, text string) {
	m.out.Say(msg.Network, msg.Channel, text)
}

// normName keeps account names safe: lowercase letters/digits/_/- only, 1-32.
func normName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > 32 {
		return ""
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !ok {
			return ""
		}
	}
	return s
}
