package server

import (
	"context"
	"encoding/json"
	"errors"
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
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/store"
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

// An IRC nick that leaves a Twitch account stops playing its hero there and
// then, though it never left the channel. So does the Twitch side, with its
// browser and stream still open.
func TestUnlinkEndToEnd(t *testing.T) {
	srv, web, chatFake := loginServer(t)
	w := srv.World("default")
	const hero = "twitch|1234"
	tw := func(text string, private bool) {
		srv.Deliver("default", chat.Message{Network: "tw", Channel: "somestreamer", Nick: "bob", Account: "1234", Text: text, Private: private})
	}
	irc := func(text string, private bool) {
		srv.Deliver("default", chat.Message{Network: "chat", Channel: "#idle", Nick: "bob", Text: text, Private: private})
	}
	tw("!rpg", false)
	c, csrf := signInBrowser(t, web)
	link := func() {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, web.URL+"/login/code", nil)
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Accept", "application/json")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var code struct{ Code string }
		_ = json.NewDecoder(resp.Body).Decode(&code)
		irc("!link "+code.Code, true)
		irc("!rpg", false)
		if got := w.accounts.Resolve("chat", "", "bob"); got != hero {
			t.Fatalf("chat bob is %q; said %s", got, chatFake.saidTo("bob"))
		}
	}
	ttl := func() int64 {
		s, _ := w.Store.HGetAll(t.Context(), "rpg:p:"+hero)
		return s["ttl"]
	}

	link()
	irc("!unlink", true)
	before := ttl()
	irc("just talking", false) // costs time in classic
	if got := ttl(); got != before {
		t.Errorf("the nick that left still moves the hero: ttl %d, was %d", got, before)
	}

	link()
	stream, err := c.Get(web.URL + "/w/default/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	tw("!unlink", true)
	if _, err := io.ReadAll(stream.Body); err != nil { // returns once the stream is cut
		t.Fatal(err)
	}
	me, err := c.Get(web.URL + "/w/default/api/me")
	if err != nil {
		t.Fatal(err)
	}
	defer me.Body.Close()
	if body, _ := io.ReadAll(me.Body); !strings.Contains(string(body), `"hero":null`) {
		t.Errorf("the browser that left still sees a hero: %s", body)
	}
	before = ttl()
	tw("just talking", false)
	if got := ttl(); got != before {
		t.Errorf("the Twitch side still moves the hero: ttl %d, was %d", got, before)
	}
	tw("!rpg", false)
	if lvl, ok := w.Game.HeroLevel(hero + "#2"); !ok || lvl != 0 {
		t.Error("the Twitch side can't start again")
	}
	if got := w.accounts.Resolve("chat", "", "bob"); got != hero {
		t.Errorf("the nick that stayed is %q", got)
	}
}

// A hero a link retired is back on the board as soon as its identity is
// unlinked, at the level it had.
func TestUnlinkBringsARetiredHeroBack(t *testing.T) {
	srv, web, chatFake := loginServer(t)
	w := srv.World("default")
	board := func() map[string]int64 {
		top, _ := w.Store.ZTop(t.Context(), "rpg:lvl", 10)
		out := map[string]int64{}
		for _, e := range top {
			out[e.Member] = e.Score
		}
		return out
	}
	irc := func(text string, private bool) {
		srv.Deliver("default", chat.Message{Network: "chat", Channel: "#idle", Nick: "bob", Text: text, Private: private})
	}
	srv.Deliver("default", chat.Message{Network: "tw", Channel: "somestreamer", Nick: "bob", Account: "1234", Text: "!rpg"})
	irc("!rpg", false)
	for key, lvl := range map[string]int64{"twitch|1234": 9, "chat|bob": 4} {
		_ = w.Store.HSet(t.Context(), "rpg:p:"+key, "level", lvl)
		_, _ = w.Store.ZIncr(t.Context(), "rpg:lvl", key, lvl)
	}
	signInBrowser(t, web)
	code, _, err := w.accounts.NewLinkCode(t.Context(), "twitch|1234", "twitch|1234")
	if err != nil {
		t.Fatal(err)
	}
	irc("!link "+code+" confirm", true)
	irc("!rpg", false)
	if got := board(); len(got) != 1 {
		t.Fatalf("the board has %v; said %s", got, chatFake.saidTo("bob"))
	}

	irc("!unlink", true)

	if got := board(); got["chat|bob"] != 4 || got["twitch|1234"] != 9 {
		t.Errorf("the board has %v; want both heroes at their own levels", got)
	}
	if !w.Game.IsOnline("chat|bob") {
		t.Error("bob is still in the channel, but the hero isn't online")
	}
}

// A tab left open while its account is merged into another shows the wrong hero
// from then on, so it's cut and has to ask again whose it is.
func TestLinkCutsTheMergedAccountsStreams(t *testing.T) {
	srv, web, _ := loginServer(t)
	w := srv.World("default")
	say := func(nick, text string, private bool) {
		srv.Deliver("default", chat.Message{Network: "chat", Channel: "#idle", Nick: nick, Text: text, Private: private})
	}
	c, _ := signInBrowser(t, web) // twitch|1234
	stream, err := c.Get(web.URL + "/w/default/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	say("ann", "!rpg", false)
	_ = w.Store.HSet(t.Context(), "rpg:p:chat|ann", "level", 5)
	code, _, err := w.accounts.NewLinkCode(t.Context(), "twitch|1234", "twitch|1234")
	if err != nil {
		t.Fatal(err)
	}
	say("ann", "!link "+code+" confirm", true)
	if got := w.accounts.Resolve("tw", "1234", "bob"); got != "chat|ann" {
		t.Fatalf("twitch is on %q; want ann's hero to have won", got)
	}

	cut := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, stream.Body)
		close(cut)
	}()
	select {
	case <-cut:
	case <-time.After(5 * time.Second):
		t.Error("the merged account's stream is still open")
	}
}

