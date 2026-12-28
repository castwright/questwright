package account

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

// blip fails the read of key after skipping some.
type blip struct {
	store.Store
	key  string
	skip int
}

func (s *blip) GetStr(ctx context.Context, key string) (string, error) {
	if s.key != "" && key == s.key {
		if s.skip--; s.skip < 0 {
			s.key = ""
			return "", errors.New("the store blinked")
		}
	}
	return s.Store.GetStr(ctx, key)
}

// Someone on an account can't register another, and isn't told they're on none, when
// the store can't say.
func TestAFailedReadIsntUnlinked(t *testing.T) {
	for _, cmd := range []string{"!register other pw", "!whoami"} {
		m, r := newMgr()
		m.Handle(dm("libera", "", "bob", "!register family pw"))
		m.store = &blip{Store: m.store, key: linkKey("libera|bob")}
		m.Handle(dm("libera", "", "bob", cmd))
		if on := m.Resolve("libera", "", "bob"); on != "family" || !strings.Contains(r.last(), "try again") {
			t.Errorf("%s: bob's on %q now, told %q", cmd, on, r.last())
		}
	}
}

// They may have been linked while the password was hashed.
func TestRegisterChecksAgain(t *testing.T) {
	m, _ := newMgr()
	m.Handle(dm("libera", "", "bob", "!register family pw"))
	err := m.open(t.Context(), "libera|bob", "other", "hash")
	if linked := (errLinked{}); !errors.As(err, &linked) || linked.to != "family" {
		t.Errorf("open = %v", err)
	}
	if taken, _ := m.nameTaken(t.Context(), "other"); taken {
		t.Error("it left an account behind")
	}
}
