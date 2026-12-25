package login

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/store"
)

// away is a store that can't read keys containing what.
type away struct {
	store.Store
	what string
}

var errAway = errors.New("the store is away")

func (a *away) GetStr(ctx context.Context, key string) (string, error) {
	if a.what != "" && strings.Contains(key, a.what) {
		return "", errAway
	}
	return a.Store.GetStr(ctx, key)
}

// Lookup says when it couldn't find out, rather than that nobody's signed in, and
// the session is still good once the store is back.
func TestLookupSaysWhenItCantTell(t *testing.T) {
	h := newHarness(t)
	st := &away{Store: h.svc.store}
	h.svc.store = st
	h.accts = account.New(st, nil, h.svc.log)
	h.svc.accts = h.accts
	h.idp.add("c1", user{"1234", "Bob"})
	c := browser(t)
	h.signIn(c, "twitch", "c1", "").Body.Close()
	at, _ := url.Parse(h.srv.URL)
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL, nil)
	for _, ck := range c.Jar.Cookies(at) {
		req.AddCookie(ck)
	}
	for _, c := range []struct {
		what string
		ok   bool
		err  error
	}{{"", true, nil}, {"sess:", false, errAway}, {"1234", false, errAway}, {"", true, nil}} {
		st.what = c.what
		if _, ok, err := h.svc.Lookup(req); ok != c.ok || !errors.Is(err, c.err) {
			t.Errorf("can't read %q: ok %v, err %v; want %v, %v", c.what, ok, err, c.ok, c.err)
		}
		if _, ok := h.svc.Session(req); ok != c.ok {
			t.Errorf("can't read %q: Session ok = %v; want %v", c.what, ok, c.ok)
		}
	}
	if _, ok, err := h.svc.Lookup(&http.Request{Header: http.Header{}}); ok || err != nil {
		t.Errorf("without a cookie: ok %v, err %v; want signed out", ok, err)
	}
}
