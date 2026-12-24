package account

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/castwright/questwright/chat"
)

// Heroes is the server's view of the heroes stored under a player key, across
// every world. Linking uses it to see what a merge would retire.
type Heroes interface {
	// Heroes returns world → level for each world with a hero under key. It may
	// be slow: nothing is locked meanwhile.
	Heroes(ctx context.Context, key string) map[string]int64
	// Retire takes key's heroes off every world's boards. After a failure it can
	// be called again for the same key, and the link isn't finished until it works.
	//
	// It's called while links are locked, so it mustn't call the Manager.
	Retire(ctx context.Context, key string) error
}

// SetHeroes wires in the server's hero view. Without one, links never retire
// anything.
func (m *Manager) SetHeroes(h Heroes) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.heroes = h
}

var (
	// ErrLinkedElsewhere: the identity belongs to an account with other
	// identities, or a password account. Proving one identity doesn't prove the
	// rest, so it isn't absorbed.
	ErrLinkedElsewhere = errors.New("that identity is linked to another account")
	// ErrAlreadyLinked: the identity is already on this account.
	ErrAlreadyLinked = errors.New("that identity is already linked to this account")
	// ErrStalePlan: heroes or links changed since the plan was made.
	ErrStalePlan = errors.New("things changed since this link was planned; try again")
)

func displayKey(acct string) string { return "acct:display:" + acct }
func mergedKey(acct string) string  { return "acct:merged:" + acct }
func codeKey(code string) string    { return "acct:code:" + code }
func codeUsedKey(code string) string {
	return "acct:code:used:" + code
}

