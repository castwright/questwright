package login

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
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

var seenField = regexp.MustCompile(`name="seen" value="([0-9a-f]+)"`)

// asked is the form that confirms unlinking id, as the page has it now.
func (h *harness) asked(c *http.Client, id string) url.Values {
	h.t.Helper()
	_, body := h.read(h.post(c, "/login/unlink", h.me(c).CSRF, url.Values{"id": {id}}))
	m := seenField.FindStringSubmatch(body)
	if m == nil {
		h.t.Fatalf("no form to unlink %s: %s", id, body)
	}
	return url.Values{"id": {id}, "confirm": {"1"}, "seen": {m[1]}}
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
	h.svc.runs = func(_ context.Context, _, ident string) Runs {
		if ident != "discord|99" {
			return Runs{}
		}
		return Runs{Channels: []RunsChannel{{Title: "Bob<b>TV", Platform: "twitch", World: "everyone"}}, Worlds: []string{"bobville"}, Tokens: []string{"everyone"}}
	}
	m := h.me(c)
	if p := h.page(c); strings.Count(p, ">Unlink</button>") != 2 {
		t.Errorf("the page should offer to unlink each: %s", p)
	}

	code, body := h.read(h.post(c, "/login/unlink", m.CSRF, url.Values{"id": {"discord|99"}}))
	if code != http.StatusOK {
		t.Fatalf("asking = %d", code)
	}
	for _, want := range []string{"Unlink Discord", "main — level 3", "are signed out", "Bob&lt;b&gt;TV on Twitch, playing in everyone", "bobville", "stream token stops working</strong> in everyone"} {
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
		code, body := h.read(h.post(c, "/login/unlink", h.me(c).CSRF, h.asked(c, tc.id)))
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

// If what they'd be confirming isn't what the page said, they get to see it again.
func TestWebUnlinkOnlyDoesWhatThePageSaid(t *testing.T) {
	h := newHarness(t)
	c := h.both()
	csrf := h.me(c).CSRF
	var runs Runs
	h.svc.runs = func(context.Context, string, string) Runs { return runs }
	for what, change := range map[string]func(){
		"a hero":  func() { h.heroes.levels["discord|99"] = map[string]int64{"cave": 7} },
		"a world": func() { runs.Worlds = []string{"cave"} },
		"a channel": func() {
			runs.Channels = []RunsChannel{{Title: "cave", Platform: "twitch", World: "everyone"}}
		},
		"a token": func() { runs.Tokens = []string{"cave"} },
	} {
		runs, h.heroes.levels = Runs{}, map[string]map[string]int64{}
		form := h.asked(c, "discord|99")
		change()
		code, body := h.read(h.post(c, "/login/unlink", csrf, form))
		if code != http.StatusConflict || !strings.Contains(body, "Something changed") || !strings.Contains(body, "cave") {
			t.Errorf("%s changed: %d %s", what, code, body)
		}
	}
	if code, body := h.read(h.post(c, "/login/unlink", csrf, url.Values{"id": {"discord|99"}, "confirm": {"1"}})); code != http.StatusConflict || !strings.Contains(body, "Unlink it") {
		t.Errorf("without having seen it: %d %s", code, body)
	}
	if len(h.me(c).Identities) != 2 {
		t.Fatal("it was unlinked")
	}
	if code, body := h.read(h.post(c, "/login/unlink", csrf, h.asked(c, "discord|99"))); code != http.StatusOK {
		t.Errorf("having seen it: %d %s", code, body)
	}
}

// onIncr calls then before something's counted. Leaving counts first, and moves
// the link after.
type onIncr struct {
	store.Store
	then func()
}

func (s *onIncr) Incr(ctx context.Context, key string, n int64) (int64, error) {
	s.then()
	return s.Store.Incr(ctx, key, n)
}

// Someone who's being unlinked keeps asking for ways back in.
func TestNoWayBackInWhileBeingUnlinked(t *testing.T) {
	for path, form := range map[string]url.Values{
		"/login/code":    nil,
		"/login/confirm": nil, // a link that was waiting on it
		"/login/unlink":  {"id": {"twitch|1234"}},
	} {
		t.Run(path, func(t *testing.T) {
			h := newHarness(t)
			st := &onIncr{Store: h.svc.store, then: func() {}}
			h.accts = account.New(st, nil, h.svc.log)
			h.accts.SetHeroes(h.heroes)
			h.svc.accts = h.accts
			owner := h.both()
			h.idp.add("yt", user{"UCx", "Mal"})
			h.heroes.levels = map[string]map[string]int64{"twitch|1234": {"main": 9}, "youtube|UCx": {"main": 1}}
			mal := browser(t)
			h.signIn(mal, "discord", "dc", "").Body.Close()
			h.signIn(mal, "youtube", "yt", "").Body.Close() // leaves a link to confirm
			csrf := h.me(mal).CSRF
			if h.me(mal).Pending == nil {
				t.Fatal("nothing to confirm")
			}
			if path == "/login/unlink" {
				form = h.asked(mal, "twitch|1234")
			}
			code := make(chan int, 1)
			st.then = func() {
				st.then = func() {}
				go func() {
					n, _ := h.read(h.post(mal, path, csrf, form))
					code <- n
				}()
				time.Sleep(50 * time.Millisecond) // long enough to have got past looking up the session
			}
			if n, body := h.read(h.post(owner, "/login/unlink", h.me(owner).CSRF, h.asked(owner, "discord|99"))); n != http.StatusOK {
				t.Fatalf("unlinking = %d %s", n, body)
			}
			if n := <-code; n < 400 {
				t.Errorf("%s = %d", path, n)
			}
			if m := h.me(owner); len(m.Identities) != 1 || m.Identities[0] != "twitch|1234" {
				t.Errorf("the account has %v", m.Identities)
			}
		})
	}
}

// Whoever knows the account's password can come back, so the page has to say.
func TestWebUnlinkMentionsThePassword(t *testing.T) {
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "Bobd"})
	h.accts = account.New(h.svc.store, &quiet{}, h.svc.log)
	h.accts.SetNetworkType("tw", "twitch")
	h.svc.accts = h.accts
	h.accts.Handle(chat.Message{Network: "tw", Nick: "bob", Account: "1234", Text: "!register bobby hunter2", Private: true})
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	h.signIn(c, "discord", "dc", "").Body.Close()
	ask := func() string {
		_, body := h.read(h.post(c, "/login/unlink", h.me(c).CSRF, url.Values{"id": {"discord|99"}}))
		return body
	}
	const says = "!link bobby &lt;password&gt;"
	if body := ask(); !strings.Contains(body, says) {
		t.Errorf("the page doesn't say %q: %s", says, body)
	}

	if body := ask(); !strings.Contains(body, "remove the password") {
		t.Errorf("the page doesn't say what to do about it: %s", body)
	}

	form := h.asked(c, "discord|99")
	if err := h.svc.store.Del(t.Context(), "acct:pw:bobby"); err != nil {
		t.Fatal(err)
	}
	if body := ask(); strings.Contains(body, "password") {
		t.Errorf("there's no password: %s", body)
	}
	if code, body := h.read(h.post(c, "/login/unlink", h.me(c).CSRF, form)); code != http.StatusConflict || !strings.Contains(body, "Something changed") {
		t.Errorf("confirming a page that said otherwise = %d %s", code, body)
	}
}

type quiet struct{}

func (quiet) Say(_, _, _ string)    {}
func (quiet) Action(_, _, _ string) {}
