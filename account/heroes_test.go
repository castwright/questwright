package account

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// inTime fails the test if do is still going after a few seconds.
func inTime(t *testing.T, what string, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); do() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s is still waiting", what)
	}
}

// Heroes are read from every world, which can take a while. Nobody else's
// sign-in should have to wait for it.
func TestReadingHeroesHoldsUpNobody(t *testing.T) {
	m, _, h := newPlatformMgr()
	acct := signIn(t, m, tw)
	reads := 0
	h.reading = func() {
		reads++
		inTime(t, "a sign-in", func() { _, _ = m.SignIn(context.Background(), yt, "y") })
	}
	link(t, m, acct, dc)
	if reads < 4 {
		t.Errorf("read heroes %d times; want both sides, to plan and again to link", reads)
	}
}

// The heroes were read before the lock, so they may be out of date by the time
// it's held.
func TestLinkNoticesAChangeWhileItReadsHeroes(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*testing.T, *Manager){
		"discord linked elsewhere": func(t *testing.T, m *Manager) { link(t, m, signIn(t, m, yt), dc) },
		// Everybody is where they were, but discord's hero has retired.
		"and left again": func(t *testing.T, m *Manager) {
			link(t, m, signIn(t, m, yt), dc)
			say(m, dc, "!unlink")
		},
		"the account merged away": func(t *testing.T, m *Manager) { link(t, m, signIn(t, m, yt), tw) },
	} {
		t.Run(name, func(t *testing.T) {
			m, _, h := newPlatformMgr()
			h.levels[yt] = map[string]int64{"main": 9}
			p, err := m.PlanLink(ctx, signIn(t, m, tw), dc)
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			h.reading = func() {
				if reads++; reads == 2 { // discord's side, the last one
					h.reading = nil
					change(t, m)
				}
			}
			err = m.Link(ctx, p)
			if !errors.Is(err, ErrStalePlan) && !errors.Is(err, ErrLinkedElsewhere) {
				t.Errorf("err = %v; want it refused", err)
			}
			if resolve(m, tw) == resolve(m, dc) {
				t.Error("linked all the same")
			}
		})
	}
}

func TestLinkIsntDoneUntilTheHeroesRetire(t *testing.T) {
	ctx := context.Background()
	m, _, h := newPlatformMgr()
	h.levels[tw], h.levels[dc] = map[string]int64{"main": 9}, map[string]int64{"main": 2}
	p, err := m.PlanLink(ctx, signIn(t, m, tw), dc)
	if err != nil {
		t.Fatal(err)
	}
	h.retire = func() error { return errDown }
	if err := m.Link(ctx, p); !errors.Is(err, errDown) {
		t.Errorf("err = %v; want to hear that the hero didn't retire", err)
	}
	if _, err := m.SignIn(ctx, yt, "y"); !errors.Is(err, errDown) {
		t.Errorf("err = %v; want nothing to change until the link is finished", err)
	}
	h.retire = nil
	signIn(t, m, yt)
	if len(h.retired) != 1 || h.retired[0] != dc || resolve(m, dc) != tw {
		t.Errorf("retired %v, discord on %q; want the link finished", h.retired, resolve(m, dc))
	}
}

func TestAPanicDoesntKeepLinksLocked(t *testing.T) {
	ctx := context.Background()
	m, _, h := newPlatformMgr()
	h.levels[tw], h.levels[dc] = map[string]int64{"main": 9}, map[string]int64{"main": 2}
	p, err := m.PlanLink(ctx, signIn(t, m, tw), dc)
	if err != nil {
		t.Fatal(err)
	}
	h.retire = func() error { panic("boom") }
	inTime(t, "the link", func() {
		defer func() { _ = recover() }()
		_ = m.Link(ctx, p)
	})
	inTime(t, "finishing it", func() {
		defer func() { _ = recover() }()
		_, _ = m.SignIn(ctx, yt, "y")
	})
	h.retire = nil
	inTime(t, "the next sign-in", func() { _, err = m.SignIn(ctx, yt, "y") })
	if err != nil || resolve(m, dc) != tw {
		t.Errorf("err = %v, discord on %q; want the link finished", err, resolve(m, dc))
	}
}

