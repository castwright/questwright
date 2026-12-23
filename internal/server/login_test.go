package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
)

const loginConfig = `
store: memory
adapters:
  - {name: tw, type: twitch}
  - {name: chat, type: fake}
worlds:
  - id: default
    channels:
      - {network: tw, channel: somestreamer}
      - {network: chat, channel: "#idle"}
http:
  addr: "127.0.0.1:0"
  public_url: "%s"
connections:
  secrets_key_env: QW_TEST_KEY
login:
  providers:
    twitch:
      client_id: cid
      client_secret_env: QW_TEST_SECRET
      auth_url: %s/authorize
      token_url: %s/token
      api_url: %s
`

// twitchIDP signs in Twitch user 1234 ("Bob") for any code.
func twitchIDP(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","token_type":"bearer","expires_in":3600}`)
	})
	mux.HandleFunc("GET /helix/users", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"1234","login":"bob","display_name":"Bob"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func loginServer(t *testing.T, tweaks ...func(*Config)) (*Server, *httptest.Server, *fakeAdapter) {
	t.Helper()
	setConnEnv(t)
	idp := twitchIDP(t)
	// The public URL has to be the test server's, which needs the handler
	// first: serve through an indirection.
	var h http.Handler
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(web.Close)
	cfg, err := Parse(fmt.Appendf(nil, loginConfig, web.URL, idp.URL, idp.URL, idp.URL))
	if err != nil {
		t.Fatal(err)
	}
	for _, tweak := range tweaks {
		tweak(cfg)
	}
	chatFake := newFake()
	fakes := fakeTypes(map[string]*fakeAdapter{"tw": newFake(), "chat": chatFake})
	types := adapter.Types{"fake": fakes["fake"], "twitch": fakes["fake"]}
	srv, err := New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	h = srv.Handler()
	return srv, web, chatFake
}

func signInBrowser(t *testing.T, web *httptest.Server) (*http.Client, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(web.URL + "/login/twitch")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	auth, _ := url.Parse(resp.Header.Get("Location"))
	cb, err := c.Get(web.URL + "/login/callback?code=x&state=" + auth.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	cb.Body.Close()
	me, _ := c.Get(web.URL + "/login/me")
	var v struct {
		Account string `json:"account"`
		CSRF    string `json:"csrf"`
	}
	_ = json.NewDecoder(me.Body).Decode(&v)
	me.Body.Close()
	if v.Account == "" {
		t.Fatal("not signed in")
	}
	return c, v.CSRF
}

// A viewer who played in Twitch chat signs in with Twitch and gets that hero;
// their IRC nick links by code, and the IRC hero retires only on confirm.
func TestLoginEndToEnd(t *testing.T) {
	srv, web, chatFake := loginServer(t)
	w := srv.World("default")
	srv.Deliver("default", chat.Message{Network: "tw", Channel: "somestreamer", Nick: "bob", Account: "1234", Text: "!rpg"})
	if _, ok := w.Game.HeroLevel("twitch|1234"); !ok {
		t.Fatal("twitch chat didn't make a hero under twitch|1234")
	}

	c, csrf := signInBrowser(t, web)
	me, _ := c.Get(web.URL + "/login/me")
	body, _ := io.ReadAll(me.Body)
	me.Body.Close()
	if !strings.Contains(string(body), `"account":"twitch|1234"`) {
		t.Fatalf("me = %s", body)
	}

	// bob also idled on the chat network.
	srv.Deliver("default", chat.Message{Network: "chat", Channel: "#idle", Nick: "bob", Text: "!rpg"})
	req, _ := http.NewRequest(http.MethodPost, web.URL+"/login/code", nil)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var code struct{ Code string }
	_ = json.NewDecoder(resp.Body).Decode(&code)
	resp.Body.Close()

	dm := func(text string) {
		srv.Deliver("default", chat.Message{Network: "chat", Channel: "bob", Nick: "bob", Text: text, Private: true})
	}
	dm("!link " + code.Code)
	if !strings.Contains(chatFake.saidTo("bob"), "confirm") {
		t.Fatalf("no confirm prompt: %s", chatFake.saidTo("bob"))
	}
	dm("!link " + code.Code + " confirm")
	if got := w.accounts.Resolve("chat", "", "bob"); got != "twitch|1234" {
		t.Fatalf("chat bob resolves to %q; said %s", got, chatFake.saidTo("bob"))
	}
	top, _ := w.Store.ZTop(context.Background(), "rpg:lvl", 10)
	for _, e := range top {
		if e.Member == "chat|bob" {
			t.Fatal("the merged-away chat hero is still on the board")
		}
	}
}

// Stop the server, start another on the same SQLite file: the hero is where
// they were and the browser is still signed in.
func TestSQLiteSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "questwright.db")
	onDisk := func(c *Config) { c.Store = StoreConfig{SQLitePath: path, set: true} }

	first, web, _ := loginServer(t, onDisk)
	first.Deliver("default", chat.Message{Network: "tw", Channel: "somestreamer", Nick: "bob", Account: "1234", Text: "!rpg"})
	g := first.World("default").Game
	for range 3 {
		g.Tick()
	}
	ctx := context.Background()
	before, found := game.ReadChar(ctx, first.World("default").Store, "twitch|1234")
	if !found {
		t.Fatal("no hero")
	}
	c, _ := signInBrowser(t, web)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, web2, _ := loginServer(t, onDisk)
	after, found := game.ReadChar(ctx, second.World("default").Store, "twitch|1234")
	if !found || !reflect.DeepEqual(before, after) {
		t.Errorf("hero after restart = %+v, %v; want %+v", after, found, before)
	}
	if lvl, ok := second.World("default").Game.HeroLevel("twitch|1234"); !ok || lvl != before.Level {
		t.Errorf("level after restart = %d, %v; want %d", lvl, ok, before.Level)
	}
	me, err := c.Get(web2.URL + "/login/me") // both are 127.0.0.1, so the cookie goes along
	if err != nil {
		t.Fatal(err)
	}
	defer me.Body.Close()
	if body, _ := io.ReadAll(me.Body); !strings.Contains(string(body), `"account":"twitch|1234"`) {
		t.Errorf("signed out by the restart: %s", body)
	}
}

