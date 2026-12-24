package account

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

const (
	tw = "twitch|1"
	dc = "discord|2"
	yt = "youtube|3"
)

// where puts an identity's DMs, and its chat, on a network.
func where(ident string) (network, id string) {
	platform, id, _ := strings.Cut(ident, "|")
	return map[string]string{"twitch": "twitch-main", "discord": "disc", "youtube": "yt", "kick": "kk", "libera": "libera"}[platform], id
}

func say(m *Manager, ident, text string) {
	network, id := where(ident)
	m.Handle(dm(network, id, "nick"+id, text))
}

func resolve(m *Manager, ident string) string {
	network, id := where(ident)
	return m.Resolve(network, id, "nick"+id)
}

func signIn(t *testing.T, m *Manager, ident string) string {
	t.Helper()
	acct, err := m.SignIn(context.Background(), ident, "Name")
	if err != nil {
		t.Fatal(err)
	}
	if cur := m.Current(context.Background(), acct); cur != acct {
		t.Fatalf("%s signs in to %q, but that's now %q", ident, acct, cur)
	}
	if got := resolve(m, ident); got != acct {
		t.Fatalf("%s is %q on the web and %q in chat", ident, acct, got)
	}
	return acct
}

func link(t *testing.T, m *Manager, acct, ident string) string {
	t.Helper()
	p, err := m.PlanLink(context.Background(), acct, ident)
	if err == nil {
		err = m.Link(context.Background(), p)
	}
	if err != nil {
		t.Fatalf("link %s to %s: %v", ident, acct, err)
	}
	return p.Survivor
}

// linked is a Twitch account with Discord linked to it.
func linked(t *testing.T) (*Manager, *recorder, *fakeHeroes) {
	t.Helper()
	m, r, h := newPlatformMgr()
	if got := link(t, m, signIn(t, m, tw), dc); got != tw {
		t.Fatalf("survivor = %q", got)
	}
	return m, r, h
}

func TestUnlinkedIdentityCantReachTheAccount(t *testing.T) {
	for _, tc := range []struct{ leaver, stayer, home string }{
		{dc, tw, dc},        // the merged-away side plays as itself again
		{tw, dc, tw + "#2"}, // the account keeps the key, so its first identity gets a new one
	} {
		m, _, _ := linked(t)
		say(m, tc.leaver, "!unlink")
		if got := resolve(m, tc.leaver); got != tc.home {
			t.Errorf("%s is %q in chat; want %q", tc.leaver, got, tc.home)
		}
		if got := signIn(t, m, tc.leaver); got != tc.home {
			t.Errorf("%s signs in to %q; want %q", tc.leaver, got, tc.home)
		}
		if got := signIn(t, m, tc.stayer); got != tw {
			t.Errorf("%s stayed, but is on %q", tc.stayer, got)
		}
		if ids := m.Identities(context.Background(), tw); len(ids) != 1 || ids[0] != tc.stayer {
			t.Errorf("after %s left, the account has %v", tc.leaver, ids)
		}
	}
}

func TestSessionsFollowTheIdentityThatSignedIn(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		leaver, stayer string
		now            string // where the leaver's session is, "" when it's over
	}{{dc, tw, ""}, {tw, dc, tw + "#2"}} {
		m, _, _ := linked(t)
		if _, ok := m.SessionAccount(ctx, tw, ""); !ok {
			t.Error("a session from before identities were kept should last while nobody has left")
		}
		say(m, tc.leaver, "!unlink")
		if got, ok := m.SessionAccount(ctx, tw, tc.leaver); got != tc.now || ok != (tc.now != "") {
			t.Errorf("the session of %s is on %q, %v; want %q", tc.leaver, got, ok, tc.now)
		}
		if got, ok := m.SessionAccount(ctx, tw, tc.stayer); got != tw || !ok {
			t.Errorf("the session of %s is on %q, %v; want it to carry on", tc.stayer, got, ok)
		}
		for _, acct := range []string{tw, dc} {
			if got, ok := m.SessionAccount(ctx, acct, ""); ok {
				t.Errorf("an old session on %s could be anyone's, but still opens %q", acct, got)
			}
		}
	}
}

func TestUnlinkingTheLastIdentity(t *testing.T) {
	m, r, _ := newPlatformMgr()
	signIn(t, m, tw)
	say(m, tw, "!unlink")
	if !r.has("only identity") || signIn(t, m, tw) != tw {
		t.Errorf("the only identity should stay put; said %q", r.last())
	}

	// The one who stays is the only one now, on a key that isn't theirs.
	m, r, _ = linked(t)
	say(m, tw, "!unlink")
	say(m, dc, "!unlink")
	if !r.has("only identity") || signIn(t, m, dc) != tw {
		t.Errorf("the last one would lose the hero; said %q", r.last())
	}

	// A password gets you back in, so there's something to leave.
	m, _, _ = newPlatformMgr()
	say(m, tw, "!register bob pw")
	say(m, tw, "!unlink")
	if got := signIn(t, m, tw); got != tw {
		t.Errorf("after leaving bob, on %q", got)
	}
	say(m, tw, "!link bob pw")
	if got := resolve(m, tw); got != "bob" {
		t.Errorf("the password no longer works: on %q", got)
	}
}

