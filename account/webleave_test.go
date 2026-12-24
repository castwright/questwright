package account

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

// writeCounter counts the writes that reach the store.
type writeCounter struct {
	noReads
	writes int
}

func (w *writeCounter) SetStr(ctx context.Context, key, v string) error {
	w.writes++
	return w.noReads.SetStr(ctx, key, v)
}

func (w *writeCounter) HSet(ctx context.Context, key, f string, v int64) error {
	w.writes++
	return w.noReads.HSet(ctx, key, f, v)
}

func (w *writeCounter) Del(ctx context.Context, key string) error {
	w.writes++
	return w.noReads.Del(ctx, key)
}

func (w *writeCounter) Incr(ctx context.Context, key string, n int64) (int64, error) {
	w.writes++
	return w.noReads.Incr(ctx, key, n)
}

// The plan says where the identity ends up, and leaving takes it there.
func TestLeavePlanComesTrue(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		setup  func(t *testing.T, m *Manager) (acct string)
		leaver string
		home   string
		ends   bool // its web sessions
	}{
		"back to its own hero": {func(t *testing.T, m *Manager) string {
			return link(t, m, signIn(t, m, tw), dc)
		}, dc, dc, true},
		"the account is named after it": {func(t *testing.T, m *Manager) string {
			return link(t, m, signIn(t, m, tw), dc)
		}, tw, tw + "#2", false},
		"it was left an account by the others": {func(t *testing.T, m *Manager) string {
			link(t, m, signIn(t, m, tw), dc)
			say(m, tw, "!unlink")
			return link(t, m, signIn(t, m, yt), dc)
		}, dc, tw, false},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, h := newPlatformMgr()
			h.levels[dc] = map[string]int64{"main": 1}
			h.levels[tw] = map[string]int64{"main": 5}
			h.levels[yt] = map[string]int64{"main": 9}
			acct := tc.setup(t, m)
			var left []string
			m.SetOnLeave(func(a string) { left = append(left, a) })

			c := &writeCounter{noReads: noReads{m.store, func(string) bool { return false }}}
			m.store = c
			p, err := m.PlanLeave(ctx, acct, tc.leaver, tc.leaver)
			if err != nil {
				t.Fatal(err)
			}
			if c.writes != 0 {
				t.Errorf("looking wrote %d times", c.writes)
			}
			if p.Home != tc.home || p.EndsSessions() != tc.ends || !maps.Equal(p.Heroes, h.levels[tc.home]) {
				t.Errorf("plan = %+v", p)
			}
			if err := m.Leave(ctx, p); err != nil {
				t.Fatal(err)
			}
			if got := resolve(m, tc.leaver); got != p.Home {
				t.Errorf("it's on %q; the plan said %q", got, p.Home)
			}
			if _, ok := m.SessionAccount(ctx, acct, tc.leaver); ok == tc.ends {
				t.Errorf("its session is still good: %v", ok)
			}
			if len(left) != 1 || left[0] != acct {
				t.Errorf("told about %v", left)
			}
		})
	}
}

func TestLeaveRefuses(t *testing.T) {
	ctx := context.Background()
	m, _, _ := linked(t)
	alone := signIn(t, m, yt)
	const pw = "kick|7"
	if err := m.store.SetStr(ctx, pwKey(signIn(t, m, pw)), "hash"); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		acct, by, ident string
		want            error
	}{
		"nobody's identity":                {tw, tw, "kick|404", ErrNotLinked},
		"somebody else's identity":         {tw, tw, yt, ErrNotLinked},
		"from another account":             {yt, yt, dc, ErrNotLinked},
		"the only one":                     {alone, yt, yt, ErrOnlyIdentity},
		"the only one, but for a password": {pw, pw, pw, ErrOnlyIdentity},
		"asked by somebody else":           {tw, yt, dc, ErrAskerLeft},
	} {
		if _, err := m.PlanLeave(ctx, tc.acct, tc.by, tc.ident); !errors.Is(err, tc.want) {
			t.Errorf("%s: planning says %v", name, err)
		}
		if err := m.Leave(ctx, LeavePlan{Account: tc.acct, Identity: tc.ident, by: tc.by}); !errors.Is(err, tc.want) {
			t.Errorf("%s: leaving says %v", name, err)
		}
	}
	m.heroes.(*fakeHeroes).unread = errDown // so there's no telling what it goes back to
	if _, err := m.PlanLeave(ctx, tw, tw, dc); !errors.Is(err, ErrHeroesUnread) {
		t.Errorf("with no word on its heroes, planning says %v", err)
	}
	if len(m.Identities(ctx, tw)) != 2 || len(m.Identities(ctx, yt)) != 1 {
		t.Error("something left")
	}
}