// Twitch starts an account and leaves it to Discord. It's Discord's from then
// on, wherever Discord goes in between, and never Twitch's again.
func TestWhoeverStayedKeepsTheHero(t *testing.T) {
	for name, away := range map[string]func(*testing.T, *Manager, *fakeHeroes){
		"merged into a stronger one": func(t *testing.T, m *Manager, h *fakeHeroes) {
			h.levels[yt] = map[string]int64{"main": 9}
			link(t, m, tw, yt)
		},
		"joined by somebody, then merged": func(t *testing.T, m *Manager, h *fakeHeroes) {
			link(t, m, tw, "kick|4")
			h.levels[yt] = map[string]int64{"main": 9}
			link(t, m, tw, yt)
		},
		"merged where twitch is": func(t *testing.T, m *Manager, h *fakeHeroes) {
			h.levels[yt] = map[string]int64{"main": 9}
			link(t, m, signIn(t, m, yt), tw)
			link(t, m, yt, dc)
		},
		"moved to a password account": func(_ *testing.T, m *Manager, _ *fakeHeroes) {
			say(m, yt, "!register bob pw")
			say(m, dc, "!link bob pw")
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, h := linked(t)
			say(m, tw, "!unlink")
			away(t, m, h)
			if got := resolve(m, dc); got == tw {
				t.Fatal("discord never went anywhere")
			}
			say(m, tw, "!unlink")
			if got := resolve(m, tw); got == tw {
				t.Error("twitch is back on the hero it left")
			}
			say(m, dc, "!unlink")
			if got := signIn(t, m, dc); got != tw {
				t.Errorf("discord is on %q; want the hero it kept, %q", got, tw)
			}
			if got := signIn(t, m, tw); got != tw+"#2" {
				t.Errorf("twitch is on %q; want %q", got, tw+"#2")
			}
		})
	}
}

// Once somebody else has it, the hero that was kept is theirs, and the identity
// falls back on the one it had before.
func TestAKeptHeroCanBeLeftToo(t *testing.T) {
	m, _, _ := linked(t)
	say(m, tw, "!unlink")
	link(t, m, tw, yt)
	say(m, dc, "!unlink")
	if a, b := signIn(t, m, dc), signIn(t, m, yt); a != dc || b != tw {
		t.Errorf("discord on %q, youtube on %q; want %q and %q", a, b, dc, tw)
	}
}

// Links from before homes were kept: Twitch left the account it started, then
// signed in elsewhere, and nothing says the key isn't its own any more.
func TestAKeptHeroIsSafeFromOldUnlinks(t *testing.T) {
	m, _, h := newPlatformMgr()
	before(t, m.store, map[string]string{dc: tw, tw: yt, yt: yt},
		map[string]map[string]int64{tw: {tw: 0, dc: 1}, dc: {dc: 0}, yt: {yt: 1, tw: 1}}, map[string]string{dc: tw})
	h.levels[yt] = map[string]int64{"main": 9}
	link(t, m, yt, dc)
	say(m, tw, "!unlink")
	a := resolve(m, tw) // before discord takes it
	say(m, dc, "!unlink")
	if b := resolve(m, dc); a != tw+"#2" || b != tw {
		t.Errorf("twitch on %q, discord on %q; want %q and %q", a, b, tw+"#2", tw)
	}
}

// noReads fails the reads of keys that bad says yes to.
type noReads struct {
	store.Store
	bad func(key string) bool
}

func (s noReads) GetStr(ctx context.Context, key string) (string, error) {
	if s.bad(key) {
		return "", errDown
	}
	return s.Store.GetStr(ctx, key)
}

func (s noReads) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if s.bad(key) {
		return nil, errDown
	}
	return s.Store.HGetAll(ctx, key)
}

// Twitch's own identity is the key of the account it left, so a guess would put
// it back on the old hero.
func TestResolveDoesntGuessWhenAReadFails(t *testing.T) {
	m, _, _ := linked(t)
	good := m.store
	say(m, tw, "!unlink")
	m.store = noReads{good, func(k string) bool { return k == linkKey(tw) }}
	if got := resolve(m, tw); got != "" {
		t.Errorf("twitch is %q; want no answer", got)
	}
	// Unlinked before homes were kept, so there's no link to go by.
	_ = good.Del(context.Background(), linkKey(tw))
	for _, key := range []string{linkKey(tw), memKey(tw), homeKey(tw), keptKey(tw), mergingKey} {
		m.store = noReads{good, func(k string) bool { return k == key }}
		if got := resolve(m, tw); got != "" {
			t.Errorf("without %s, twitch is %q; want no answer", key, got)
		}
	}
	m.store = good
	if got := resolve(m, tw); got != tw+"#2" {
		t.Errorf("twitch is %q", got)
	}
}

