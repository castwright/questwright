package login

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func (h *harness) read(resp *http.Response) (int, string) {
	h.t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func (h *harness) page(c *http.Client) string {
	h.t.Helper()
	resp, err := c.Get(h.srv.URL + "/login")
	if err != nil {
		h.t.Fatal(err)
	}
	_, body := h.read(resp)
	return body
}

// both is a browser signed in with Twitch, with Discord linked.
func (h *harness) both() *http.Client {
	h.t.Helper()
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "Bobd"})
	c := browser(h.t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	h.signIn(c, "discord", "dc", "").Body.Close()
	return c
}

func TestWebUnlinkAsksFirst(t *testing.T) {
	h := newHarness(t)
	c := h.both()
	h.heroes.levels["discord|99"] = map[string]int64{"main": 3}
	h.svc.runs = func(_ context.Context, ident string) Runs {
		if ident != "discord|99" {
			return Runs{}
		}
		return Runs{Channels: []RunsChannel{{Title: "Bob<b>TV", Platform: "twitch", World: "everyone"}}, Worlds: []string{"bobville"}}
	}
	m := h.me(c)
	if p := h.page(c); strings.Count(p, ">Unlink</button>") != 2 {
		t.Errorf("the page should offer to unlink each: %s", p)
	}

	code, body := h.read(h.post(c, "/login/unlink", m.CSRF, url.Values{"id": {"discord|99"}}))
	if code != http.StatusOK {
		t.Fatalf("asking = %d", code)
	}
	for _, want := range []string{"Unlink Discord", "main — level 3", "are signed out", "Bob&lt;b&gt;TV on Twitch, playing in everyone", "bobville"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page doesn't say %q: %s", want, body)
		}
	}
	if strings.Contains(body, "this one included") {
		t.Error("this browser signed in with Twitch")
	}
	if len(h.me(c).Identities) != 2 {
		t.Fatal("asking did it")
	}

	_, body = h.read(h.post(c, "/login/unlink", m.CSRF, url.Values{"id": {"twitch|1234"}}))
	for _, want := range []string{"starts a new hero", "stay signed in", "this one included"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page for the account's first identity doesn't say %q: %s", want, body)
		}
	}
	if strings.Contains(body, "goes with it") {
		t.Errorf("it doesn't run anything: %s", body)
	}
}

func TestWebUnlink(t *testing.T) {
	for _, tc := range []struct {
		id    string
		after string // the account of the browser that signed in with Twitch
	}{{"discord|99", "twitch|1234"}, {"twitch|1234", "twitch|1234#2"}} {
		h := newHarness(t)
		c := h.both()
		byDiscord := browser(t)
		h.signIn(byDiscord, "discord", "dc", "").Body.Close()
		code, body := h.read(h.post(c, "/login/unlink", h.me(c).CSRF, url.Values{"id": {tc.id}, "confirm": {"1"}}))
		if code != http.StatusOK || !strings.Contains(body, "Unlinked") {
			t.Errorf("%s: %d %s", tc.id, code, body)
		}
		if m := h.me(c); m.Account != tc.after || len(m.Identities) != 1 {
			t.Errorf("%s left: the Twitch browser is %+v", tc.id, m)
		}
		if m := h.me(byDiscord); m.SignedIn != (tc.id != "discord|99") {
			t.Errorf("%s left: the Discord browser is %+v", tc.id, m)
		}
		if p := h.page(c); strings.Contains(p, ">Unlink</button>") {
			t.Errorf("it's the only one now: %s", p)
		}
	}
}

func TestWebUnlinkRefuses(t *testing.T) {
	h := newHarness(t)
	c := h.both()
	h.idp.add("eve", user{"666", "Eve"})
	eve := browser(t)
	h.signIn(eve, "twitch", "eve", "").Body.Close()
	csrf := h.me(c).CSRF

	for _, confirm := range []string{"", "1"} {
		form := func(id string) url.Values { return url.Values{"id": {id}, "confirm": {confirm}} }
		if code, _ := h.read(h.post(browser(t), "/login/unlink", csrf, form("discord|99"))); code != http.StatusUnauthorized {
			t.Errorf("signed out = %d", code)
		}
		if code, _ := h.read(h.post(c, "/login/unlink", "", form("discord|99"))); code != http.StatusForbidden {
			t.Errorf("no CSRF token = %d", code)
		}
		if code, _ := h.read(h.post(c, "/login/unlink", h.me(eve).CSRF, form("discord|99"))); code != http.StatusForbidden {
			t.Errorf("someone else's CSRF token = %d", code)
		}
		theirs, theirBody := h.read(h.post(c, "/login/unlink", csrf, form("twitch|666")))
		nobody, noBody := h.read(h.post(c, "/login/unlink", csrf, form("twitch|404")))
		if theirs != http.StatusNotFound || nobody != theirs || theirBody != noBody {
			t.Errorf("someone else's = %d %s\nnobody's = %d %s", theirs, theirBody, nobody, noBody)
		}
		if code, _ := h.read(h.post(eve, "/login/unlink", h.me(eve).CSRF, form("twitch|666"))); code != http.StatusConflict {
			t.Errorf("the only one = %d", code)
		}
	}
	if len(h.me(c).Identities) != 2 || !h.me(eve).SignedIn {
		t.Error("something was unlinked")
	}
}
