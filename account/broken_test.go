package account

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

var errDown = errors.New("store down")

// breaksAt fails one write: the nth, counting from 1.
type breaksAt struct {
	store.Store
	n int
}

func (s *breaksAt) down() bool { s.n--; return s.n == 0 }

func (s *breaksAt) SetStr(ctx context.Context, key, value string) error {
	if s.down() {
		return errDown
	}
	return s.Store.SetStr(ctx, key, value)
}

func (s *breaksAt) HSet(ctx context.Context, key, field string, value int64) error {
	if s.down() {
		return errDown
	}
	return s.Store.HSet(ctx, key, field, value)
}

func (s *breaksAt) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	if s.down() {
		return 0, errDown
	}
	return s.Store.Incr(ctx, key, delta)
}

func (s *breaksAt) Del(ctx context.Context, key string) error {
	if s.down() {
		return errDown
	}
	return s.Store.Del(ctx, key)
}

// state is who's where, and what became of the heroes and the old keys.
func state(m *Manager, h *fakeHeroes, keys ...string) string {
	ctx := context.Background()
	var b strings.Builder
	for _, id := range []string{tw, dc, yt} {
		fmt.Fprintf(&b, "%s on %s\n", id, resolve(m, id))
	}
	for _, k := range keys {
		fmt.Fprintf(&b, "%s: %v, now %s, called %q\n", k, m.Identities(ctx, k), m.Current(ctx, k), m.Display(ctx, k))
	}
	retired := slices.Clone(h.retired)
	slices.Sort(retired)
	fmt.Fprintf(&b, "retired %v", slices.Compact(retired))
	return b.String()
}

// everyWrite runs do with its first write failing, then its second, and so on.
// Whatever broke, doing it again has to end where it would have the first time.
func everyWrite(t *testing.T, setup func() (*Manager, *fakeHeroes), do func(*Manager) error, keys ...string) {
	t.Helper()
	m, h := setup()
	if err := do(m); err != nil {
		t.Fatal(err)
	}
	want := state(m, h, keys...)
	for n := 1; ; n++ {
		m, h := setup()
		good := m.store
		broken := &breaksAt{Store: good, n: n}
		m.store = broken
		_ = do(m)
		m.store = good
		if broken.n > 0 {
			if n < 3 {
				t.Fatalf("only %d writes?", n-1)
			}
			return // it never got as far as an nth write
		}
		if err := do(m); err != nil && !errors.Is(err, ErrAlreadyLinked) {
			t.Errorf("write %d failed, and trying again says %v", n, err)
		}
		if got := state(m, h, keys...); got != want {
			t.Errorf("write %d failed, then it was tried again:\n%s\nwant:\n%s", n, got, want)
		}
	}
}

func TestLinkThatBreaksOffIsFinished(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		levels map[string]int64
		signed bool // youtube has an account already
	}{
		"the account wins":              {levels: map[string]int64{tw: 9, yt: 2}},
		"the account wins, signed in":   {levels: map[string]int64{tw: 9, yt: 2}, signed: true},
		"the identity wins":             {levels: map[string]int64{tw: 2, yt: 9}},
		"the identity wins, signed in":  {levels: map[string]int64{tw: 2, yt: 9}, signed: true},
		"nothing to retire":             {},
		"nothing to retire, identity's": {levels: map[string]int64{yt: 9}},
	} {
		t.Run(name, func(t *testing.T) {
			everyWrite(t, func() (*Manager, *fakeHeroes) {
				m, _, h := linked(t) // twitch and discord
				if tc.signed {
					signIn(t, m, yt)
				}
				for key, lvl := range tc.levels {
					h.levels[key] = map[string]int64{"main": lvl}
				}
				return m, h
			}, func(m *Manager) error {
				acct, ok := m.SessionAccount(ctx, tw, dc) // discord's browser asks
				if !ok {
					t.Fatal("signed out")
				}
				p, err := m.PlanLink(ctx, acct, yt)
				if err != nil {
					return err
				}
				return m.Link(ctx, p)
			}, tw, dc, yt)
		})
	}
}

// Nobody has to try the same thing again: whatever comes next finishes it.
func TestAnyChangeFinishesABrokenLink(t *testing.T) {
	ctx := context.Background()
	m, _, h := linked(t)
	h.levels[tw], h.levels[yt] = map[string]int64{"main": 2}, map[string]int64{"main": 9}
	var told []string
	m.SetOnLeave(func(acct string) { told = append(told, acct) })
	p, err := m.PlanLink(ctx, tw, yt)
	if err != nil {
		t.Fatal(err)
	}
	good := m.store
	m.store = &breaksAt{Store: good, n: 5} // the first of the three has moved
	if err := m.Link(ctx, p); !errors.Is(err, errDown) {
		t.Fatalf("err = %v", err)
	}
	m.store = good
	signIn(t, m, "kick|4")
	for _, id := range []string{tw, dc, yt} {
		if got := resolve(m, id); got != yt {
			t.Errorf("%s is on %q; want %q", id, got, yt)
		}
	}
	if strings.Join(h.retired, ",") != tw || strings.Join(told, ",") != tw {
		t.Errorf("retired %v and told %v; want %s both times", h.retired, told, tw)
	}
}

func TestUnreadableHalfLinkDoesntStopTheRest(t *testing.T) {
	m, _, _ := newPlatformMgr()
	_ = m.store.SetStr(context.Background(), mergingKey, "{")
	if got := signIn(t, m, tw); got != tw {
		t.Errorf("signed in to %q", got)
	}
}

func TestUnlinkThatBreaksOffCanBeRetried(t *testing.T) {
	for _, leaver := range []string{tw, dc} {
		everyWrite(t, func() (*Manager, *fakeHeroes) {
			m, _, h := linked(t)
			return m, h
		}, func(m *Manager) error {
			say(m, leaver, "!unlink")
			return nil
		}, tw, dc, tw+"#2")
	}
}

func TestSignInThatBreaksOffCanBeRetried(t *testing.T) {
	everyWrite(t, func() (*Manager, *fakeHeroes) {
		m, _, h := newPlatformMgr()
		return m, h
	}, func(m *Manager) error {
		_, err := m.SignIn(context.Background(), tw, "Bob")
		return err
	}, tw)
}

// A sign-in that failed half way used to leave the account without its own
// identity on the list. Someone could then absorb it as if it were all Discord's.
func TestSignInPutsAMissingIdentityBackOnTheList(t *testing.T) {
	m, _, _ := linked(t)
	ctx := context.Background()
	_ = m.store.HSet(ctx, memKey(tw), tw, 0)
	signIn(t, m, tw)
	if ids := m.Identities(ctx, tw); len(ids) != 2 {
		t.Errorf("the account has %v; want both", ids)
	}
	if _, err := m.PlanLink(ctx, signIn(t, m, yt), dc); !errors.Is(err, ErrLinkedElsewhere) {
		t.Errorf("err = %v; want ErrLinkedElsewhere", err)
	}
}
