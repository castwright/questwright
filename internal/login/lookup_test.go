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
	}
	if _, ok, err := h.svc.Lookup(&http.Request{Header: http.Header{}}); ok || err != nil {
		t.Errorf("without a cookie: ok %v, err %v; want signed out", ok, err)
	}
}

// While the store is away nobody can say who's signed in, so nothing acts as if
// you weren't: least of all a link, which would make a second account.
func TestStoreAwayIsntSignedOut(t *testing.T) {
	h := newHarness(t)
	st := &away{Store: h.svc.store}
	h.svc.store = st
	h.idp.add("c1", user{"1234", "Bob"})
	h.idp.add("c2", user{"UC9", "Bob on YouTube"})
	c := browser(t)
	h.signIn(c, "twitch", "c1", "").Body.Close()
	csrf := h.me(c).CSRF

	st.what = "sess:"
	for _, path := range []string{"/login", "/login/me"} {
		resp, err := c.Get(h.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if code, body := h.read(resp); code != http.StatusServiceUnavailable {
			t.Errorf("GET %s: %d %s; want 503", path, code, body)
		}
	}
	for _, path := range []string{"/logout", "/login/code", "/login/unlink", "/login/password", "/login/confirm"} {
		if code, body := h.read(h.post(c, path, csrf, nil)); code != http.StatusServiceUnavailable {
			t.Errorf("POST %s: %d %s; want 503", path, code, body)
		}
	}
	if code, body := h.read(h.signIn(c, "youtube", "c2", "")); code != http.StatusServiceUnavailable {
		t.Errorf("linking YouTube: %d %s; want 503", code, body)
	}

	st.what = ""
	if m := h.me(c); m.Account != "twitch|1234" || len(m.Identities) != 1 {
		t.Fatalf("once the store is back, me = %+v; want the same account, still signed in", m)
	}
	h.idp.add("c3", user{"UC9", "Bob on YouTube"})
	h.signIn(c, "youtube", "c3", "").Body.Close()
	if m := h.me(c); m.Account != "twitch|1234" || len(m.Identities) != 2 {
		t.Errorf("linking YouTube again: me = %+v; want both on one account", m)
	}
}
