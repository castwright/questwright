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
	// Heroes returns world → level for each world with a hero under key, or an
	// error if any world can't say. It may be slow: nothing is locked meanwhile.
	Heroes(ctx context.Context, key string) (map[string]int64, error)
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
	// ErrHeroesUnread: some world couldn't say whether there's a hero in it, so
	// there's no telling what the link would retire. Nothing has changed.
	ErrHeroesUnread = errors.New("couldn't check every world for heroes just now; try again")
	// ErrStalePlan: heroes or links changed since the plan was made.
	ErrStalePlan = errors.New("things changed since this link was planned; try again")
	// ErrAskerLeft: whoever's asking was unlinked from the account meanwhile.
	ErrAskerLeft = errors.New("you aren't on that account any more")
)

func displayKey(acct string) string { return "acct:display:" + acct }
func nameKey(ident string) string   { return "acct:name:" + ident }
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
	acct, _ = m.current(ctx, acct)
	return acct
}

// CheckCurrent is Current for callers who need to know when it couldn't tell.
func (m *Manager) CheckCurrent(ctx context.Context, acct string) (string, error) {
	return m.current(ctx, acct)
}

// current is Current, with the error when it couldn't follow a merge. The
// account is as far as it got.
func (m *Manager) current(ctx context.Context, acct string) (string, error) {
	for range 8 { // merges chain at most a few deep; bound it anyway
		next, err := m.store.GetStr(ctx, mergedKey(acct))
		if err != nil || next == "" {
			return acct, err
		}
		if ids, err := m.members(ctx, acct); err != nil || len(ids) > 0 {
			return acct, err
		}
		acct = next
	}
	return acct, nil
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

// NameIdentity remembers what a platform calls whoever ident belongs to. It's only
// for showing: names aren't unique, and they change.
func (m *Manager) NameIdentity(ctx context.Context, ident, name string) error {
	if name == "" {
		return nil
	}
	return m.store.SetStr(ctx, nameKey(ident), name)
}

// IdentityName is the name ident last signed in with, or "".
func (m *Manager) IdentityName(ctx context.Context, ident string) string {
	name, _ := m.store.GetStr(ctx, nameKey(ident))
	return name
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
	ids, _ := m.CheckIdentities(ctx, acct)
	return ids
}

// CheckIdentities is Identities for callers who need to tell an account with none
// from one that couldn't be looked up.
func (m *Manager) CheckIdentities(ctx context.Context, acct string) ([]string, error) {
	return m.members(ctx, acct)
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
	// Left is how many had left Account when this was planned. Once another has,
	// it may have been whoever asked, so the plan's no good.
	Left int64
}

// PlanLink works out what linking ident to acct does, without linking
// anything. It takes the caller's word that whoever's asking may: for a web
// session, that's PlanLinkFor.
func (m *Manager) PlanLink(ctx context.Context, acct, ident string) (LinkPlan, error) {
	return m.planLink(ctx, acct, ident, func(string) (string, error) { return acct, nil })
}

// PlanLinkFor is PlanLink for a web session on acct. by is the identity that
// signed in, or "" if the session doesn't say.
func (m *Manager) PlanLinkFor(ctx context.Context, acct, by, ident string) (LinkPlan, error) {
	return m.planLink(ctx, acct, ident, func(acct string) (string, error) { return m.asker(ctx, acct, by) })
}

// planLink asks who for the account to link to, with changing held.
func (m *Manager) planLink(ctx context.Context, acct, ident string, who func(acct string) (string, error)) (LinkPlan, error) {
	acct, other, left, err := m.lockedSides(ctx, acct, ident, who)
	if err != nil {
		return LinkPlan{}, err
	}
	mine, err := m.heroesOf(ctx, acct)
	if err != nil {
		return LinkPlan{}, err
	}
	theirs, err := m.heroesOf(ctx, other)
	if err != nil {
		return LinkPlan{}, err
	}
	p := decide(acct, ident, other, mine, theirs)
	p.Left = left
	return p, nil
}

func (m *Manager) lockedSides(ctx context.Context, acct, ident string, who func(acct string) (string, error)) (now, other string, left int64, err error) {
	done, err := m.begin(ctx)
	if err != nil {
		return "", "", 0, err
	}
	defer done()
	if acct, err = who(acct); err != nil {
		return "", "", 0, err
	}
	if now, other, err = m.sides(ctx, acct, ident); err != nil {
		return "", "", 0, err
	}
	left, err = m.store.Get(ctx, leftKey(now))
	return now, other, left, err
}

// asker is the account a web session on acct is for by now, or ErrAskerLeft if
// it's for another one, or none. The caller holds changing: checked any earlier,
// they could be unlinked before what they asked for happens.
func (m *Manager) asker(ctx context.Context, acct, by string) (string, error) {
	now, ok, err := m.CheckSession(ctx, acct, by)
	if err != nil {
		return "", err
	}
	if acct, err = m.current(ctx, acct); err != nil {
		return "", err
	}
	if !ok || now != acct {
		return "", ErrAskerLeft
	}
	return now, nil
}

// sides is the two keys that linking ident to acct would merge: where acct is
// now, and what ident plays under. The caller holds changing.
func (m *Manager) sides(ctx context.Context, acct, ident string) (now, other string, err error) {
	if acct, err = m.current(ctx, acct); err != nil {
		return "", "", err
	}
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
		if h, err := m.store.GetStr(ctx, pwKey(other)); err != nil {
			return "", "", err
		} else if h != "" {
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

func (m *Manager) heroesOf(ctx context.Context, key string) (map[string]int64, error) {
	m.mu.RLock()
	h := m.heroes
	m.mu.RUnlock()
	if h == nil {
		return nil, nil
	}
	levels, err := h.Heroes(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHeroesUnread, err)
	}
	return levels, nil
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
	if acct != p.Account || now != other || mine.left != p.Left {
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
	heroes, err := m.heroesOf(ctx, key)
	return side{key: key, left: left, heroes: heroes}, err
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

// NewLinkCode makes a one-time code that links whoever DMs !link <code> to acct,
// for a web session on it. by is the identity that signed in, or "" if the
// session doesn't say.
func (m *Manager) NewLinkCode(ctx context.Context, acct, by string) (string, time.Time, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	code := string(b)
	done, err := m.begin(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	defer done()
	if acct, err = m.asker(ctx, acct, by); err != nil {
		return "", time.Time{}, err
	}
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
	const unsure = "couldn't check that code just now, try again."
	blob, err := m.store.GetStr(ctx, codeKey(code))
	if err != nil {
		m.log.Error("can't read a link code", "err", err)
		m.reply(msg, unsure)
		return true
	}
	if blob == "" {
		return false
	}
	var lc linkCode
	if json.Unmarshal([]byte(blob), &lc) != nil {
		return false
	}
	// Whoever made it may have left the account since.
	left, err := m.store.Get(ctx, leftKey(lc.Account))
	used, usedErr := m.store.Get(ctx, codeUsedKey(code))
	if err := errors.Join(err, usedErr); err != nil {
		m.log.Error("can't tell if a link code is still good", "err", err)
		m.reply(msg, unsure)
		return true
	}
	const dead = "that code has expired or been used. Get a new one on the web."
	if used > 0 || m.now().After(lc.Expires) || left != lc.Left {
		m.reply(msg, dead)
		return true
	}
	ident := m.identity(msg.Network, msg.Account, msg.Nick)
	plan, err := m.PlanLink(ctx, lc.Account, ident)
	switch {
	case errors.Is(err, ErrAlreadyLinked):
		m.reply(msg, "this identity is already on that account.")
		return true
	case err != nil:
		m.reply(msg, "can't link: "+m.problem(ident, err)+".")
		return true
	case plan.Account != lc.Account || plan.Left != lc.Left: // they left just now. Link sees to it from here
		m.reply(msg, dead)
		return true
	}
	confirmed := len(fields) >= 3 && strings.EqualFold(fields[2], "confirm")
	if len(plan.Retire) > 0 && !confirmed {
		m.reply(msg, fmt.Sprintf("linking retires %s. If that's fine: !link %s confirm", describeRetire(plan), code))
		return true
	}
	// Claim the code before linking, so two DMs can't both use it.
	if n, err := m.store.Incr(ctx, codeUsedKey(code), 1); err != nil {
		m.log.Error("can't mark a link code as used", "err", err)
		m.reply(msg, unsure)
		return true
	} else if n != 1 {
		m.reply(msg, dead)
		return true
	}
	if err := m.Link(ctx, plan); err != nil {
		m.reply(msg, "can't link: "+m.problem(ident, err)+". You'll need a new code from the web.")
		return true
	}
	m.reply(msg, "linked this identity to "+m.Display(ctx, plan.Survivor)+". You're one player across networks now.")
	return true
}

// problem is why ident couldn't be linked, for them to read. What the store said
// goes to the log.
func (m *Manager) problem(ident string, err error) string {
	for _, known := range []error{ErrLinkedElsewhere, ErrAlreadyLinked, ErrStalePlan} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	m.log.Error("link failed", "identity", ident, "err", err)
	if errors.Is(err, ErrHeroesUnread) {
		return ErrHeroesUnread.Error()
	}
	return "something broke on our side; try again"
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
