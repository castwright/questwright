package account

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

// withPassword is the account bob, with a password, Twitch and Discord on it.
func withPassword(t *testing.T) (*Manager, *recorder) {
	t.Helper()
	m, r, _ := newPlatformMgr()
	say(m, tw, "!register bob pw")
	say(m, dc, "!link bob pw")
	if ids := m.Identities(context.Background(), "bob"); !slices.Equal(ids, []string{dc, tw}) {
		t.Fatalf("bob has %v", ids)
	}
	return m, r
}

func removePassword(t *testing.T, m *Manager) {
	t.Helper()
	p, err := m.PlanRemovePassword(context.Background(), "bob", tw)
	if err == nil {
		err = m.RemovePassword(context.Background(), p)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestRemovingAPassword(t *testing.T) {
	ctx := context.Background()
	m, r := withPassword(t)
	if !m.HasPassword(ctx, "bob") {
		t.Fatal("no password to begin with")
	}
	say(m, dc, "!unlink")
	say(m, dc, "!link bob pw")
	if resolve(m, dc) != "bob" {
		t.Fatal("the password should be a way back in to begin with")
	}
	say(m, dc, "!unlink")
	removePassword(t, m)
	if m.HasPassword(ctx, "bob") {
		t.Error("it's still there")
	}
	say(m, dc, "!link bob pw")
	if got := resolve(m, dc); got == "bob" || !strings.Contains(r.last(), "no such account") {
		t.Errorf("back on %q; the bot said %q", got, r.last())
	}
	if acct := signIn(t, m, tw); acct != "bob" {
		t.Errorf("whoever stayed signs in to %q", acct)
	}
	if _, err := m.PlanRemovePassword(ctx, "bob", tw); !errors.Is(err, ErrNoPassword) {
		t.Errorf("removing it again: %v", err)
	}
}

// The name isn't free just because the password's gone.
func TestNobodyCanRegisterAnAccountThatLostItsPassword(t *testing.T) {
	m, r := withPassword(t)
	removePassword(t, m)
	say(m, yt, "!register bob mine")
	if got := resolve(m, yt); got == "bob" || !strings.Contains(r.last(), "taken") {
		t.Errorf("a stranger is on %q; the bot said %q", got, r.last())
	}
	if m.HasPassword(context.Background(), "bob") {
		t.Error("a stranger set a password")
	}
}

func TestRemovingAPasswordRefuses(t *testing.T) {
	ctx := context.Background()
	m, _ := withPassword(t)
	signIn(t, m, yt)
	early, err := m.PlanRemovePassword(ctx, "bob", dc)
	if err != nil {
		t.Fatal(err)
	}
	say(m, dc, "!unlink")
	for name, tc := range map[string]struct {
		acct, by string
		want     error
	}{
		"unlinked":                {"bob", dc, ErrAskerLeft},
		"somebody else":           {"bob", yt, ErrAskerLeft},
		"a session with no name":  {"bob", "", ErrSignInAgain},
		"an account without one":  {yt, yt, ErrNoPassword},
		"an account nobody's got": {"nobody", tw, ErrAskerLeft},
	} {
		if _, err := m.PlanRemovePassword(ctx, tc.acct, tc.by); !errors.Is(err, tc.want) {
			t.Errorf("%s: planning says %v", name, err)
		}
		if err := m.RemovePassword(ctx, PasswordPlan{Account: tc.acct, by: tc.by}); !errors.Is(err, tc.want) {
			t.Errorf("%s: removing says %v", name, err)
		}
	}
	if err := m.RemovePassword(ctx, early); !errors.Is(err, ErrAskerLeft) {
		t.Errorf("planned before they were unlinked: %v", err)
	}
	// Somebody used the password after the page was shown, so they'd stay on unseen.
	p, err := m.PlanRemovePassword(ctx, "bob", tw)
	if err != nil {
		t.Fatal(err)
	}
	say(m, dc, "!link bob pw")
	if err := m.RemovePassword(ctx, p); !errors.Is(err, ErrStalePlan) {
		t.Errorf("with somebody new on it: %v", err)
	}
	if !m.HasPassword(ctx, "bob") {
		t.Error("it was removed")
	}
}

// onPassword calls then, once, after a password's been read.
type onPassword struct {
	store.Store
	then func()
}

func (s *onPassword) GetStr(ctx context.Context, key string) (string, error) {
	v, err := s.Store.GetStr(ctx, key)
	if then := s.then; then != nil && key == pwKey("bob") {
		s.then = nil
		then()
	}
	return v, err
}

// Checking a password is slow, and it can be removed meanwhile.
func TestPasswordRemovedWhileItsUsed(t *testing.T) {
	m, r := withPassword(t)
	say(m, dc, "!unlink")
	st := &onPassword{Store: m.store}
	m.store = st
	st.then = func() { removePassword(t, m) }
	say(m, dc, "!link bob pw")
	if st.then != nil {
		t.Fatal("it wasn't removed")
	}
	if got := resolve(m, dc); got == "bob" || !strings.Contains(r.last(), "no such account") {
		t.Errorf("back on %q; the bot said %q", got, r.last())
	}
}