// Heroes that can't be read aren't heroes that aren't there: the plan would keep
// the wrong one, or leave one out of the warning.
func TestLinkStopsWhenHeroesCantBeRead(t *testing.T) {
	ctx := context.Background()
	m, _, h := newPlatformMgr()
	h.levels[tw], h.levels[dc] = map[string]int64{"main": 9}, map[string]int64{"main": 2}
	acct := signIn(t, m, tw)
	h.unread = errDown
	if _, err := m.PlanLink(ctx, acct, dc); !errors.Is(err, ErrHeroesUnread) || !errors.Is(err, errDown) {
		t.Errorf("planning: %v", err)
	}
	h.unread = nil
	p, err := m.PlanLink(ctx, acct, dc)
	if err != nil {
		t.Fatal(err)
	}
	h.unread = errDown
	if err := m.Link(ctx, p); !errors.Is(err, ErrHeroesUnread) {
		t.Errorf("linking: %v", err)
	}
	if resolve(m, dc) == acct || len(h.retired) != 0 {
		t.Error("linked all the same")
	}
	h.unread = nil
	if err := m.Link(ctx, p); err != nil {
		t.Errorf("trying again: %v", err)
	}
}

// Which two accounts it's about can't be a guess either.
func TestPlanStopsWhenAccountsCantBeRead(t *testing.T) {
	ctx := context.Background()
	m, _, h := linked(t)
	h.levels[yt] = map[string]int64{"main": 9}
	link(t, m, tw, yt) // so the account from before lives on as youtube's
	say(m, "kick|4", "!register bob pw")
	good := m.store
	for _, key := range []string{mergedKey(tw), pwKey("bob")} {
		m.store = noReads{good, func(k string) bool { return k == key }}
		if p, err := m.PlanLink(ctx, tw, "kick|4"); !errors.Is(err, errDown) {
			t.Errorf("without %s: %+v, %v", key, p, err)
		}
	}
}

func TestLinkCommandSaysSomethingPlain(t *testing.T) {
	ctx := context.Background()
	reads := func(bad func(string) bool) func(*Manager, *fakeHeroes) {
		return func(m *Manager, _ *fakeHeroes) { m.store = noReads{m.store, bad} }
	}
	for name, tc := range map[string]struct {
		breaks func(*Manager, *fakeHeroes)
		says   string
	}{
		"heroes can't be read":    {func(_ *Manager, h *fakeHeroes) { h.unread = errDown }, "try again"},
		"heroes can't retire":     {func(_ *Manager, h *fakeHeroes) { h.retire = func() error { return errDown } }, "new code"},
		"the plan can't be made":  {reads(func(k string) bool { return k == linkKey(dc) }), "try again"},
		"the code can't be read":  {reads(func(k string) bool { return strings.HasPrefix(k, "acct:code:") }), "try again"},
		"the code can't be spent": {func(m *Manager, _ *fakeHeroes) { m.store = &breaksAt{Store: m.store, n: 1} }, "try again"},
	} {
		t.Run(name, func(t *testing.T) {
			m, r, h := newPlatformMgr()
			var log strings.Builder
			m.log = slog.New(slog.NewTextHandler(&log, nil))
			h.levels[tw], h.levels[dc] = map[string]int64{"main": 9}, map[string]int64{"main": 2}
			code, _, err := m.NewLinkCode(ctx, signIn(t, m, tw), tw)
			if err != nil {
				t.Fatal(err)
			}
			tc.breaks(m, h)
			say(m, dc, "!link "+code+" confirm")
			if got := r.last(); strings.Contains(got, errDown.Error()) || !strings.Contains(got, tc.says) {
				t.Errorf("said %q", got)
			}
			if !strings.Contains(log.String(), errDown.Error()) {
				t.Errorf("logged %q", log.String())
			}
		})
	}
	m, r, _ := newPlatformMgr()
	say(m, tw, "!register bob pw")
	m.store = noReads{m.store, func(k string) bool { return k == pwKey("bob") }}
	say(m, dc, "!link bob pw")
	if !strings.Contains(r.last(), "try again") {
		t.Errorf("said %q", r.last())
	}
}
