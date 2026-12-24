package account

import (
	"context"
	"errors"
	"maps"
	"testing"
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
			p, err := m.PlanLeave(ctx, acct, tc.leaver)
			if err != nil {
				t.Fatal(err)
			}
			if c.writes != 0 {
				t.Errorf("looking wrote %d times", c.writes)
			}
			if p.Home != tc.home || p.EndsSessions() != tc.ends || !maps.Equal(p.Heroes, h.levels[tc.home]) {
				t.Errorf("plan = %+v", p)
			}
			if err := m.Leave(ctx, acct, tc.leaver); err != nil {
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
	for name, tc := range map[string]struct {
		acct, ident string
		want        error
	}{
		"nobody's identity":        {tw, "kick|404", ErrNotLinked},
		"somebody else's identity": {tw, yt, ErrNotLinked},
		"from another account":     {yt, dc, ErrNotLinked},
		"the only one":             {alone, yt, ErrOnlyIdentity},
	} {
		if _, err := m.PlanLeave(ctx, tc.acct, tc.ident); !errors.Is(err, tc.want) {
			t.Errorf("%s: planning says %v", name, err)
		}
		if err := m.Leave(ctx, tc.acct, tc.ident); !errors.Is(err, tc.want) {
			t.Errorf("%s: leaving says %v", name, err)
		}
	}
	m.heroes.(*fakeHeroes).unread = errDown // so there's no telling what it goes back to
	if _, err := m.PlanLeave(ctx, tw, dc); !errors.Is(err, ErrHeroesUnread) {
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
	if err := m.Leave(ctx, acct, tw); err != nil {
		t.Fatal(err)
	}
	if got := m.Display(ctx, tw+"#2"); got != "TwitchName" {
		t.Errorf("the one it was named after is %q", got)
	}
	acct, _ = m.SignIn(ctx, yt, "TubeName")
	link(t, m, acct, dc)
	if err := m.Leave(ctx, acct, dc); err != nil {
		t.Fatal(err)
	}
	if got := m.Display(ctx, resolve(m, dc)); got == "TubeName" {
		t.Errorf("discord is %q in chat now", got)
	}
}