// SignIn returns the account for a verified identity, making one when there's
// none. A new account's key is the one Resolve gives the identity, nearly always
// the identity itself, so a hero the viewer grew in chat before signing in is
// already theirs.
func (m *Manager) SignIn(ctx context.Context, ident, display string) (string, error) {
	done, err := m.begin(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	if acct, err := m.store.GetStr(ctx, linkKey(ident)); err != nil {
		return "", err
	} else if acct != "" {
		// Put it on the account's list if it's missing: a sign-in that failed
		// half way used to leave it off, and then the account looks empty.
		links, err := m.store.HGetAll(ctx, memKey(acct))
		if err == nil && links[ident] != 1 {
			err = m.store.HSet(ctx, memKey(acct), ident, 1)
		}
		return acct, err
	}
	key, err := m.goHome(ctx, ident, display)
	if err != nil {
		return "", err
	}
	if err := m.store.SetStr(ctx, displayKey(key), display); err != nil {
		return "", err
	}
	return key, m.claim(ctx, key, ident)
}

// claim puts ident on acct. The list goes first: an entry with no link behind it
// is ignored, but a link that isn't on the list hides ident from the account.
func (m *Manager) claim(ctx context.Context, acct, ident string) error {
	if err := m.store.HSet(ctx, memKey(acct), ident, 1); err != nil {
		return err
	}
	return m.store.SetStr(ctx, linkKey(ident), acct)
}

// Current follows merges: the account that acct now lives on as. An account with
// identities on it is where it is, whatever it was once merged into.
func (m *Manager) Current(ctx context.Context, acct string) string {
	for range 8 { // merges chain at most a few deep; bound it anyway
		next, _ := m.store.GetStr(ctx, mergedKey(acct))
		if next == "" {
			return acct
		}
		if ids, err := m.members(ctx, acct); err != nil || len(ids) > 0 {
			return acct
		}
		acct = next
	}
	return acct
}

// merged reports whether acct lives on only as another account.
func (m *Manager) merged(ctx context.Context, acct string) (bool, error) {
	into, err := m.store.GetStr(ctx, mergedKey(acct))
	if err != nil || into == "" {
		return false, err
	}
	ids, err := m.members(ctx, acct)
	return len(ids) == 0, err
}

// Display is the account's display name: the one it signed in with, else the
// part of the key after the network.
func (m *Manager) Display(ctx context.Context, acct string) string {
	if d, _ := m.store.GetStr(ctx, displayKey(acct)); d != "" {
		return d
	}
	if _, after, ok := strings.Cut(acct, "|"); ok {
		return after
	}
	return acct
}

// Identities lists an account's linked identities, sorted.
func (m *Manager) Identities(ctx context.Context, acct string) []string {
	ids, _ := m.members(ctx, acct)
	return ids
}

// LinkPlan is what linking an identity to an account will do. When both sides
// have heroes, the side with more total levels survives: every identity moves
// to the survivor's key and the loser's heroes retire. Ties keep Account.
type LinkPlan struct {
	Account  string // the account asking (a web session or a link code's)
	Identity string // the identity being linked
	Survivor string // the account key everything ends up on
	Loser    string // the key that stops being played (an account or a bare identity)
	// Retire is the loser's heroes, world → level. Show it and ask before Link.
	Retire map[string]int64
}

// PlanLink works out what linking ident to acct does, without linking
// anything.
func (m *Manager) PlanLink(ctx context.Context, acct, ident string) (LinkPlan, error) {
	acct, other, err := m.lockedSides(ctx, acct, ident)
	if err != nil {
		return LinkPlan{}, err
	}
	return decide(acct, ident, other, m.heroesOf(ctx, acct), m.heroesOf(ctx, other)), nil
}

func (m *Manager) lockedSides(ctx context.Context, acct, ident string) (now, other string, err error) {
	done, err := m.begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer done()
	return m.sides(ctx, acct, ident)
}

// sides is the two keys that linking ident to acct would merge: where acct is
// now, and what ident plays under. The caller holds changing.
func (m *Manager) sides(ctx context.Context, acct, ident string) (now, other string, err error) {
	acct = m.Current(ctx, acct)
	other, err = m.store.GetStr(ctx, linkKey(ident))
	if err != nil {
		return "", "", err
	}
	switch {
	case other == acct:
		return "", "", ErrAlreadyLinked
	case other != "":
		// Only an account that is just this identity can be absorbed.
		if ids, err := m.members(ctx, other); err != nil {
			return "", "", err
		} else if len(ids) != 1 || ids[0] != ident {
			return "", "", ErrLinkedElsewhere
		}
		if h, _ := m.store.GetStr(ctx, pwKey(other)); h != "" {
			return "", "", ErrLinkedElsewhere
		}
	default:
		if other, err = m.home(ctx, ident); err != nil { // unlinked: its chat hero lives at home
			return "", "", err
		}
		if other == acct {
			return "", "", ErrAlreadyLinked
		}
	}
	return acct, other, nil
}

// decide is the plan for merging acct and other, given the heroes on each.
func decide(acct, ident, other string, mine, theirs map[string]int64) LinkPlan {
	p := LinkPlan{Account: acct, Identity: ident, Survivor: acct, Loser: other, Retire: theirs}
	if total(theirs) > total(mine) {
		p.Survivor, p.Loser, p.Retire = other, acct, mine
	}
	if p.Retire == nil {
		p.Retire = map[string]int64{}
	}
	return p
}

func (m *Manager) heroesOf(ctx context.Context, key string) map[string]int64 {
	m.mu.RLock()
	h := m.heroes
	m.mu.RUnlock()
	if h == nil {
		return nil
	}
	return h.Heroes(ctx, key)
}

func total(levels map[string]int64) int64 {
	var n int64
	for _, l := range levels {
		n += l
	}
	return n
}

// Link carries out a plan from PlanLink. It plans again first and refuses if
// the answer changed, so a confirm page left open can't retire the wrong hero.
//
// If it fails part way, the rest is done before the next change to any link.
func (m *Manager) Link(ctx context.Context, p LinkPlan) error {
	if err := m.doLink(ctx, p); err != nil {
		return err
	}
	m.log.Info("identity linked", "identity", p.Identity, "survivor", p.Survivor, "loser", p.Loser, "retired", len(p.Retire))
	m.departed(p.Loser)
	return nil
}

func (m *Manager) doLink(ctx context.Context, p LinkPlan) error {
	// Heroes can take a while to read, so do that before locking anything.
	other := p.Loser
	if other == p.Account {
		other = p.Survivor
	}
	mine, err := m.readSide(ctx, p.Account)
	if err != nil {
		return err
	}
	theirs, err := m.readSide(ctx, other)
	if err != nil {
		return err
	}
	done, err := m.begin(ctx)
	if err != nil {
		return err
	}
	defer done()
	acct, now, err := m.sides(ctx, p.Account, p.Identity)
	if err != nil {
		return err
	}
	if acct != p.Account || now != other {
		return ErrStalePlan
	}
	for _, s := range []side{mine, theirs} {
		if left, err := m.store.Get(ctx, leftKey(s.key)); err != nil {
			return err
		} else if left != s.left { // merged away and back since: its heroes retired
			return ErrStalePlan
		}
	}
	again := decide(acct, p.Identity, other, mine.heroes, theirs.heroes)
	if again.Survivor != p.Survivor || again.Loser != p.Loser || !mapsEqual(again.Retire, p.Retire) {
		return ErrStalePlan
	}
	for _, s := range []side{mine, theirs} {
		if err := m.keep(ctx, s.key); err != nil {
			return err
		}
	}
	// Everything the loser had moves to the survivor, plus the new identity.
	moving, err := m.members(ctx, p.Loser)
	if err != nil {
		return err
	}
	if !slices.Contains(moving, p.Identity) {
		moving = append(moving, p.Identity)
	}
	mv := merge{Loser: p.Loser, Survivor: p.Survivor, Moving: moving, Retire: len(p.Retire) > 0}
	blob, err := json.Marshal(mv)
	if err != nil {
		return err
	}
	if err := m.store.SetStr(ctx, mergingKey, string(blob)); err != nil {
		return err
	}
	return m.carryOut(ctx, mv)
}

// side is one of the two keys a link merges, with the heroes it had when leftKey
// was at left.
type side struct {
	key    string
	left   int64
	heroes map[string]int64
}

func (m *Manager) readSide(ctx context.Context, key string) (side, error) {
	left, err := m.store.Get(ctx, leftKey(key)) // first, so a change while reading shows
	if err != nil {
		return side{}, err
	}
	return side{key: key, left: left, heroes: m.heroesOf(ctx, key)}, nil
}

// merge is a link being carried out: a lot of writes that only make sense
// together. It's kept in the store until they're all done, so one that breaks
// off can be finished. Half of it can't be planned again, since the identities
// that have already moved change the answer.
type merge struct {
	Loser    string   `json:"l"`
	Survivor string   `json:"s"`
	Moving   []string `json:"m"`
	Retire   bool     `json:"r,omitempty"`
}

const mergingKey = "acct:merging"

// resume finishes a merge that broke off, and returns the account it merged
// away, or "" if there wasn't one. The caller holds changing.
func (m *Manager) resume(ctx context.Context) (loser string, err error) {
	blob, err := m.store.GetStr(ctx, mergingKey)
	if err != nil || blob == "" {
		return "", err
	}
	var mv merge
	if err := json.Unmarshal([]byte(blob), &mv); err != nil {
		// Nobody can finish it, and keeping it would stop every later change.
		m.log.Error("dropped a half-done link that can't be read", "err", err)
		return "", m.store.Del(ctx, mergingKey)
	}
	if err := m.carryOut(ctx, mv); err != nil {
		return "", err
	}
	m.log.Info("finished a link that had failed part way", "survivor", mv.Survivor, "loser", mv.Loser)
	return mv.Loser, nil
}

// carryOut does a merge, all of it: doing any step again changes nothing. The
// caller holds changing.
func (m *Manager) carryOut(ctx context.Context, mv merge) error {
	if err := m.leaving(ctx, mv.Loser); err != nil {
		return err
	}
	for _, id := range mv.Moving {
		if err := m.claim(ctx, mv.Survivor, id); err != nil {
			return err
		}
		if err := m.left(ctx, mv.Loser, id); err != nil {
			return err
		}
	}
	if d, err := m.store.GetStr(ctx, displayKey(mv.Survivor)); err != nil {
		return err
	} else if d == "" {
		d, err := m.store.GetStr(ctx, displayKey(mv.Loser))
		if err == nil && d != "" {
			err = m.store.SetStr(ctx, displayKey(mv.Survivor), d)
		}
		if err != nil {
			return err
		}
	}
	// The survivor may have been merged away itself once, even into this loser.
	if err := m.store.Del(ctx, mergedKey(mv.Survivor)); err != nil {
		return err
	}
	if err := m.store.SetStr(ctx, mergedKey(mv.Loser), mv.Survivor); err != nil {
		return err
	}
	if mv.Retire {
		m.mu.RLock()
		h := m.heroes
		m.mu.RUnlock()
		if h != nil {
			if err := h.Retire(ctx, mv.Loser); err != nil {
				return err
			}
		}
	}
	return m.store.Del(ctx, mergingKey)
}

func mapsEqual(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

const linkCodeTTL = 10 * time.Minute

// Link codes skip characters people misread: no 0/o, 1/l/i.
const codeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

type linkCode struct {
	Account string    `json:"a"`
	Expires time.Time `json:"e"`
	Left    int64     `json:"l,omitempty"` // how many had left the account by then
}

// NewLinkCode makes a one-time code that links whoever DMs !link <code> to acct.
func (m *Manager) NewLinkCode(ctx context.Context, acct string) (string, time.Time, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	code := string(b)
	exp := m.now().Add(linkCodeTTL)
	left, err := m.store.Get(ctx, leftKey(acct))
	if err != nil {
		return "", time.Time{}, err
	}
	blob, err := json.Marshal(linkCode{Account: acct, Expires: exp, Left: left})
	if err != nil {
		return "", time.Time{}, err
	}
	if err := m.store.SetStr(ctx, codeKey(code), string(blob)); err != nil {
		return "", time.Time{}, err
	}
	return code, exp, nil
}

// redeemCode handles !link <code> [confirm]. It returns false when fields[1]
// isn't a code ever issued, so the password form gets its turn.
func (m *Manager) redeemCode(ctx context.Context, msg chat.Message, fields []string) bool {
	code := strings.ToLower(fields[1])
	if len(code) != 8 || strings.Trim(code, codeAlphabet) != "" {
		return false
	}
	blob, _ := m.store.GetStr(ctx, codeKey(code))
	if blob == "" {
		return false
	}
	var lc linkCode
	if json.Unmarshal([]byte(blob), &lc) != nil {
		return false
	}
	// Whoever made it may have left the account since.
	left, err := m.store.Get(ctx, leftKey(lc.Account))
	if used, _ := m.store.Get(ctx, codeUsedKey(code)); used > 0 || m.now().After(lc.Expires) || err != nil || left != lc.Left {
		m.reply(msg, "that code has expired or been used. Get a new one on the web.")
		return true
	}
	ident := m.identity(msg.Network, msg.Account, msg.Nick)
	plan, err := m.PlanLink(ctx, lc.Account, ident)
	switch {
	case errors.Is(err, ErrAlreadyLinked):
		m.reply(msg, "this identity is already on that account.")
		return true
	case err != nil:
		m.reply(msg, "can't link: "+err.Error()+".")
		return true
	}
	confirmed := len(fields) >= 3 && strings.EqualFold(fields[2], "confirm")
	if len(plan.Retire) > 0 && !confirmed {
		m.reply(msg, fmt.Sprintf("linking retires %s. If that's fine: !link %s confirm", describeRetire(plan), code))
		return true
	}
	// Claim the code before linking, so two DMs can't both use it.
	if n, err := m.store.Incr(ctx, codeUsedKey(code), 1); err != nil || n != 1 {
		m.reply(msg, "that code has expired or been used. Get a new one on the web.")
		return true
	}
	if err := m.Link(ctx, plan); err != nil {
		m.reply(msg, "can't link: "+err.Error()+".")
		return true
	}
	m.reply(msg, "linked this identity to "+m.Display(ctx, plan.Survivor)+". You're one player across networks now.")
	return true
}

// describeRetire names the heroes a plan retires: "your hero in main (level 4)".
func describeRetire(p LinkPlan) string {
	worlds := make([]string, 0, len(p.Retire))
	for w := range p.Retire {
		worlds = append(worlds, w)
	}
	slices.Sort(worlds)
	parts := make([]string, 0, len(worlds))
	for _, w := range worlds {
		parts = append(parts, fmt.Sprintf("%s (level %d)", w, p.Retire[w]))
	}
	who := "the hero"
	if len(parts) > 1 {
		who = "the heroes"
	}
	return who + " in " + strings.Join(parts, ", ")
}
