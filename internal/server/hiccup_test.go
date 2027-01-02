package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/castwright/questwright/store"
)

// nthRead fails one read, counting down.
type nthRead struct {
	store.Store
	left atomic.Int64
}

func (s *nthRead) fails() bool { return s.left.Add(-1) == 0 }

func (s *nthRead) GetStr(ctx context.Context, key string) (string, error) {
	if s.fails() {
		return "", errDisk
	}
	return s.Store.GetStr(ctx, key)
}

func (s *nthRead) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if s.fails() {
		return nil, errDisk
	}
	return s.Store.HGetAll(ctx, key)
}

// Whichever read of the store fails, a good stream token is never called a bad
// one: whoever holds it would stop trying. Nor does the overlay lose anyone.
func TestHiccupIsNotABadToken(t *testing.T) {
	st := &nthRead{Store: store.NewMem()}
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	defer n.Close()
	ann := signIn(t, n, "twitch|id-ann")
	must(t, n.AddWorld(t.Context(), slow("shared", theirs("ann"), theirs("ann2"))))
	own := slow("own", theirs("cat"))
	own.Founder = "twitch|id-cat"
	cat := signIn(t, n, "twitch|id-cat")
	must(t, n.AddWorld(t.Context(), own))
	goLive(n.Server, "ann", "ann2", "cat")
	web := httptest.NewServer(n.Handler())
	defer web.Close()

	for world, acct := range map[string]string{"shared": ann, "own": cat} {
		st.left.Store(0) // none
		token, err := n.NewStreamToken(t.Context(), world, acct)
		must(t, err)
		if world == "shared" { // and their account has since become part of another
			other := signIn(t, n, "youtube|UCann")
			must(t, n.World("default").Store.HSet(t.Context(), "rpg:p:"+other, "level", 9)) // so it's the one that's kept
			if p := link(t, n, other, "twitch|id-ann"); p.Survivor != other {
				t.Fatalf("survivor = %s", p.Survivor)
			}
			link(t, n, other, "twitch|id-ann2")
		}
		for _, ch := range []string{"ann", "ann2", "cat"} {
			n.hub("tw").Deliver(line(ch, ch+"fan", "!rpg"))
		}
		_, body, all := getOverlay(t, web, world, token)
		if len(all) == 0 {
			t.Fatalf("%s: overlay = %s", world, body)
		}
		unsure := 0
		for nth := int64(1); ; nth++ {
			st.left.Store(nth)
			code, _, heroes := getOverlay(t, web, world, token)
			if code == http.StatusServiceUnavailable {
				unsure++
			} else if code != http.StatusOK || len(heroes) != len(all) {
				t.Errorf("%s: read %d failed: status %d with %d heroes; want %d", world, nth, code, len(heroes), len(all))
			}
			if st.left.Load() > 0 {
				break // fewer reads than that: none failed
			}
		}
		if unsure < 3 {
			t.Errorf("%s: only %d reads made it unsure", world, unsure)
		}
	}
}
