package login

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

type user struct{ id, name string }

// fakeIDP is every platform at once: one token endpoint, and each platform's
// "who am I" endpoint. An authorization code names the user it signs in.
type fakeIDP struct {
	srv   *httptest.Server
	mu    sync.Mutex
	users map[string]user // code → user
}

func newIDP(t *testing.T) *fakeIDP {
	f := &fakeIDP{users: map[string]user{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.PostForm.Get("code")
		if r.PostForm.Get("code_verifier") == "" {
			http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		_, ok := f.users[code]
		f.mu.Unlock()
		if !ok {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at-`+code+`","token_type":"bearer","expires_in":3600}`)
	})
	who := func(r *http.Request) (user, bool) {
		code := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer at-")
		f.mu.Lock()
		defer f.mu.Unlock()
		u, ok := f.users[code]
		return u, ok
	}
	mux.HandleFunc("GET /helix/users", func(w http.ResponseWriter, r *http.Request) {
		u, ok := who(r)
		if !ok || r.Header.Get("Client-Id") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": u.id, "login": strings.ToLower(u.name), "display_name": u.name}}})
	})
	mux.HandleFunc("GET /youtube/v3/channels", func(w http.ResponseWriter, r *http.Request) {
		u, ok := who(r)
		if !ok || r.URL.Query().Get("mine") != "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"id": u.id, "snippet": map[string]string{"title": u.name}}}})
	})
	mux.HandleFunc("GET /public/v1/users", func(w http.ResponseWriter, r *http.Request) {
		u, ok := who(r)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"user_id":`+u.id+`,"name":"`+u.name+`"}]}`)
	})
	mux.HandleFunc("GET /api/users/@me", func(w http.ResponseWriter, r *http.Request) {
		u, ok := who(r)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": u.id, "username": strings.ToLower(u.name), "global_name": u.name})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIDP) add(code string, u user) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[code] = u
}

func (f *fakeIDP) provider(typ string) Provider {
	return Provider{
		Type: typ, ClientID: "cid-" + typ, ClientSecret: "secret",
		Platform: Platform{
			AuthURL: f.srv.URL + "/authorize", TokenURL: f.srv.URL + "/token", APIURL: f.srv.URL,
			Scopes: Platforms[typ].Scopes,
		},
	}
}

type fakeHeroes struct {
	mu      sync.Mutex
	levels  map[string]map[string]int64
	retired []string
	down    error // what reading or retiring says went wrong
}

func (h *fakeHeroes) breaks(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.down = err
}

func (h *fakeHeroes) Heroes(_ context.Context, key string) (map[string]int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.levels[key], h.down
}

func (h *fakeHeroes) Retire(_ context.Context, key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.retired = append(h.retired, key)
	return nil
}

type harness struct {
	t      *testing.T
	idp    *fakeIDP
	svc    *Service
	srv    *httptest.Server
	accts  *account.Manager
	heroes *fakeHeroes
	now    time.Time
	mu     sync.Mutex
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, idp: newIDP(t), now: time.Unix(1_800_000_000, 0)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := store.NewMem()
	h.accts = account.New(st, nil, log)
	h.heroes = &fakeHeroes{levels: map[string]map[string]int64{}}
	h.accts.SetHeroes(h.heroes)
	h.accts.SetNetworkType("disc", "discord")
	h.accts.SetNetworkType("tw", "twitch")
	provs := map[string]Provider{}
	for _, typ := range []string{"twitch", "youtube", "kick", "discord"} {
		provs[typ] = h.idp.provider(typ)
	}
	svc, err := New(Config{
		Accounts: h.accts, Store: st, Key: testKey, Providers: provs, Log: log,
		Now: func() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.svc = svc
	h.srv = httptest.NewServer(svc.Handler())
	t.Cleanup(h.srv.Close)
	svc.publicURL = h.srv.URL
	return h
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

// browser is a client with a cookie jar that doesn't follow redirects.
func browser(_ *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// signIn runs the whole dance for code at typ and returns the callback's response.
func (h *harness) signIn(c *http.Client, typ, code, next string) *http.Response {
	h.t.Helper()
	u := h.srv.URL + "/login/" + typ
	if next != "" {
		u += "?next=" + url.QueryEscape(next)
	}
	resp, err := c.Get(u)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("start %s: status %d", typ, resp.StatusCode)
	}
	auth, _ := url.Parse(resp.Header.Get("Location"))
	q := auth.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != h.srv.URL+"/login/callback" {
		h.t.Fatalf("authorize URL = %s", auth)
	}
	cb, err := c.Get(h.srv.URL + "/login/callback?code=" + code + "&state=" + q.Get("state"))
	if err != nil {
		h.t.Fatal(err)
	}
	return cb
}

type me struct {
	SignedIn   bool     `json:"signed_in"`
	Account    string   `json:"account"`
	Display    string   `json:"display"`
	Identities []string `json:"identities"`
	CSRF       string   `json:"csrf"`
	Pending    *struct {
		Identity string           `json:"identity"`
		Retire   map[string]int64 `json:"retire"`
	} `json:"pending"`
}

func (h *harness) me(c *http.Client) me {
	h.t.Helper()
	resp, err := c.Get(h.srv.URL + "/login/me")
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m me
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		h.t.Fatal(err)
	}
	return m
}

func (h *harness) post(c *http.Client, path, csrf string, form url.Values) *http.Response {
	h.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp
}

func TestSignInCreatesAccountAndSession(t *testing.T) {
	h := newHarness(t)
	h.idp.add("c1", user{"1234", "Bob"})
	c := browser(t)
	resp := h.signIn(c, "twitch", "c1", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("callback = %d → %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	var sess *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			sess = ck
		}
	}
	if sess == nil || !sess.HttpOnly || sess.SameSite != http.SameSiteLaxMode || sess.Path != "/" {
		t.Fatalf("session cookie = %+v", sess)
	}
	m := h.me(c)
	if !m.SignedIn || m.Account != "twitch|1234" || m.Display != "Bob" || m.CSRF == "" {
		t.Fatalf("me = %+v", m)
	}
	// Chat from the same Twitch user is the same player.
	if got := h.accts.Resolve("tw", "1234", "bob"); got != m.Account {
		t.Fatalf("chat resolves to %q", got)
	}
	// The page shows who you are.
	page, _ := c.Get(h.srv.URL + "/login")
	body, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if !strings.Contains(string(body), "Bob") {
		t.Fatalf("login page doesn't show the account: %s", body)
	}
	// The session ID isn't stored in the clear.
	if v, _ := h.svc.store.GetStr(context.Background(), "sess:"+sess.Value); v != "" {
		t.Fatal("session stored under its raw ID")
	}
}

// Heroes belong to one world on one server, and the page says so.
func TestLoginPageSaysWhereYourHeroLives(t *testing.T) {
	h := newHarness(t)
	page, err := browser(t).Get(h.srv.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	body, _ := io.ReadAll(page.Body)
	if strings.Contains(string(body), "every stream") || !strings.Contains(string(body), "one hero in each world on this server") {
		t.Errorf("signed-out page = %s", body)
	}
}

func TestEachPlatformIdentifies(t *testing.T) {
	cases := []struct{ typ, id, want string }{
		{"twitch", "1234", "twitch|1234"},
		{"youtube", "UCaBc", "youtube|UCaBc"},
		{"kick", "777", "kick|777"},
		{"discord", "99", "discord|99"},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			h := newHarness(t)
			h.idp.add("c", user{tc.id, "Name"})
			c := browser(t)
			h.signIn(c, tc.typ, "c", "").Body.Close()
			if m := h.me(c); m.Account != tc.want || m.Display != "Name" {
				t.Fatalf("me = %+v", m)
			}
		})
	}
}

func TestLinkSecondPlatform(t *testing.T) {
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "bobd"})
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	h.signIn(c, "discord", "dc", "").Body.Close()
	m := h.me(c)
	if m.Account != "twitch|1234" || strings.Join(m.Identities, ",") != "discord|99,twitch|1234" {
		t.Fatalf("me = %+v", m)
	}
	if got := h.accts.Resolve("disc", "99", "bobd"); got != "twitch|1234" {
		t.Fatalf("discord resolves to %q", got)
	}
}

func TestLinkThatRetiresAHeroNeedsConfirm(t *testing.T) {
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "bobd"})
	h.heroes.levels["twitch|1234"] = map[string]int64{"main": 10}
	h.heroes.levels["discord|99"] = map[string]int64{"main": 3}
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	h.signIn(c, "discord", "dc", "").Body.Close()

	m := h.me(c)
	if m.Pending == nil || m.Pending.Identity != "discord|99" || m.Pending.Retire["main"] != 3 {
		t.Fatalf("pending = %+v", m.Pending)
	}
	if h.accts.Resolve("disc", "99", "x") == "twitch|1234" {
		t.Fatal("linked before confirm")
	}
	page, _ := c.Get(h.srv.URL + "/login")
	body, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if !strings.Contains(string(body), "level 3") {
		t.Fatalf("confirm page doesn't say what retires: %s", body)
	}

	if resp := h.post(c, "/login/confirm", "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("confirm without CSRF = %d", resp.StatusCode)
	}
	resp := h.post(c, "/login/confirm", m.CSRF, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirm = %d", resp.StatusCode)
	}
	if got := h.accts.Resolve("disc", "99", "x"); got != "twitch|1234" {
		t.Fatalf("after confirm discord resolves to %q", got)
	}
	if strings.Join(h.heroes.retired, ",") != "discord|99" {
		t.Fatalf("retired = %v", h.heroes.retired)
	}
	if h.me(c).Pending != nil {
		t.Fatal("pending link left behind")
	}
}

// Whatever goes wrong, the viewer reads something they can act on, not what the
// store said.
func TestLinkPagesSayWhenHeroesCantBeRead(t *testing.T) {
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "bobd"})
	h.heroes.levels["twitch|1234"] = map[string]int64{"main": 10}
	h.heroes.levels["discord|99"] = map[string]int64{"main": 3}
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	plain := func(what string, resp *http.Response) {
		t.Helper()
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || strings.Contains(string(body), "10.0.0.7") || !strings.Contains(string(body), "Try again") {
			t.Errorf("%s: %d %s", what, resp.StatusCode, body)
		}
	}
	h.heroes.breaks(errors.New("dial 10.0.0.7: refused"))
	plain("signing in to link", h.signIn(c, "discord", "dc", ""))

	h.heroes.breaks(nil)
	h.signIn(c, "discord", "dc", "").Body.Close()
	h.heroes.breaks(errors.New("dial 10.0.0.7: refused"))
	m := h.me(c)
	plain("confirming", h.post(c, "/login/confirm", m.CSRF, nil))
	if h.accts.Resolve("disc", "99", "x") == "twitch|1234" {
		t.Error("linked on a guess")
	}
	h.heroes.breaks(nil)
	if h.me(c).Pending == nil {
		t.Fatal("nothing left to try again")
	}
	h.post(c, "/login/confirm", m.CSRF, nil).Body.Close()
	if got := h.accts.Resolve("disc", "99", "x"); got != "twitch|1234" {
		t.Errorf("after trying again discord resolves to %q", got)
	}
}

func TestMergeMovesSessionToSurvivor(t *testing.T) {
	h := newHarness(t)
	h.idp.add("dc", user{"99", "Bob"})
	h.idp.add("tw", user{"1234", "bobtw"})
	h.heroes.levels["twitch|1234"] = map[string]int64{"main": 40}
	c := browser(t)
	h.signIn(c, "discord", "dc", "").Body.Close()
	h.signIn(c, "twitch", "tw", "").Body.Close()
	// Discord side has no heroes, so nothing retires and no confirm is needed;
	// the stronger Twitch side survives and the session follows it.
	m := h.me(c)
	if m.Pending != nil || m.Account != "twitch|1234" {
		t.Fatalf("me = %+v", m)
	}
}

func TestCancelPendingLink(t *testing.T) {
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "bobd"})
	h.heroes.levels["twitch|1234"] = map[string]int64{"main": 10}
	h.heroes.levels["discord|99"] = map[string]int64{"main": 3}
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	h.signIn(c, "discord", "dc", "").Body.Close()
	m := h.me(c)
	h.post(c, "/login/confirm", m.CSRF, url.Values{"cancel": {"1"}}).Body.Close()
	if h.me(c).Pending != nil || h.accts.Resolve("disc", "99", "x") == "twitch|1234" || len(h.heroes.retired) != 0 {
		t.Fatal("cancel linked anyway")
	}
}

func TestLinkedElsewhereRefused(t *testing.T) {
	h := newHarness(t)
	h.idp.add("eve-dc", user{"99", "Eve"})
	h.idp.add("eve-kick", user{"5", "Eve"})
	h.idp.add("bob", user{"1234", "Bob"})
	eve := browser(t)
	h.signIn(eve, "discord", "eve-dc", "").Body.Close()
	h.signIn(eve, "kick", "eve-kick", "").Body.Close()

	bob := browser(t)
	h.signIn(bob, "twitch", "bob", "").Body.Close()
	resp := h.signIn(bob, "discord", "eve-dc", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("linking someone else's identity = %d", resp.StatusCode)
	}
	if h.me(bob).Account != "twitch|1234" {
		t.Fatal("bob's session changed")
	}
}

func TestCallbackRejectsBadState(t *testing.T) {
	h := newHarness(t)
	h.idp.add("c1", user{"1", "A"})
	c := browser(t)
	resp, _ := c.Get(h.srv.URL + "/login/twitch")
	resp.Body.Close()
	cb, _ := c.Get(h.srv.URL + "/login/callback?code=c1&state=forged")
	cb.Body.Close()
	if cb.StatusCode != http.StatusBadRequest || h.me(c).SignedIn {
		t.Fatalf("forged state = %d", cb.StatusCode)
	}
	// No flow cookie at all.
	cb2, _ := browser(t).Get(h.srv.URL + "/login/callback?code=c1&state=x")
	cb2.Body.Close()
	if cb2.StatusCode != http.StatusBadRequest {
		t.Fatalf("no cookie = %d", cb2.StatusCode)
	}
}

// platformDown answers every account lookup with body, or not at all.
type platformDown struct{ body string }

func (p platformDown) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost { // the code exchange
		return http.DefaultTransport.RoundTrip(r)
	}
	if p.body == "" {
		return nil, errors.New("dial 10.0.0.7: refused")
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(p.body)), Request: r}, nil
}

func TestFailedAccountLookupSaysSomethingPlain(t *testing.T) {
	for name, tc := range map[string]struct{ platform, body, says string }{
		"unreachable":        {"twitch", "", "read your twitch account. Try again."},
		"nonsense":           {"twitch", "<html>", "read your twitch account. Try again."},
		"nobody":             {"twitch", `{"data":[]}`, "read your twitch account. Try again."},
		"no YouTube channel": {"youtube", `{"items":[]}`, "That Google account has no YouTube channel"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.idp.add("c", user{"1234", "Bob"})
			h.svc.client = &http.Client{Transport: platformDown{tc.body}}
			var log strings.Builder
			h.svc.log = slog.New(slog.NewTextHandler(&log, nil))
			resp := h.signIn(browser(t), tc.platform, "c", "")
			page, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			body := string(page)
			if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, tc.says) {
				t.Errorf("%d %s", resp.StatusCode, body)
			}
			for _, raw := range []string{"10.0.0.7", "invalid character", "in the response"} {
				if strings.Contains(body, raw) {
					t.Errorf("the page shows %q", raw)
				}
			}
			if !strings.Contains(log.String(), "err=") {
				t.Errorf("logged %q", log.String())
			}
		})
	}
}

func TestUnknownProvider(t *testing.T) {
	h := newHarness(t)
	resp, _ := browser(t).Get(h.srv.URL + "/login/myspace")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown provider = %d", resp.StatusCode)
	}
}

func TestNextRedirectStaysLocal(t *testing.T) {
	h := newHarness(t)
	h.idp.add("a", user{"1", "A"})
	h.idp.add("b", user{"2", "B"})
	h.idp.add("c", user{"3", "C"})
	for code, tc := range map[string]struct{ next, want string }{
		"a": {"/w/main/", "/w/main/"},
		"b": {"//evil.example/x", "/login"},
		"c": {"https://evil.example/", "/login"},
	} {
		resp := h.signIn(browser(t), "twitch", code, tc.next)
		resp.Body.Close()
		if got := resp.Header.Get("Location"); got != tc.want {
			t.Errorf("next=%q → %q; want %q", tc.next, got, tc.want)
		}
	}
}

// Browsers drop tabs and newlines from an address and read \ as /, and
// http.Redirect cleans up dot segments, so each of these could leave the site.
func TestNextStaysHere(t *testing.T) {
	for _, next := range []string{
		"", "play", "https://evil.example/", "//evil.example", `/\evil.example`,
		"/\t/evil.example", "/\n/evil.example", "/\r/evil.example", "\t//evil.example", "/\x00/evil.example",
		`/./\evil.example`, `/a/../\evil.example`, "/.//evil.example", "/a/..//evil.example", `/w/a\b`,
	} {
		if got := localPath(next); got != "/login" {
			t.Errorf("localPath(%q) = %q; want /login", next, got)
		}
	}
	for _, next := range []string{"/", "/login", "/studio", "/w/everyone/", "/w/a/?tab=board&x=1", "/w/a/#hero"} {
		if got := localPath(next); got != next {
			t.Errorf("localPath(%q) = %q; want it as it was", next, got)
		}
	}
}

func TestLogout(t *testing.T) {
	h := newHarness(t)
	h.idp.add("c1", user{"1234", "Bob"})
	c := browser(t)
	h.signIn(c, "twitch", "c1", "").Body.Close()
	m := h.me(c)
	if resp := h.post(c, "/logout", "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("logout without CSRF = %d", resp.StatusCode)
	}
	// The form field works as well as the header.
	resp := h.post(c, "/logout", "", url.Values{"csrf": {m.CSRF}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || h.me(c).SignedIn {
		t.Fatalf("logout = %d, still signed in: %v", resp.StatusCode, h.me(c).SignedIn)
	}
}

// agingJar drops the session cookie when the harness's clock says it's run out.
// cookiejar goes by the real one.
type agingJar struct {
	http.CookieJar
	h    *harness
	dies time.Time
}

func (j *agingJar) SetCookies(u *url.URL, cs []*http.Cookie) {
	for _, c := range cs {
		if c.Name == sessionCookie {
			j.dies = j.h.svc.now().Add(time.Duration(c.MaxAge) * time.Second)
		}
	}
	j.CookieJar.SetCookies(u, cs)
}

func (j *agingJar) Cookies(u *url.URL) []*http.Cookie {
	return slices.DeleteFunc(j.CookieJar.Cookies(u), func(c *http.Cookie) bool {
		return c.Name == sessionCookie && j.h.svc.now().After(j.dies)
	})
}

// The browser has to keep its cookie for as long as the session lasts.
func TestSessionSlidesThenExpires(t *testing.T) {
	h := newHarness(t)
	h.idp.add("c1", user{"1234", "Bob"})
	c := browser(t)
	c.Jar = &agingJar{CookieJar: c.Jar, h: h}
	h.signIn(c, "twitch", "c1", "").Body.Close()
	h.advance(20 * 24 * time.Hour)
	// The first thing a page asks for may be something that can't set a cookie.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	at, _ := url.Parse(h.srv.URL)
	for _, ck := range c.Jar.Cookies(at) {
		r.AddCookie(ck)
	}
	if _, ok, err := h.svc.Lookup(r); !ok || err != nil {
		t.Fatalf("lookup = %v, %v", ok, err)
	}
	if !h.me(c).SignedIn {
		t.Fatal("signed out after 20 days")
	}
	h.advance(20 * 24 * time.Hour) // 40 days in, but used at day 20
	if !h.me(c).SignedIn {
		t.Fatal("sliding expiry didn't slide")
	}
	h.advance(31 * 24 * time.Hour)
	if h.me(c).SignedIn {
		t.Fatal("session outlived 30 idle days")
	}
}

func TestLinkCodeForIRC(t *testing.T) {
	h := newHarness(t)
	h.idp.add("c1", user{"1234", "Bob"})
	c := browser(t)
	h.signIn(c, "twitch", "c1", "").Body.Close()
	m := h.me(c)
	if resp := h.post(c, "/login/code", "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("code without CSRF = %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/login/code", nil)
	req.Header.Set("X-CSRF-Token", m.CSRF)
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Code    string    `json:"code"`
		Expires time.Time `json:"expires"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if len(out.Code) != 8 {
		t.Fatalf("code = %+v", out)
	}
	reply := &sayRecorder{}
	irc := account.New(h.svc.store, reply, slog.New(slog.NewTextHandler(io.Discard, nil)))
	irc.Handle(dmMsg("libera", "bob", "!link "+out.Code))
	if got := irc.Resolve("libera", "", "bob"); got != "twitch|1234" {
		t.Fatalf("irc resolves to %q; replies %v", got, reply.lines)
	}
}

func TestSignedOutRequestsNeedNoSession(t *testing.T) {
	h := newHarness(t)
	c := browser(t)
	if m := h.me(c); m.SignedIn || m.CSRF != "" {
		t.Fatalf("me signed out = %+v", m)
	}
	page, _ := c.Get(h.srv.URL + "/login")
	body, _ := io.ReadAll(page.Body)
	page.Body.Close()
	for _, typ := range []string{"twitch", "youtube", "kick", "discord"} {
		if !strings.Contains(string(body), "/login/"+typ) {
			t.Fatalf("login page has no %s button: %s", typ, body)
		}
	}
	if resp := h.post(c, "/login/code", "anything", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("code signed out = %d", resp.StatusCode)
	}
}

type sayRecorder struct{ lines []string }

func (r *sayRecorder) Say(_, _, text string)    { r.lines = append(r.lines, text) }
func (r *sayRecorder) Action(_, _, text string) { r.lines = append(r.lines, text) }

func dmMsg(network, nick, text string) chat.Message {
	return chat.Message{Network: network, Channel: nick, Nick: nick, Text: text, Private: true}
}