func TestRegisterClosedWhenLoginOn(t *testing.T) {
	srv, _, chatFake := loginServer(t)
	srv.Deliver("default", chat.Message{Network: "chat", Channel: "al", Nick: "al", Text: "!register al pw", Private: true})
	if !strings.Contains(chatFake.saidTo("al"), "/login") {
		t.Fatalf("reply = %q", chatFake.saidTo("al"))
	}
}

func TestNoLoginRoutesWithoutLogin(t *testing.T) {
	setConnEnv(t)
	srv := connServer(t, "memory", "http://127.0.0.1:1")
	if srv.Login() != nil {
		t.Fatal("login built without login config")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/login without login = %d", rec.Code)
	}
}

func TestLoginConfigValidation(t *testing.T) {
	base := "store: memory\nworlds: [{id: main}]\n"
	cases := map[string]string{
		"unknown platform": base + "http: {public_url: https://x}\nconnections: {secrets_key_env: K}\nlogin: {providers: {myspace: {client_id: a, client_secret_env: B}}}\n",
		"no key":           base + "http: {public_url: https://x}\nlogin: {providers: {twitch: {client_id: a, client_secret_env: B}}}\n",
		"no public url":    base + "connections: {secrets_key_env: K}\nlogin: {providers: {twitch: {client_id: a, client_secret_env: B}}}\n",
		"no client id":     base + "http: {public_url: https://x}\nconnections: {secrets_key_env: K}\nlogin: {providers: {twitch: {client_secret_env: B}}}\n",
	}
	for name, y := range cases {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: config accepted", name)
		}
	}
	cfg, err := Parse([]byte(base + "http: {public_url: https://x/}\nconnections: {secrets_key_env: K}\nlogin: {providers: {discord: {client_id: a, client_secret_env: B}}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Login.Providers["discord"]; p.AuthURL != "https://discord.com/oauth2/authorize" || p.APIURL != "https://discord.com" {
		t.Fatalf("defaults = %+v", p)
	}
}
