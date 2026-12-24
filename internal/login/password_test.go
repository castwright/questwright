package login

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
)

func (h *harness) dm(network, nick, acct, text string) {
	h.accts.Handle(chat.Message{Network: network, Nick: nick, Account: acct, Text: text, Private: true})
}

// passworded is a browser signed in with Twitch on bobby, a password account
// that Discord and an IRC nick are on too.
func passworded(t *testing.T) (*harness, *onIncr, *http.Client) {
	t.Helper()
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "Bobd"})
	st := &onIncr{Store: h.svc.store, then: func() {}}
	h.accts = account.New(st, &quiet{}, h.svc.log)
	h.accts.SetNetworkType("tw", "twitch")
	h.accts.SetNetworkType("disc", "discord")
	h.svc.accts = h.accts
	h.dm("tw", "bob", "1234", "!register bobby hunter2")
	h.dm("disc", "bobd", "99", "!link bobby hunter2")
	h.dm("irc", "bobirc", "", "!link bobby hunter2")
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	if m := h.me(c); m.Account != "bobby" || len(m.Identities) != 3 {
		t.Fatalf("signed in to %+v", m)
	}
	return h, st, c
}

func (h *harness) askedPassword(c *http.Client) (form url.Values, page string) {
	h.t.Helper()
	_, body := h.read(h.post(c, "/login/password", h.me(c).CSRF, nil))
	m := seenField.FindStringSubmatch(body)
	if m == nil {
		h.t.Fatalf("no form to remove the password: %s", body)
	}
	return url.Values{"confirm": {"1"}, "seen": {m[1]}}, body
}

const removeButton = "Remove the password</button>"

func TestWebRemovePassword(t *testing.T) {
	h, _, c := passworded(t)
	if p := h.page(c); !strings.Contains(p, removeButton) {
		t.Fatalf("the page doesn't offer it: %s", p)
	}
	form, page := h.askedPassword(c)
	for _, want := range []string{"!link bobby", "irc|bobirc", "discord|99", "twitch|1234", "can't sign in on the web"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page doesn't say %q: %s", want, page)
		}
	}
	if !h.accts.HasPassword(t.Context(), "bobby") {
		t.Fatal("asking did it")
	}
	if code, body := h.read(h.post(c, "/login/password", h.me(c).CSRF, form)); code != http.StatusOK || !strings.Contains(body, "Password removed") {
		t.Errorf("removing it = %d %s", code, body)
	}
	if h.accts.HasPassword(t.Context(), "bobby") {
		t.Error("it's still there")
	}
	if m := h.me(c); m.Account != "bobby" || len(m.Identities) != 3 {
		t.Errorf("afterwards the account is %+v", m)
	}
	if p := h.page(c); strings.Contains(p, removeButton) {
		t.Error("the page still offers it")
	}
	if code, _ := h.read(h.post(c, "/login/password", h.me(c).CSRF, nil)); code != http.StatusNotFound {
		t.Errorf("again = %d", code)
	}
	again := browser(t)
	h.signIn(again, "twitch", "tw", "").Body.Close()
	if m := h.me(again); m.Account != "bobby" {
		t.Errorf("signing in again gets %+v", m)
	}
}

func TestWebRemovePasswordRefuses(t *testing.T) {
	h, _, c := passworded(t)
	csrf := h.me(c).CSRF
	form, _ := h.askedPassword(c)
	if code, _ := h.read(h.post(browser(t), "/login/password", csrf, form)); code != http.StatusUnauthorized {
		t.Errorf("signed out = %d", code)
	}
	if code, _ := h.read(h.post(c, "/login/password", "", form)); code != http.StatusForbidden {
		t.Errorf("no CSRF token = %d", code)
	}
	if code, body := h.read(h.post(c, "/login/password", csrf, url.Values{"confirm": {"1"}})); code != http.StatusConflict || !strings.Contains(body, "Something changed") {
		t.Errorf("without having seen the page = %d %s", code, body)
	}
	h.dm("irc", "eve", "", "!link bobby hunter2")
	if code, body := h.read(h.post(c, "/login/password", csrf, form)); code != http.StatusConflict || !strings.Contains(body, "irc|eve") {
		t.Errorf("with somebody new on the account = %d %s", code, body)
	}

	// Without Twitch sign-in here, this browser is no proof that anybody gets back in.
	twitch := h.svc.providers["twitch"]
	delete(h.svc.providers, "twitch")
	form, _ = url.Values{"confirm": {"1"}}, ""
	if code, body := h.read(h.post(c, "/login/password", csrf, form)); code != http.StatusConflict || !strings.Contains(body, "Twitch sign-in") {
		t.Errorf("with no way to sign in again = %d %s", code, body)
	}
	h.svc.providers["twitch"] = twitch
	if !h.accts.HasPassword(t.Context(), "bobby") {
		t.Error("it was removed")
	}
}

// Someone being unlinked can't take the password with them.
func TestWebRemovePasswordWhileBeingUnlinked(t *testing.T) {
	h, st, owner := passworded(t)
	mal := browser(t)
	h.signIn(mal, "discord", "dc", "").Body.Close()
	csrf := h.me(mal).CSRF
	form, _ := h.askedPassword(mal)
	code := make(chan int, 1)
	st.then = func() {
		st.then = func() {}
		go func() {
			n, _ := h.read(h.post(mal, "/login/password", csrf, form))
			code <- n
		}()
		time.Sleep(50 * time.Millisecond) // long enough to have got past looking up the session
	}
	h.post(owner, "/login/unlink", h.me(owner).CSRF, h.asked(owner, "discord|99")).Body.Close()
	if n := <-code; n < 400 {
		t.Errorf("= %d", n)
	}
	if !h.accts.HasPassword(t.Context(), "bobby") {
		t.Error("they removed it")
	}
}