// failsOn is a store that can't write the keys bad says yes to.
type failsOn struct {
	store.Store
	bad func(key, field string) bool
}

func (s failsOn) HSet(ctx context.Context, key, field string, v int64) error {
	if s.bad(key, field) {
		return errors.New("store down")
	}
	return s.Store.HSet(ctx, key, field, v)
}

// A hero in a world that isn't running can only retire later, off a note. When
// that note can't be written, the link has to know it isn't finished.
func TestLinkIsKeptUntilAStoppedWorldsHeroIsNoted(t *testing.T) {
	srv, _, _ := loginServer(t)
	ctx := t.Context()
	must(t, srv.AddWorld(ctx, WorldSpec{ID: "extra"}))
	accounts, extra := srv.World("default").accounts, srv.World("extra")
	for key, lvl := range map[string]int64{"chat|ann": 2, "chat|zed": 9} {
		extra.Game.Enlist(key, "chat", key)
		must(t, extra.Store.HSet(ctx, "rpg:p:"+key, "level", lvl))
	}
	must(t, srv.RemoveWorld(ctx, "extra"))
	acct, err := accounts.SignIn(ctx, "chat|zed", "zed")
	must(t, err)
	p, err := accounts.PlanLink(ctx, acct, "chat|ann")
	must(t, err)

	good := srv.base
	srv.base = failsOn{good, func(key, _ string) bool { return key == mergedHeroesKey("extra") }}
	if err := accounts.Link(ctx, p); err == nil {
		t.Error("the link says it's done, but ann's hero will be back")
	}
	srv.base = good
	must(t, srv.AddWorld(ctx, WorldSpec{ID: "extra"}))
	_, err = accounts.SignIn(ctx, "chat|someone", "someone") // any change finishes it
	must(t, err)
	if onBoard(t, srv.World("extra"), "chat|ann") {
		t.Error("ann's hero is back on the board")
	}
	if got := accounts.Resolve("chat", "", "ann"); got != acct {
		t.Errorf("ann is on %q; want %q", got, acct)
	}
}

// unreadable is a store where key can't be read.
type unreadable struct {
	store.Store
	key string
}

func (s unreadable) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if strings.HasSuffix(key, s.key) {
		return nil, errors.New("store down")
	}
	return s.Store.HGetAll(ctx, key)
}

// Zed's hero is the stronger one, in a world whose heroes can't be read.
func TestLinkDoesntGuessWhichHeroesThereAre(t *testing.T) {
	srv, _, _ := loginServer(t)
	ctx := t.Context()
	w := srv.World("default")
	for key, lvl := range map[string]int64{"chat|ann": 2, "chat|zed": 9} {
		w.Game.Enlist(key, "chat", key)
		must(t, w.Store.HSet(ctx, "rpg:p:"+key, "level", lvl))
	}
	acct, err := w.accounts.SignIn(ctx, "chat|zed", "zed")
	must(t, err)
	good := srv.base
	srv.base = unreadable{good, "rpg:p:chat|zed"}
	if p, err := w.accounts.PlanLink(ctx, acct, "chat|ann"); !errors.Is(err, account.ErrHeroesUnread) {
		t.Errorf("planned %+v, %v", p, err)
	}
	srv.base = good
	if p, err := w.accounts.PlanLink(ctx, acct, "chat|ann"); err != nil || p.Survivor != "chat|zed" {
		t.Errorf("planned %+v, %v", p, err)
	}
}
