package login

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// sessions is a store that does something once a session has been read, and may
// fail to delete one.
type sessions struct {
	store.Store
	read  func(key string)
	stuck bool
}

func (s *sessions) GetStr(ctx context.Context, key string) (string, error) {
	v, err := s.Store.GetStr(ctx, key)
	if read := s.read; read != nil && strings.HasPrefix(key, "sess:") {
		s.read = nil
		read(key)
	}
	return v, err
}

func (s *sessions) Del(ctx context.Context, key string) error {
	if s.stuck {
		return errAway
	}
	return s.Store.Del(ctx, key)
}

func TestSignedOutStaysThatWay(t *testing.T) {
	h := newHarness(t)
	st := &sessions{Store: h.svc.store}
	h.svc.store = st
	h.idp.add("c1", user{"1234", "Bob"})
	c := browser(t)
	h.signIn(c, "twitch", "c1", "").Body.Close()

	// They're not told they're out while the session's still there.
	m := h.me(c)
	st.stuck = true
	resp := h.post(c, "/logout", "", url.Values{"csrf": {m.CSRF}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !h.me(c).SignedIn {
		t.Errorf("with the store away: %d, signed in: %v", resp.StatusCode, h.me(c).SignedIn)
	}
	st.stuck = false

	// Another tab signs out just as this one's session is about to be extended.
	h.advance(2 * 24 * time.Hour)
	st.read = func(key string) { _ = st.Store.Del(t.Context(), key) }
	h.me(c)
	if st.read != nil {
		t.Fatal("the session was never read")
	}
	if h.me(c).SignedIn {
		t.Error("extending the session brought it back")
	}
}