// Link and unlink over and over, both ways round and with either side winning.
func TestRelinkingNeverLoops(t *testing.T) {
	ctx := context.Background()
	for _, first := range []string{tw, dc} {
		for _, strongest := range []string{tw, dc} {
			m, _, h := linked(t)
			asks, leaves := first, dc
			for round := range 6 {
				say(m, leaves, "!unlink")
				a, b := signIn(t, m, tw), signIn(t, m, dc)
				if a == b {
					t.Fatalf("round %d: %s left, but both are on %q", round, leaves, a)
				}
				keys := map[string]string{tw: a, dc: b}
				h.levels = map[string]map[string]int64{keys[strongest]: {"main": 9}}
				other := map[string]string{tw: dc, dc: tw}[asks]
				got := link(t, m, keys[asks], other)
				if got != keys[strongest] {
					t.Fatalf("round %d: survivor %q; want %q", round, got, keys[strongest])
				}
				if x, y := signIn(t, m, tw), signIn(t, m, dc); x != got || y != got {
					t.Fatalf("round %d: on %q and %q; want both on %q", round, x, y, got)
				}
				for _, old := range keys {
					if cur := m.Current(ctx, old); cur != got {
						t.Fatalf("round %d: %q leads to %q; want %q", round, old, cur, got)
					}
				}
				asks, leaves = other, map[string]string{tw: dc, dc: tw}[leaves]
			}
		}
	}
}

// Leaving again brings back the hero you had on your own, not another new one.
func TestAFreshHomeIsKept(t *testing.T) {
	m, _, h := linked(t)
	say(m, tw, "!unlink")
	home := resolve(m, tw)
	h.levels[tw] = map[string]int64{"main": 9}
	h.levels[home] = map[string]int64{"main": 3}
	link(t, m, signIn(t, m, dc), tw)
	if strings.Join(h.retired, ",") != home {
		t.Fatalf("retired %v; want %s", h.retired, home)
	}
	say(m, tw, "!unlink")
	if got := signIn(t, m, tw); got != home {
		t.Errorf("home is %q; want %q again", got, home)
	}
	if got := signIn(t, m, dc); got != tw {
		t.Errorf("discord is on %q; want to have kept %q", got, tw)
	}
}

func TestMovingToAPasswordAccountLeavesTheOldOne(t *testing.T) {
	m, _, _ := linked(t)
	say(m, yt, "!register bob pw")
	say(m, tw, "!link bob pw")
	if ids := m.Identities(context.Background(), tw); len(ids) != 1 || ids[0] != dc {
		t.Errorf("the old account has %v; want just discord", ids)
	}
	say(m, tw, "!unlink")
	if a, b := signIn(t, m, tw), signIn(t, m, dc); a == b || b != tw {
		t.Errorf("twitch on %q, discord on %q; want discord alone on %q", a, b, tw)
	}
}

func TestLinkCodeDiesWhenSomeoneLeaves(t *testing.T) {
	m, r, _ := linked(t)
	code, _, err := m.NewLinkCode(context.Background(), tw, tw)
	if err != nil {
		t.Fatal(err)
	}
	say(m, dc, "!unlink")
	say(m, dc, "!link "+code)
	if got := resolve(m, dc); got == tw || !strings.Contains(r.last(), "expired") {
		t.Errorf("a code from before the unlink still works: on %q, said %q", got, r.last())
	}
}

// The code was for the account before it was merged away. Someone who left the
// survivor since can't use it either.
func TestLinkCodeDiesWithAMerge(t *testing.T) {
	m, r, h := linked(t)
	code, _, err := m.NewLinkCode(context.Background(), tw, tw)
	if err != nil {
		t.Fatal(err)
	}
	h.levels[yt] = map[string]int64{"main": 9}
	link(t, m, tw, yt)
	say(m, dc, "!unlink")
	say(m, dc, "!link "+code+" confirm")
	if got := resolve(m, dc); got == resolve(m, yt) || !strings.Contains(r.last(), "expired") {
		t.Errorf("back on %q, said %q", got, r.last())
	}
}

func TestAPasswordDoesntFollowAMerge(t *testing.T) {
	m, r, h := newPlatformMgr()
	say(m, tw, "!register bob pw")
	h.levels[yt] = map[string]int64{"main": 9}
	if got := link(t, m, "bob", yt); got != yt {
		t.Fatalf("survivor = %q", got)
	}
	say(m, tw, "!unlink")
	say(m, tw, "!link bob pw")
	if got := resolve(m, tw); got != tw || !strings.Contains(r.last(), "on the web") {
		t.Errorf("on %q, said %q", got, r.last())
	}

	// The other way round, bob is the account that lives on.
	m, _, h = newPlatformMgr()
	say(m, tw, "!register bob pw")
	h.levels["bob"] = map[string]int64{"main": 9}
	link(t, m, "bob", yt)
	say(m, tw, "!unlink")
	say(m, tw, "!link bob pw")
	if a, b := resolve(m, tw), resolve(m, yt); a != "bob" || b != "bob" {
		t.Errorf("on %q and %q; want both on bob", a, b)
	}
}

