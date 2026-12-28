package connections

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/store"
)

// oneTime is a provider that takes each refresh token once, starting with ref-0.
func oneTime(t *testing.T) *oauth2.Config {
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.PostFormValue("refresh_token") != fmt.Sprintf("ref-%d", n) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n++
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"acc-%d","refresh_token":"ref-%[1]d","expires_in":3600}`, n)
	}))
	t.Cleanup(srv.Close)
	return &oauth2.Config{ClientID: "cid", Endpoint: oauth2.Endpoint{TokenURL: srv.URL, AuthStyle: oauth2.AuthStyleInParams}}
}

// flakyStore fails this many writes.
type flakyStore struct {
	store.Store
	fails atomic.Int32
}

func (s *flakyStore) SetStr(ctx context.Context, key, val string) error {
	if s.fails.Add(-1) >= 0 {
		return errors.New("store is away")
	}
	return s.Store.SetStr(ctx, key, val)
}

// stored is a vault with a grant in it that runs out at expiry.
func stored(t *testing.T, expiry time.Time) (*Vault, *flakyStore, string) {
	t.Helper()
	st, key := &flakyStore{Store: store.NewMem()}, ChannelKey("kick", "ann")
	v, err := NewVault(st, testKey)
	if err == nil {
		err = v.Put(t.Context(), key, Token{AccessToken: "acc-0", RefreshToken: "ref-0", Expiry: expiry})
	}
	if err != nil {
		t.Fatal(err)
	}
	return v, st, key
}

func use(t *testing.T, v *Vault, cfg *oauth2.Config, key string) *source {
	t.Helper()
	ts, err := v.TokenSource(t.Context(), cfg, key)
	if err != nil {
		t.Fatal(err)
	}
	return ts.(*source)
}

// A new token that couldn't be saved is still there for whoever asks next. The
// refresh token it replaced is spent.
func TestUnsavedTokenIsKept(t *testing.T) {
	v, st, key := stored(t, time.Now().Add(-time.Minute))
	cfg := oneTime(t)
	st.fails.Store(1)
	if _, err := use(t, v, cfg, key).Token(); err == nil || errors.Is(err, ErrReconnect) {
		t.Fatalf("with the store away: %v", err)
	}
	if tok, err := use(t, v, cfg, key).Token(); err != nil || tok.AccessToken != "acc-1" {
		t.Fatalf("once it's back: %v, %v", tok, err)
	}
	if saved, _, _ := v.Get(t.Context(), key); saved.RefreshToken != "ref-1" {
		t.Errorf("saved %q", saved.RefreshToken)
	}
}

// Two users of one grant don't both spend its refresh token, whether it ran out or
// the platform stopped taking it.
func TestOneRefreshForEveryone(t *testing.T) {
	for name, ask := range map[string]func(*source) (*oauth2.Token, error){
		"ran out": (*source).Token,
		"refused": func(s *source) (*oauth2.Token, error) { return s.Renew("acc-0") },
	} {
		t.Run(name, func(t *testing.T) {
			expiry := time.Now().Add(-time.Minute)
			if name == "refused" {
				expiry = time.Now().Add(time.Hour)
			}
			v, _, key := stored(t, expiry)
			cfg := oneTime(t)
			var wg sync.WaitGroup
			for range 4 {
				s := use(t, v, cfg, key)
				wg.Go(func() {
					if tok, err := ask(s); err != nil || tok.AccessToken != "acc-1" {
						t.Errorf("got %v, %v; want acc-1", tok, err)
					}
				})
			}
			wg.Wait()
		})
	}
}

// What's kept for a grant goes when the grant does.
func TestReplacedGrantIsReadAgain(t *testing.T) {
	v, _, key := stored(t, time.Now().Add(time.Hour))
	cfg := oneTime(t)
	use(t, v, cfg, key)
	if err := v.Put(t.Context(), key, Token{AccessToken: "new"}); err != nil {
		t.Fatal(err)
	}
	if tok, err := use(t, v, cfg, key).Token(); err != nil || tok.AccessToken != "new" {
		t.Errorf("after a new sign-in: %v, %v", tok, err)
	}
	for name, forget := range map[string]func(context.Context, string) error{"withdrawn": v.Withdraw, "deleted": v.Delete} {
		if err := v.Put(t.Context(), key, Token{AccessToken: "again"}); err != nil {
			t.Fatal(err)
		}
		use(t, v, cfg, key)
		if err := forget(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		if _, err := v.TokenSource(t.Context(), cfg, key); !errors.Is(err, ErrReconnect) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