// Its new account is only called what the old one was if that was its own name:
// chat shows it, and it'd give away who else they are.
func TestLeavingKeepsNamesApart(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newPlatformMgr()
	acct, _ := m.SignIn(ctx, tw, "TwitchName")
	link(t, m, acct, dc)
	if err := leaveWeb(m, acct, tw); err != nil {
		t.Fatal(err)
	}
	if got := m.Display(ctx, tw+"#2"); got != "TwitchName" {
		t.Errorf("the one it was named after is %q", got)
	}
	acct, _ = m.SignIn(ctx, yt, "TubeName")
	link(t, m, acct, dc)
	if err := leaveWeb(m, acct, dc); err != nil {
		t.Fatal(err)
	}
	if got := m.Display(ctx, resolve(m, dc)); got == "TubeName" {
		t.Errorf("discord is %q in chat now", got)
	}
}

func leaveWeb(m *Manager, acct, ident string) error {
	p, err := m.PlanLeave(context.Background(), acct, ident, ident)
	if err == nil {
		err = m.Leave(context.Background(), p)
	}
	return err
}

// A session is looked up before the lock's taken, so whoever's asking can be
// unlinked in between. Nothing they asked for may get them back in.
func TestUnlinkedWhileAsking(t *testing.T) {
	ctx := context.Background()
	m, _, _ := linked(t)
	link(t, m, tw, "kick|7")
	webLink, err := m.PlanLinkFor(ctx, tw, dc, yt)
	if err != nil {
		t.Fatal(err)
	}
	webLeave, err := m.PlanLeave(ctx, tw, dc, "kick|7")
	if err != nil {
		t.Fatal(err)
	}
	say(m, dc, "!unlink")
	for what, err := range map[string]error{
		"a code":                      second(m.NewLinkCode(ctx, tw, dc)),
		"a code from an old session":  second(m.NewLinkCode(ctx, tw, "")),
		"planning a link":             first(m.PlanLinkFor(ctx, tw, dc, yt)),
		"planning to unlink somebody": first(m.PlanLeave(ctx, tw, dc, tw)),
		"unlinking somebody":          m.Leave(ctx, webLeave),
	} {
		if !errors.Is(err, ErrAskerLeft) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := m.Link(ctx, webLink); !errors.Is(err, ErrStalePlan) {
		t.Errorf("a link planned before: %v", err)
	}
	if ids := m.Identities(ctx, tw); len(ids) != 2 || ids[0] != "kick|7" || ids[1] != tw {
		t.Errorf("the account has %v", ids)
	}
	// Coming back doesn't bring back what was planned before.
	link(t, m, tw, dc)
	if err := m.Leave(ctx, webLeave); !errors.Is(err, ErrStalePlan) {
		t.Errorf("unlinking somebody, once back: %v", err)
	}
}

func first[A any](_ A, err error) error          { return err }
func second[A, B any](_ A, _ B, err error) error { return err }

// onRead calls then, once, right after a key is read.
type onRead struct {
	store.Store
	prefix string
	then   func()
}

func (s *onRead) hit(key string) {
	if then := s.then; then != nil && strings.HasPrefix(key, s.prefix) {
		s.then = nil
		then()
	}
}

func (s *onRead) Get(ctx context.Context, key string) (int64, error) {
	defer s.hit(key)
	return s.Store.Get(ctx, key)
}

// The same for a code that's being used right then.
func TestUnlinkedWhileACodeIsUsed(t *testing.T) {
	for name, when := range map[string]string{"checking it": codeUsedKey(""), "linking": leftKey(yt)} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			m, r, _ := linked(t)
			code, _, err := m.NewLinkCode(ctx, tw, dc)
			if err != nil {
				t.Fatal(err)
			}
			st := &onRead{Store: m.store, prefix: when}
			m.store = st
			st.then = func() { say(m, dc, "!unlink") }
			say(m, yt, "!link "+code)
			if st.then != nil {
				t.Fatal("nobody was unlinked")
			}
			if ids := m.Identities(ctx, tw); len(ids) != 1 {
				t.Errorf("the account has %v; the bot said %q", ids, r.last())
			}
		})
	}
}

// Two confirms can't unlink each other and leave nobody.
func TestLeavingNobodyBehind(t *testing.T) {
	ctx := context.Background()
	m, _, _ := linked(t)
	if err := m.store.SetStr(ctx, pwKey(tw), "hash"); err != nil {
		t.Fatal(err)
	}
	a, errA := m.PlanLeave(ctx, tw, tw, dc)
	b, errB := m.PlanLeave(ctx, tw, dc, tw)
	c, errC := m.PlanLeave(ctx, tw, tw, tw)
	if err := errors.Join(errA, errB, errC); err != nil {
		t.Fatal(err)
	}
	if err := m.Leave(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := m.Leave(ctx, b); !errors.Is(err, ErrAskerLeft) {
		t.Errorf("the other one's confirm: %v", err)
	}
	if err := m.Leave(ctx, c); !errors.Is(err, ErrOnlyIdentity) {
		t.Errorf("their own: %v", err)
	}
	if ids := m.Identities(ctx, tw); len(ids) != 1 {
		t.Errorf("the account has %v", ids)
	}
	say(m, tw, "!unlink") // the password's still a way in
	if ids := m.Identities(ctx, tw); len(ids) != 0 {
		t.Errorf("after !unlink the account has %v", ids)
	}
}