func TestLeavingIsAnnounced(t *testing.T) {
	m, _, _ := linked(t)
	var left []string
	m.SetOnLeave(func(acct string) {
		if resolve(m, dc) == acct { // also: it's safe to call back in
			t.Error("told before they'd left")
		}
		left = append(left, acct)
	})
	say(m, dc, "!unlink")
	say(m, dc, "!unlink") // nothing to leave now
	if strings.Join(left, ",") != tw {
		t.Errorf("left %v; want %s once", left, tw)
	}
}

// before writes links the way they were stored before homes were kept.
func before(t *testing.T, st store.Store, links map[string]string, members map[string]map[string]int64, merged map[string]string) {
	t.Helper()
	ctx := context.Background()
	for id, acct := range links {
		_ = st.SetStr(ctx, linkKey(id), acct)
	}
	for acct, ids := range members {
		for id, v := range ids {
			_ = st.HSet(ctx, memKey(acct), id, v)
		}
	}
	for from, to := range merged {
		_ = st.SetStr(ctx, mergedKey(from), to)
	}
}

func TestUnlinksAlreadyInTheStore(t *testing.T) {
	for name, tc := range map[string]struct {
		links      map[string]string
		members    map[string]map[string]int64
		merged     map[string]string
		twAt, dcAt string
	}{
		"the merged side left": {
			links:   map[string]string{tw: tw},
			members: map[string]map[string]int64{tw: {tw: 1, dc: 0}, dc: {dc: 0}},
			merged:  map[string]string{dc: tw},
			twAt:    tw, dcAt: dc,
		},
		"and signed in again": {
			links:   map[string]string{tw: tw, dc: dc},
			members: map[string]map[string]int64{tw: {tw: 1, dc: 0}, dc: {dc: 1}},
			merged:  map[string]string{dc: tw},
			twAt:    tw, dcAt: dc,
		},
		"the account's first identity left": {
			links:   map[string]string{dc: tw},
			members: map[string]map[string]int64{tw: {tw: 0, dc: 1}, dc: {dc: 0}},
			merged:  map[string]string{dc: tw},
			twAt:    tw + "#2", dcAt: tw,
		},
		"and the account was merged away after": {
			links:   map[string]string{dc: yt, yt: yt},
			members: map[string]map[string]int64{tw: {tw: 0, dc: 0}, dc: {dc: 0}, yt: {yt: 1, dc: 1}},
			merged:  map[string]string{dc: tw, tw: yt},
			twAt:    tw + "#2", dcAt: yt,
		},
	} {
		for _, chatFirst := range []bool{true, false} {
			m, _, _ := newPlatformMgr()
			before(t, m.store, tc.links, tc.members, tc.merged)
			if chatFirst {
				if got := resolve(m, tw); got != tc.twAt {
					t.Errorf("%s: twitch is %q in chat; want %q", name, got, tc.twAt)
				}
			}
			if a, b := signIn(t, m, tw), signIn(t, m, dc); a != tc.twAt || b != tc.dcAt {
				t.Errorf("%s: twitch on %q, discord on %q; want %q and %q", name, a, b, tc.twAt, tc.dcAt)
			}
		}
	}
}

// Relinking after an old unlink used to leave the two merged into each other.
func TestOldMergeRecordsDontLoop(t *testing.T) {
	m, _, h := newPlatformMgr()
	ctx := context.Background()
	before(t, m.store, map[string]string{tw: tw},
		map[string]map[string]int64{tw: {tw: 1, dc: 0}, dc: {dc: 0}}, map[string]string{dc: tw})
	h.levels[dc] = map[string]int64{"main": 9}
	if got := link(t, m, tw, dc); got != dc {
		t.Fatalf("survivor = %q", got)
	}
	for _, key := range []string{tw, dc} {
		if got := m.Current(ctx, key); got != dc {
			t.Errorf("Current(%s) = %q; want %s", key, got, dc)
		}
	}
	if _, err := m.PlanLink(ctx, tw, dc); !errors.Is(err, ErrAlreadyLinked) {
		t.Errorf("linking again: %v", err)
	}
}

// failing can't write strings.
type failing struct{ store.Store }

func (failing) SetStr(context.Context, string, string) error { return errors.New("down") }

func TestUnlinkThatFailsSaysSo(t *testing.T) {
	m, r, _ := linked(t)
	good := m.store
	m.store = failing{good}
	say(m, tw, "!unlink") // needs a fresh home, which can't be kept
	if !strings.Contains(r.last(), "try again") {
		t.Errorf("said %q", r.last())
	}
	m.store = good
	say(m, tw, "!unlink")
	if a, b := signIn(t, m, tw), signIn(t, m, dc); a == b || b != tw {
		t.Errorf("after trying again: twitch on %q, discord on %q", a, b)
	}
}
