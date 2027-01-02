package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/store"
	"github.com/castwright/questwright/store/sqlite"
)

// platforms is the sign-in, "who am I" and revoke side of Twitch, YouTube and
// Kick. A code is "ID name", and that's who its token belongs to.
type platforms struct {
	*httptest.Server
	mu      sync.Mutex
	issued  int
	revoked []string          // "platform ID"
	down    bool              // revoking fails
	person  string            // whoever's at the keyboard on the platform's own sign-in page
	slow    func()            // run while a code is being traded, if set
	stuck   func()            // and before answering a revoke
	brief   bool              // tokens run out at once
	live    map[string]string // "platform ID" → the refresh token that works. Using it gets a new one
}

func newPlatforms(t *testing.T) *platforms {
	p := &platforms{live: map[string]string{}}
	who := func(r *http.Request) (id, name string) {
		f := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "/")
		return f[1], f[2]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{platform}/authorize", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		q := r.URL.Query()
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {p.person}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("POST /{platform}/token", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.issued++
		n, slow := p.issued, p.slow
		p.mu.Unlock()
		if slow != nil {
			slow()
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		id, name, ok := strings.Cut(r.PostFormValue("code"), " ")
		ok = ok && r.PostFormValue("code_verifier") != ""
		if was := r.PostFormValue("refresh_token"); was != "" {
			f := strings.Split(was, "/")
			id, name = f[2], f[3]
			ok = p.live[r.PathValue("platform")+" "+id] == was
		}
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		access, lasts := fmt.Sprintf("%s/%s/%s/%d", r.PathValue("platform"), id, name, n), 3600
		if p.brief {
			lasts = 1
		}
		p.live[r.PathValue("platform")+" "+id] = "refresh/" + access
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": access, "token_type": "bearer", "expires_in": lasts, "refresh_token": "refresh/" + access,
		})
	})
	mux.HandleFunc("POST /{platform}/revoke", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		stuck, down := p.stuck, p.down // as it was when we were asked: a test may move on after stuck
		p.mu.Unlock()
		if stuck != nil {
			stuck()
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		f := strings.Split(r.PostFormValue("token"), "/")
		p.revoked = append(p.revoked, f[0]+" "+f[1])
	})
	mux.HandleFunc("GET /twitch/helix/users", func(w http.ResponseWriter, r *http.Request) {
		id, name := who(r)
		_, _ = fmt.Fprintf(w, `{"data":[{"id":%q,"login":%q,"display_name":%q}]}`, id, strings.ToLower(name), name)
	})
	mux.HandleFunc("GET /youtube/youtube/v3/channels", func(w http.ResponseWriter, r *http.Request) {
		id, name := who(r)
		if name == "Broken" {
			http.Error(w, "oh no", http.StatusInternalServerError)
			return
		}
		if name == "Channelless" {
			_, _ = fmt.Fprint(w, `{"items":[]}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"items":[{"id":%q,"snippet":{"title":%q}}]}`, id, name)
	})
	mux.HandleFunc("GET /kick/public/v1/users", func(w http.ResponseWriter, r *http.Request) {
		id, name := who(r)
		_, _ = fmt.Fprintf(w, `{"data":[{"user_id":%s,"name":%q}]}`, id, name)
	})
	mux.HandleFunc("GET /kick/public/v1/channels", func(w http.ResponseWriter, r *http.Request) {
		id, name := who(r)
		_, _ = fmt.Fprintf(w, `{"data":[{"broadcaster_user_id":%s,"slug":%q}]}`, id, strings.ToLower(name))
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *platforms) revocations() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.revoked)
}

func (p *platforms) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change()
}

const studioConfig = `
store: memory
adapters:
  - {name: tw, type: twitch}
  - {name: yt, type: youtube}
  - {name: ki, type: kick}
  - {name: net, type: fake}
worlds:
  - id: default
    channels:
      - {network: net, channel: "#home"}
      - {network: tw, channel: houseband}
http:
  addr: "127.0.0.1:0"
  public_url: "%[1]s"
network: {enrollment: invite, shared_world: everyone, max_worlds: 2}
connections:
  secrets_key_env: QW_TEST_KEY
  admin_token_env: QW_TEST_ADMIN
  providers:
    twitch: {client_id: cid, client_secret_env: QW_TEST_SECRET, auth_url: "%[2]s/twitch/authorize", token_url: "%[2]s/twitch/token", api_url: "%[2]s/twitch", revoke_url: "%[2]s/twitch/revoke"}
    youtube: {client_id: cid, client_secret_env: QW_TEST_SECRET, auth_url: "%[2]s/youtube/authorize", token_url: "%[2]s/youtube/token", api_url: "%[2]s/youtube", revoke_url: "%[2]s/youtube/revoke"}
    kick: {client_id: cid, client_secret_env: QW_TEST_SECRET, auth_url: "%[2]s/kick/authorize", token_url: "%[2]s/kick/token", api_url: "%[2]s/kick", revoke_url: "%[2]s/kick/revoke"}
login:
  providers:
    twitch: {client_id: cid, client_secret_env: QW_TEST_SECRET, auth_url: "%[2]s/twitch/authorize", token_url: "%[2]s/twitch/token", api_url: "%[2]s/twitch"}
    youtube: {client_id: cid, client_secret_env: QW_TEST_SECRET, auth_url: "%[2]s/youtube/authorize", token_url: "%[2]s/youtube/token", api_url: "%[2]s/youtube"}
    kick: {client_id: cid, client_secret_env: QW_TEST_SECRET, auth_url: "%[2]s/kick/authorize", token_url: "%[2]s/kick/token", api_url: "%[2]s/kick"}
`

// flaky fails chosen writes, by how many have gone before.
type flaky struct {
	store.Store
	mu      sync.Mutex
	writes  int
	failAt  int    // fail this write, counting from 1; 0 is none
	stay    bool   // and every one after it
	during  func() // run in the next write of the studio's state
	readAt  int    // run reading before this read, counting down to 1; 0 is none
	reading func()
}

var errDisk = errors.New("disk on fire")

func (f *flaky) write() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if f.failAt > 0 && (f.writes == f.failAt || f.stay && f.writes > f.failAt) {
		return errDisk
	}
	return nil
}

func (f *flaky) set(failAt int, stay bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes, f.failAt, f.stay = 0, failAt, stay
}

func (f *flaky) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

func (f *flaky) hold(during func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.during = during
}

func (f *flaky) GetStr(ctx context.Context, key string) (string, error) {
	f.mu.Lock()
	if f.readAt > 0 {
		f.readAt--
		if f.readAt == 0 {
			reading := f.reading
			f.mu.Unlock()
			reading()
			return f.Store.GetStr(ctx, key)
		}
	}
	f.mu.Unlock()
	return f.Store.GetStr(ctx, key)
}

// onRead runs reading before the nth read of a string, and reports whether that's still to come.
func (f *flaky) onRead(n int, reading func()) (waiting func() bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readAt, f.reading = n, reading
	return func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		waiting := f.readAt > 0
		f.readAt = 0
		return waiting
	}
}

func (f *flaky) SetStr(ctx context.Context, key, value string) error {
	if key == "studio:state" {
		f.mu.Lock()
		during := f.during
		f.during = nil
		f.mu.Unlock()
		if during != nil {
			during()
		}
	}
	if err := f.write(); err != nil {
		return err
	}
	return f.Store.SetStr(ctx, key, value)
}

func (f *flaky) Del(ctx context.Context, key string) error {
	if err := f.write(); err != nil {
		return err
	}
	return f.Store.Del(ctx, key)
}

type studioRig struct {
	*network
	t   *testing.T
	web *httptest.Server
	at  *platforms
	st  *flaky
	cfg func() *Config
	h   http.Handler
}

func newStudio(t *testing.T, tweaks ...func(*Config)) *studioRig {
	t.Helper()
	setConnEnv(t)
	r := &studioRig{t: t, at: newPlatforms(t), st: &flaky{Store: store.NewMem()}}
	r.web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { r.h.ServeHTTP(w, q) }))
	t.Cleanup(r.web.Close)
	r.cfg = func() *Config {
		cfg, err := Parse(fmt.Appendf(nil, studioConfig, r.web.URL, r.at.URL))
		must(t, err)
		for _, tweak := range tweaks {
			tweak(cfg)
		}
		return cfg
	}
	must(t, r.start())
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func (r *studioRig) start() error {
	n := &network{net: newFake(), tw: &rebinder{fakeAdapter: newFake()}}
	types := fakeTypes(map[string]*fakeAdapter{"net": n.net, "yt": newFake(), "yt2": newFake(), "ki": newFake()})
	types["youtube"], types["kick"] = types["fake"], types["fake"]
	types["twitch"] = func(string, func(any) error, *slog.Logger) (adapter.Adapter, error) { return n.tw, nil }
	var err error
	if n.Server, err = newServer(r.cfg(), types, quietLog(), r.st); err != nil {
		return err
	}
	r.network, r.h = n, n.Handler()
	return nil
}

func (r *studioRig) restart() {
	r.t.Helper()
	must(r.t, r.Close())
	must(r.t, r.start())
}

// browser is someone at a computer.
type browser struct {
	*studioRig
	c    *http.Client
	csrf string
}

func (r *studioRig) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{studioRig: r, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type reply struct {
	code     int
	body     string
	location string
	header   http.Header
}

func (b *browser) do(req *http.Request) reply {
	b.t.Helper()
	resp, err := b.c.Do(req)
	must(b.t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, string(body), resp.Header.Get("Location"), resp.Header}
}

func (b *browser) get(path string) reply {
	req, _ := http.NewRequest(http.MethodGet, b.web.URL+path, nil)
	return b.do(req)
}

func (b *browser) post(path string, form ...string) reply {
	v := url.Values{"csrf": {b.csrf}}
	for i := 0; i < len(form); i += 2 {
		v.Set(form[i], form[i+1])
	}
	req, _ := http.NewRequest(http.MethodPost, b.web.URL+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

var onward = regexp.MustCompile(`<a class="btn go" href="([^"]+/authorize[^"]+)"`)

// stateOf is the state on the way to a platform, by redirect or by link.
func stateOf(p reply) string {
	at := p.location
	if m := onward.FindStringSubmatch(p.body); m != nil {
		at = html.UnescapeString(m[1])
	}
	u, _ := url.Parse(at)
	return u.Query().Get("state")
}

// signIn is /login, as the platform account "ID name".
func (b *browser) signIn(platform, who string) *browser {
	b.t.Helper()
	p := b.get("/login/" + platform)
	b.get("/login/callback?code=" + url.QueryEscape(who) + "&state=" + stateOf(p))
	var me struct{ Account, CSRF string }
	_ = json.Unmarshal([]byte(b.get("/login/me").body), &me)
	if me.Account == "" {
		b.t.Fatalf("%s isn't signed in", who)
	}
	b.csrf = me.CSRF
	return b
}

func (b *browser) account() string {
	var me struct{ Account string }
	_ = json.Unmarshal([]byte(b.get("/login/me").body), &me)
	return me.Account
}

// connect goes to the platform as who and comes back.
func (b *browser) connect(platform, who, world, code string) reply {
	b.t.Helper()
	p := b.post("/studio/connect", "platform", platform, "world", world, "invite", code)
	if p.code != http.StatusOK {
		return p
	}
	return b.get("/studio/callback?code=" + url.QueryEscape(who) + "&state=" + stateOf(p))
}

func (b *browser) mustConnect(platform, who, world, code string) *browser {
	b.t.Helper()
	if p := b.connect(platform, who, world, code); p.code != http.StatusSeeOther || p.location != "/studio?done=connected" {
		b.t.Fatalf("connecting %s = %d %s %s", who, p.code, p.location, text(p.body))
	}
	return b
}

var tags = regexp.MustCompile(`(?s)<style>.*?</style>|<[^>]*>`)

func text(page string) string {
	return strings.Join(strings.Fields(tags.ReplaceAllString(page, " ")), " ")
}

var onceCode = regexp.MustCompile(`<div class="once"><code>([^<]+)</code>`)

func once(t *testing.T, p reply) string {
	t.Helper()
	m := onceCode.FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("nothing to copy in %d %s", p.code, text(p.body))
	}
	return m[1]
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// operator is a browser that's shown the admin token.
func (r *studioRig) operator() *browser {
	r.t.Helper()
	b := r.browser()
	if p := b.post("/studio/invites/enter", "admin", "let-me-in"); p.code != http.StatusSeeOther {
		r.t.Fatalf("the admin token = %d", p.code)
	}
	b.csrf = csrfField.FindStringSubmatch(b.get("/studio/invites").body)[1]
	return b
}

func (r *studioRig) invite() string {
	r.t.Helper()
	return once(r.t, r.operator().post("/studio/invites", "note", "someone", "days", "7"))
}

// consistent checks nobody's half enrolled: every streamer's channel has a grant,
// every grant has a channel, and no world made for a streamer is empty.
func (r *studioRig) consistent(when string) {
	r.t.Helper()
	ctx := r.t.Context()
	for _, w := range r.Worlds() {
		if w.Founder != "" && len(w.Channels) == 0 {
			r.t.Errorf("%s: %s is an orphan", when, w.ID)
		}
	}
	for adapter, names := range map[string][]string{"tw": {"ann", "bob", "newann"}, "yt": {"UCannieannieannieanniean"}, "ki": {"ann"}} {
		for _, name := range names {
			_, has, err := r.vault.Get(ctx, connections.ChannelKey(adapter, name))
			must(r.t, err)
			_, bound := r.Channel(adapter, name)
			if bound != has {
				r.t.Errorf("%s: %s/%s bound is %v, but having a grant is %v", when, adapter, name, bound, has)
			}
		}
	}
}

func (r *studioRig) worldOf(adapter, channel string) string {
	c, _ := r.Channel(adapter, channel)
	return c.World
}

func TestStudioIsOffByDefault(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network = NetworkConfig{} })
	for _, path := range []string{"/studio", "/studio/", "/studio/invites", "/studio/callback"} {
		if p := r.browser().get(path); p.code != http.StatusNotFound {
			t.Errorf("%s = %d; want 404", path, p.code)
		}
	}
	if r.World("everyone") != nil {
		t.Error("made the shared world with enrollment off")
	}
}

func TestStudioHeaders(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("twitch", "1 Ann")
	for name, p := range map[string]reply{
		"signed out": r.browser().get("/studio"), "signed in": ann.get("/studio"),
		"refused": ann.post("/studio/leave"), "invites": r.operator().get("/studio/invites"), "missing": ann.get("/studio/nope"),
	} {
		csp := p.header.Get("Content-Security-Policy")
		if p.header.Get("Cache-Control") != "no-store" || p.header.Get("X-Frame-Options") != "DENY" || !strings.Contains(csp, "frame-ancestors 'none'") ||
			!strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: headers = %v", name, p.header)
		}
		if strings.Contains(p.body, "<script") || strings.Contains(p.body, " style=") || strings.Contains(p.body, " onclick") {
			t.Errorf("%s has something inline", name)
		}
	}
}

// Every platform, both kinds of world, and the settings.
func TestStudioEnrollment(t *testing.T) {
	r := newStudio(t)
	if p := r.browser().get("/studio"); p.code != 200 || !strings.Contains(p.body, `/login/twitch?next=/studio`) {
		t.Fatalf("signed out = %d %s", p.code, text(p.body))
	}
	ann := r.browser().signIn("twitch", "1 Ann")
	code := r.invite()
	if p := ann.connect("twitch", "1 Ann", "own", strings.ToLower(strings.ReplaceAll(code, "-", " "))); p.code != http.StatusSeeOther {
		t.Fatalf("a code typed their way = %d %s", p.code, text(p.body))
	}
	r.consistent("ann's own world")
	c, _ := r.Channel("tw", "ann")
	if c.World != "ann" || c.ID != "1" || c.Title != "Ann" || c.Owner != ann.account() {
		t.Fatalf("ann's channel = %+v", c)
	}
	nudges := r.tw.nudged()
	ann.mustConnect("twitch", "1 Ann", "own", "")
	if r.tw.nudged() == nudges {
		t.Error("connecting again didn't start the channel over with its new grant")
	}
	// They're in, so no more codes: link YouTube and Kick and connect them.
	ann.signIn("youtube", "UCannieannieannieanniean AnnTube").mustConnect("youtube", "UCannieannieannieanniean AnnTube", "own", "")
	ann.signIn("kick", "77 Ann").mustConnect("kick", "77 Ann", "shared", "")
	if a, b, c := r.worldOf("tw", "ann"), r.worldOf("yt", "UCannieannieannieanniean"), r.worldOf("ki", "ann"); a != "ann" || b != "ann" || c != "everyone" {
		t.Errorf("worlds = %q %q %q", a, b, c)
	}
	home := ann.get("/studio?done=connected")
	for _, want := range []string{"Connected.", "Your world: ann", "AnnTube", "Always live"} {
		if !strings.Contains(home.body, want) {
			t.Errorf("the page doesn't say %q: %s", want, text(home.body))
		}
	}
	if p := ann.post("/studio/world", "world", "ann", "strict", "1", "always_live", "1"); p.code != http.StatusSeeOther {
		t.Errorf("settings = %d", p.code)
	}
	if w := r.studio0("ann"); !w.Strict || !w.AlwaysLive {
		t.Errorf("settings = %+v", w)
	}
	// Switching moves the channel, and the empty world goes. Coming back finds it.
	ann.post("/studio/leave", "platform", "youtube", "channel", "UCannieannieannieanniean")
	ann.mustConnect("twitch", "1 Ann", "shared", "")
	if r.World("ann") != nil || r.worldOf("tw", "ann") != "everyone" {
		t.Errorf("after switching: world %v, ann in %q", r.World("ann"), r.worldOf("tw", "ann"))
	}
	r.consistent("switched")
	ann.mustConnect("twitch", "1 Ann", "own", "")
	if r.worldOf("tw", "ann") != "ann" {
		t.Errorf("back in %q; want the world with the old heroes", r.worldOf("tw", "ann"))
	}
	p := ann.post("/studio/world/remove", "world", "ann")
	if p.code != 200 || !strings.Contains(p.body, "https://www.twitch.tv/settings/connections") {
		t.Errorf("removing = %d %s", p.code, text(p.body))
	}
	if r.World("ann") != nil || r.worldOf("tw", "ann") != "" || r.worldOf("ki", "ann") != "everyone" {
		t.Error("removing the world should take out what's in it and nothing else")
	}
	r.consistent("removed")
	if got := r.at.revocations(); !slices.Contains(got, "twitch 1") || !slices.Contains(got, "youtube UCannieannieannieanniean") {
		t.Errorf("revoked %v", got)
	}
}

func (r *studioRig) studio0(id string) WorldInfo {
	for _, w := range r.Worlds() {
		if w.ID == id {
			return w
		}
	}
	return WorldInfo{}
}

// Every action, by everyone who shouldn't be able to do it. What isn't theirs
// looks exactly like what isn't there.
func TestStudioRefusesEveryoneElse(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", r.invite())
	bob := r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "shared", r.invite())
	outsider := r.browser().signIn("twitch", "3 Cat")
	actions := []struct {
		path        string
		anns, bobs  []string // a form for what's theirs
		guess       []string // and for what isn't there
		success     int
		aliveUnless bool
	}{
		{path: "/studio/leave", anns: []string{"platform", "twitch", "channel", "ann"}, bobs: []string{"platform", "twitch", "channel", "bob"}, guess: []string{"platform", "twitch", "channel", "zed"}},
		{path: "/studio/world", anns: []string{"world", "ann", "strict", "1"}, guess: []string{"world", "zed", "strict", "1"}},
		{path: "/studio/world", bobs: []string{"world", "everyone", "strict", "1"}, guess: []string{"world", "default", "strict", "1"}},
		{path: "/studio/world/remove", anns: []string{"world", "ann"}, guess: []string{"world", "zed"}},
		{path: "/studio/world/remove", bobs: []string{"world", "everyone"}, guess: []string{"world", "default"}},
		{path: "/studio/token", anns: []string{"world", "ann"}, guess: []string{"world", "zed"}},
	}
	before := fmt.Sprintf("%+v", r.Worlds())
	unchanged := func(what string) {
		t.Helper()
		if now := fmt.Sprintf("%+v", r.Worlds()); now != before {
			t.Fatalf("%s changed something:\n%s\n%s", what, before, now)
		}
	}
	for _, a := range actions {
		for who, b := range map[string]*browser{"bob": bob, "an outsider": outsider} {
			theirs, guess := b.post(a.path, append(a.anns, "x", "")...), b.post(a.path, a.guess...)
			if a.anns == nil { // shared and config worlds are nobody's to change
				theirs = b.post(a.path, a.bobs...)
			}
			if theirs.code != http.StatusNotFound || theirs.code != guess.code || theirs.body != guess.body {
				t.Errorf("%s as %s: %d; and for a guess %d. Want the same 404", a.path, who, theirs.code, guess.code)
			}
		}
		own := a.anns
		owner := ann
		if own == nil {
			own, owner = a.bobs, bob
		}
		out := r.browser()
		out.csrf = owner.csrf
		if p := out.post(a.path, own...); p.code != http.StatusUnauthorized {
			t.Errorf("%s signed out = %d; want 401", a.path, p.code)
		}
		for _, bad := range []string{"", "nope", bob.csrf + "x"} {
			if p := owner.post(a.path, append(slices.Clone(own), "csrf", bad)...); p.code != http.StatusForbidden {
				t.Errorf("%s with CSRF token %q = %d; want 403", a.path, bad, p.code)
			}
		}
		if p := owner.get(a.path); p.code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d; want 405", a.path, p.code)
		}
		unchanged(a.path)
	}
	for name, p := range map[string]reply{
		"signed out": r.browser().post("/studio/connect", "platform", "twitch"),
		"no csrf":    ann.post("/studio/connect", "platform", "twitch", "csrf", ""),
		"irc":        ann.post("/studio/connect", "platform", "net"),
	} {
		if p.code < 400 || p.code >= 500 {
			t.Errorf("connect, %s = %d", name, p.code)
		}
	}
	unchanged("connecting badly")
	if body := bob.get("/studio").body; strings.Contains(body, "Ann") || strings.Contains(body, "/w/ann") {
		t.Error("bob's page mentions ann's things")
	}
}

// The channel is whoever the platform says it is, whatever the browser says.
func TestStudioChannelComesFromThePlatform(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann")
	start := func(b *browser, form ...string) reply {
		return b.post("/studio/connect", append([]string{"platform", "twitch", "world", "shared"}, form...)...)
	}
	p := start(ann, "channel", "bob", "id", "2", "title", "Bob")
	got := ann.get("/studio/callback?code=1+Ann&channel=bob&id=2&platform=kick&state=" + stateOf(p))
	if got.code != http.StatusSeeOther || r.worldOf("tw", "ann") != "everyone" || r.worldOf("tw", "bob") != "" {
		t.Fatalf("forged fields: %d, ann in %q, bob in %q", got.code, r.worldOf("tw", "ann"), r.worldOf("tw", "bob"))
	}
	// Someone else's channel, granted by them, from ann's browser.
	p = start(ann)
	if got = ann.get("/studio/callback?code=2+Bob&state=" + stateOf(p)); got.code != http.StatusForbidden || r.worldOf("tw", "bob") != "" {
		t.Errorf("bob's channel in ann's name = %d %s", got.code, text(got.body))
	}
	if !slices.Contains(r.at.revocations(), "twitch 2") {
		t.Error("kept a grant nothing uses")
	}
	r.consistent("refused")

	// The way back only works in the browser, and for the account, that left.
	bob := r.browser().signIn("twitch", "2 Bob")
	p = start(bob)
	state := stateOf(p)
	if got := ann.get("/studio/callback?code=2+Bob&state=" + state); got.code != http.StatusBadRequest {
		t.Errorf("another browser = %d", got.code)
	}
	if got := bob.get("/studio/callback?code=2+Bob&state=wrong"); got.code != http.StatusBadRequest {
		t.Errorf("wrong state = %d", got.code)
	}
	if got := bob.get("/studio/callback?code=2+Bob&state=" + state); got.code != http.StatusBadRequest {
		t.Errorf("a second try = %d", got.code)
	}
	p = start(bob)
	bob.post("/logout")
	if got := bob.get("/studio/callback?code=2+Bob&state=" + stateOf(p)); got.code != http.StatusForbidden {
		t.Errorf("signed out half way = %d", got.code)
	}
	p = start(bob.signIn("twitch", "2 Bob"))
	bob.post("/logout")
	bob.signIn("twitch", "3 Cat")
	if got := bob.get("/studio/callback?code=3+Cat&state=" + stateOf(p)); got.code != http.StatusForbidden || r.worldOf("tw", "cat") != "" {
		t.Errorf("someone else by the time they're back = %d", got.code)
	}
	if got := bob.get("/studio/callback?error=access_denied&state=" + stateOf(start(bob))); got.code != http.StatusBadRequest {
		t.Errorf("declined = %d", got.code)
	}
	if r.worldOf("tw", "bob") != "" {
		t.Error("bob got in")
	}
	// A channel in the config is the operator's.
	house := r.browser().signIn("twitch", "9 HouseBand")
	if got := house.connect("twitch", "9 HouseBand", "shared", ""); got.code != http.StatusConflict || r.worldOf("tw", "houseband") != "default" {
		t.Errorf("the config's channel = %d", got.code)
	}
	if _, has, _ := r.vault.Get(t.Context(), connections.ChannelKey("tw", "houseband")); has {
		t.Error("left a grant on the config's channel")
	}
}

// A channel follows the platform identity that enrolled it: into a merged
// account, and out to whoever signs in with it once it's unlinked. That's so
// whichever identity the account happens to be named after.
func TestStudioSaysTheresNoYouTubeChannel(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("youtube", "UCannieannieannieanniean AnnTube")
	p := ann.connect("youtube", "UCother Channelless", "own", r.invite())
	if p.code != http.StatusBadGateway || !strings.Contains(text(p.body), "that Google account has no YouTube channel") {
		t.Errorf("%d %s", p.code, text(p.body))
	}
}

// What a viewer reads is never the raw error.
func TestStudioFailedLookupSaysSomethingPlain(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("youtube", "UCannieannieannieanniean AnnTube")
	p := ann.connect("youtube", "UCother Broken", "own", r.invite())
	if got := text(p.body); p.code != http.StatusBadGateway || !strings.Contains(got, "channel is yours. Try again.") || strings.Contains(got, "answered") {
		t.Errorf("%d %s", p.code, got)
	}
}

func TestStudioFollowsTheIdentity(t *testing.T) {
	for name, first := range map[string]string{"named after the channel's identity": "twitch", "named after another": "youtube"} {
		t.Run(name, func(t *testing.T) {
			r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
			ann := r.browser()
			if first == "twitch" {
				ann.signIn("twitch", "id-ann Ann").signIn("youtube", "UCannieannieannieanniean AnnTube")
			} else {
				ann.signIn("youtube", "UCannieannieannieanniean AnnTube").signIn("twitch", "id-ann Ann")
			}
			ann.mustConnect("twitch", "id-ann Ann", "own", "").mustConnect("youtube", "UCannieannieannieanniean AnnTube", "shared", "")
			token := once(t, ann.post("/studio/token", "world", "ann"))
			if code, _, _ := getOverlay(t, r.web, "ann", token); code != http.StatusOK {
				t.Fatalf("the token = %d", code)
			}

			unlink(r.network, "ann")
			tube := r.browser().signIn("youtube", "UCannieannieannieanniean AnnTube")
			for path, form := range map[string][]string{
				"/studio/leave":        {"platform", "twitch", "channel", "ann"},
				"/studio/world":        {"world", "ann", "strict", "1"},
				"/studio/world/remove": {"world", "ann"},
				"/studio/token":        {"world", "ann"},
			} {
				if p := tube.post(path, form...); p.code != http.StatusNotFound {
					t.Errorf("whoever stayed on the account: %s = %d; want 404", path, p.code)
				}
			}
			if body := tube.get("/studio").body; strings.Contains(body, "Your world") || !strings.Contains(body, "<strong>AnnTube") {
				t.Errorf("whoever stayed on the account sees: %s", text(body))
			}
			if code, _, _ := getOverlay(t, r.web, "ann", token); code != http.StatusUnauthorized {
				t.Errorf("the old account's token = %d; want 401", code)
			}

			proof := r.browser().signIn("twitch", "id-ann Ann")
			if body := proof.get("/studio").body; !strings.Contains(body, "Your world: ann") || strings.Contains(body, "<strong>AnnTube") {
				t.Errorf("whoever holds the Twitch account sees: %s", text(body))
			}
			if p := proof.post("/studio/leave", "platform", "twitch", "channel", "ann"); p.code != 200 || r.worldOf("tw", "ann") != "" {
				t.Errorf("taking it out = %d", p.code)
			}
			if r.worldOf("yt", "UCannieannieannieanniean") != "everyone" {
				t.Error("the other account's channel went too")
			}
			r.consistent("left")
		})
	}
}

// Unlinking on the web says which channels and worlds go, and then they do.
func TestStudioWebUnlink(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("youtube", tube+" AnnTube").signIn("twitch", "id-ann Ann")
	ann.mustConnect("twitch", "id-ann Ann", "own", "").mustConnect("youtube", tube+" AnnTube", "shared", "")
	r.browser().signIn("twitch", "id-bob Bob").mustConnect("twitch", "id-bob Bob", "shared", "")
	token := once(t, ann.post("/studio/token", "world", "ann"))

	asked := ann.post("/login/unlink", "id", "twitch|id-ann")
	for _, want := range []string{"Ann on Twitch, playing in ann", "The world ann", "stream token stops working</strong> in ann"} {
		if !strings.Contains(asked.body, want) {
			t.Errorf("the page doesn't say %q: %s", want, text(asked.body))
		}
	}
	for _, not := range []string{"AnnTube", "Bob", "default"} {
		if strings.Contains(asked.body, not) {
			t.Errorf("%q isn't going anywhere: %s", not, text(asked.body))
		}
	}
	if code, _, _ := getOverlay(t, r.web, "ann", token); code != http.StatusOK {
		t.Fatalf("after only asking, the token = %d", code)
	}

	if p := ann.unlink("twitch|id-ann"); p.code != http.StatusOK {
		t.Fatalf("unlinking = %d %s", p.code, text(p.body))
	}
	if code, _, _ := getOverlay(t, r.web, "ann", token); code != http.StatusUnauthorized {
		t.Errorf("the old account's token = %d; want 401", code)
	}
	if p := ann.post("/studio/world/remove", "world", "ann"); p.code != http.StatusNotFound {
		t.Errorf("whoever stayed on the account removes the world: %d", p.code)
	}
	if body := r.browser().signIn("twitch", "id-ann Ann").get("/studio").body; !strings.Contains(body, "Your world: ann") {
		t.Errorf("whoever signs in with it next sees: %s", text(body))
	}
	r.consistent("unlinked")
}

var seenField = regexp.MustCompile(`name="seen" value="([0-9a-f]+)"`)

// unlink takes an identity off the account, by way of the page that asks first.
func (b *browser) unlink(ident string) reply {
	b.t.Helper()
	asked := b.post("/login/unlink", "id", ident)
	m := seenField.FindStringSubmatch(asked.body)
	if m == nil {
		b.t.Fatalf("asking to unlink %s = %d %s", ident, asked.code, text(asked.body))
	}
	return b.post("/login/unlink", "id", ident, "confirm", "1", "seen", m[1])
}

// tokens is how many stream tokens the store has.
func (r *studioRig) tokens() int {
	r.t.Helper()
	blob, err := r.base.GetStr(r.t.Context(), worldsKey)
	must(r.t, err)
	return strings.Count(blob, `"hash"`)
}

// Whoever leaves an account may have copied its stream tokens.
func TestStudioTokensStopWhenSomeoneLeaves(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	for name, leave := range map[string]func(r *studioRig, owner *browser){
		"on the web": func(_ *studioRig, owner *browser) { owner.unlink("youtube|" + tube) },
		"in chat": func(r *studioRig, _ *browser) {
			r.World("default").accounts.Handle(chat.Message{Network: "yt", Channel: tube, Nick: "Mal", Account: tube, Text: "!unlink", Private: true})
		},
	} {
		for _, joined := range []string{"before", "after"} {
			t.Run(name+", joined "+joined+" it was made", func(t *testing.T) {
				r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
				owner := r.browser().signIn("twitch", "1 Ann")
				var mal *browser
				join := func() {
					owner.signIn("youtube", tube+" Mal")
					mal = r.browser().signIn("youtube", tube+" Mal")
				}
				if joined == "before" {
					join()
				}
				owner.mustConnect("twitch", "1 Ann", "shared", "")
				token := once(t, owner.post("/studio/token", "world", "everyone"))
				if joined == "after" {
					join()
				}
				if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusOK {
					t.Fatalf("the token = %d", code)
				}
				r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "shared", "")
				bob := once(t, r.browser().signIn("twitch", "2 Bob").post("/studio/token", "world", "everyone"))

				leave(r, owner)
				if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusUnauthorized {
					t.Errorf("the token = %d after they left; want 401", code)
				}
				if p := mal.post("/studio/token", "world", "everyone"); p.code == http.StatusOK {
					t.Error("they made another")
				}
				again := once(t, owner.post("/studio/token", "world", "everyone"))
				for i := 0; r.tokens() != 2; i++ {
					if i > 200 {
						t.Fatalf("%d tokens in the store; want the new one and bob's", r.tokens())
					}
					time.Sleep(10 * time.Millisecond)
				}
				r.restart()
				for who, want := range map[string]int{token: http.StatusUnauthorized, again: http.StatusOK, bob: http.StatusOK} {
					if code, _, _ := getOverlay(t, r.web, "everyone", who); code != want {
						t.Errorf("after a restart a token = %d; want %d", code, want)
					}
				}
			})
		}
	}
}

// Whichever read fails while somebody's unlinked, the account's token stops and
// nobody else's does. The account it was made on has since become part of another.
func TestStudioFailedReadStillStopsTokens(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	for at := 1; ; at++ {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
		tokens := map[string]string{}
		for _, who := range []string{"1 Ann", "2 Bob"} {
			tokens[who] = once(t, r.browser().signIn("twitch", who).mustConnect("twitch", who, "shared", "").post("/studio/token", "world", "everyone"))
		}
		r.browser().signIn("youtube", tube+" Mal")
		must(t, r.World("default").Store.HSet(t.Context(), "rpg:p:youtube|"+tube, "level", 9)) // so theirs is the account that's kept
		if p := link(t, r.network, "youtube|"+tube, "twitch|1"); p.Survivor != "youtube|"+tube {
			t.Fatalf("survivor = %s", p.Survivor)
		}
		blip := &readBlip{Store: r.st.Store, at: at}
		r.st.Store = blip
		r.World("default").accounts.Handle(chat.Message{Network: "yt", Channel: tube, Nick: "Mal", Account: tube, Text: "!unlink", Private: true})
		blip.mu.Lock()
		done := blip.n < at
		blip.at = 0
		blip.mu.Unlock()
		if holder(t, r.network, "youtube|"+tube) != holder(t, r.network, "twitch|1") {
			for i := 0; r.tokens() != 1; i++ {
				if i > 200 {
					t.Fatalf("read %d failed: %d tokens in the store; want bob's", at, r.tokens())
				}
				if code, _, _ := getOverlay(t, r.web, "everyone", tokens["2 Bob"]); code == http.StatusUnauthorized {
					t.Fatalf("read %d failed: bob's token was called a bad one", at)
				}
				time.Sleep(10 * time.Millisecond)
			}
			for who, want := range map[string]int{"1 Ann": http.StatusUnauthorized, "2 Bob": http.StatusOK} {
				for i := 0; ; i++ { // bob's may be in doubt for a moment
					code, _, _ := getOverlay(t, r.web, "everyone", tokens[who])
					if code == want {
						break
					}
					if code != http.StatusServiceUnavailable || i > 200 {
						t.Fatalf("read %d failed: %s's token = %d; want %d", at, who, code, want)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}
		if done {
			if at < 5 {
				t.Fatalf("only %d reads: the test isn't seeing them", at-1)
			}
			return
		}
	}
}

// saveFails can't save the worlds while down is set.
type saveFails struct {
	store.Store
	down   atomic.Bool
	failed atomic.Int32
}

func (s *saveFails) SetStr(ctx context.Context, key, value string) error {
	if key == worldsKey && s.down.Load() {
		s.failed.Add(1)
		return errDisk
	}
	return s.Store.SetStr(ctx, key, value)
}

// A stopped token that couldn't be taken out of the store is taken out later, so a
// restart doesn't bring it back.
func TestStudioStoppedTokenLeavesTheStore(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	defer func(d time.Duration) { ownersEvery = d }(ownersEvery)
	ownersEvery = 10 * time.Millisecond
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	token := once(t, ann.post("/studio/token", "world", "everyone"))
	ann.signIn("youtube", tube+" Mal") // after it was made, so nothing in it says they were there
	st := &saveFails{Store: r.st.Store}
	r.st.Store = st
	st.down.Store(true)
	r.World("default").accounts.Handle(chat.Message{Network: "yt", Channel: tube, Nick: "Mal", Account: tube, Text: "!unlink", Private: true})
	waitFor(t, "a save to fail", func() bool { return st.failed.Load() >= 2 }) // the change, and putting it back
	ctx, stop := context.WithCancel(t.Context())
	ran := make(chan struct{})
	go func() { r.followOwners(ctx); close(ran) }()
	st.down.Store(false)
	waitFor(t, "the token to leave the store", func() bool { return r.tokens() == 0 })
	stop()
	<-ran
	r.restart()
	if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusUnauthorized {
		t.Errorf("after a restart the token = %d", code)
	}
}

// The server can stop between the unlink and taking the token out of the store.
func TestStudioTokenKnowsWhoWasThere(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	owner := r.browser().signIn("twitch", "1 Ann").signIn("youtube", tube+" Mal").mustConnect("twitch", "1 Ann", "shared", "")
	token := once(t, owner.post("/studio/token", "world", "everyone"))
	quiet := newPeople(r.base, quietLog()) // has nobody to tell
	p, err := quiet.PlanLeave(t.Context(), "twitch|1", "twitch|1", "youtube|"+tube)
	must(t, err)
	must(t, quiet.Leave(t.Context(), p))
	if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusUnauthorized {
		t.Errorf("the token = %d; want 401", code)
	}
}

// The account can be merged away at any point while it's getting a token. That's
// not a server error.
func TestStudioTokenWhileTheAccountMoves(t *testing.T) {
	sawIt := false
	for n := 1; ; n++ {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
		ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
		r.browser().signIn("twitch", "2 Bob")
		quiet := newPeople(r.base, quietLog())
		waiting := r.st.onRead(n, func() {
			p, err := quiet.PlanLink(t.Context(), "twitch|2", "twitch|1")
			must(t, err)
			must(t, quiet.Link(t.Context(), p))
		})
		p := ann.post("/studio/token", "world", "everyone")
		if waiting() {
			if n < 5 {
				t.Fatalf("only %d reads: the test isn't seeing them", n-1)
			}
			break
		}
		if p.code >= 500 {
			t.Errorf("moved at read %d: %d %s", n, p.code, text(p.body))
		}
		sawIt = sawIt || strings.Contains(p.body, "signed in differently")
	}
	if !sawIt {
		t.Error("nobody was told that they're signed in differently")
	}
}

// What they asked the studio for can still be waiting its turn when they're unlinked.
func TestStudioUnlinkedWhileWaiting(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	for path, form := range map[string][]string{
		"/studio/token":        {"world", "ann"},
		"/studio/world":        {"world", "ann", "strict", "1"},
		"/studio/leave":        {"platform", "twitch", "channel", "ann"},
		"/studio/world/remove": {"world", "ann"},
	} {
		t.Run(path, func(t *testing.T) {
			r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
			r.browser().signIn("twitch", "1 Ann").signIn("youtube", tube+" Mal").mustConnect("twitch", "1 Ann", "own", "")
			mal := r.browser().signIn("youtube", tube+" Mal")

			// Someone else's change is stuck saving, so mal's waits.
			saving, saved := make(chan struct{}), make(chan struct{})
			r.st.hold(func() { close(saving); <-saved })
			bobs := r.browser().signIn("twitch", "2 Bob")
			done := make(chan struct{})
			go func() { defer close(done); bobs.connect("twitch", "2 Bob", "shared", "") }()
			<-saving
			got := make(chan reply, 1)
			go func() { got <- mal.post(path, form...) }()
			time.Sleep(50 * time.Millisecond)
			quiet := newPeople(r.base, quietLog())
			p, err := quiet.PlanLeave(t.Context(), "twitch|1", "twitch|1", "youtube|"+tube)
			must(t, err)
			must(t, quiet.Leave(t.Context(), p))
			close(saved)
			<-done
			if p := <-got; p.code != http.StatusForbidden || !strings.Contains(p.body, "signed in differently") {
				t.Errorf("= %d %s", p.code, text(p.body))
			}
			if w := r.studio0("ann"); r.worldOf("tw", "ann") != "ann" || w.Strict || r.tokens() != 0 {
				t.Errorf("it happened anyway: %+v, %d tokens", w, r.tokens())
			}
		})
	}
}

func TestStudioRenames(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	ann.mustConnect("twitch", "1 NewAnn", "shared", "")
	if r.worldOf("tw", "ann") != "" || r.worldOf("tw", "newann") != "everyone" {
		t.Error("the new name should take over from the old one")
	}
	r.consistent("renamed")
	// Bob takes the name ann used last, before ann's been back.
	bob := r.browser().signIn("twitch", "2 NewAnn").mustConnect("twitch", "2 NewAnn", "shared", "")
	if c, _ := r.Channel("tw", "newann"); c.ID != "2" {
		t.Errorf("the channel is %+v; the platform says it's bob's", c)
	}
	if body := ann.get("/studio").body; strings.Contains(body, "NewAnn</strong>") {
		t.Error("ann still has it")
	}
	if p := bob.connect("twitch", "2 NewAnn", "shared", ""); p.code != http.StatusSeeOther {
		t.Errorf("connecting again = %d", p.code)
	}
	r.consistent("taken over")
}

func TestStudioWorldLimit(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	for i, name := range []string{"Ann", "Default"} { // the second one's name is a world already
		r.browser().signIn("twitch", fmt.Sprint(i+1, " ", name)).mustConnect("twitch", fmt.Sprint(i+1, " ", name), "own", "")
	}
	if w := r.worldOf("tw", "default"); !strings.HasPrefix(w, "default-") {
		t.Errorf("the second world is %q", w)
	}
	bob := r.browser().signIn("twitch", "3 Bob")
	if p := bob.connect("twitch", "3 Bob", "own", ""); p.code != http.StatusConflict || r.worldOf("tw", "bob") != "" {
		t.Errorf("a third world = %d; the limit's 2", p.code)
	}
	r.consistent("full")
	bob.mustConnect("twitch", "3 Bob", "shared", "")
}

func TestStudioInvites(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("twitch", "1 Ann")
	for _, bad := range []string{"", "AAAA-AAAA-AAAA-AAAA"} {
		if p := ann.connect("twitch", "1 Ann", "shared", bad); p.code != http.StatusForbidden {
			t.Errorf("code %q = %d", bad, p.code)
		}
	}
	op := r.operator()
	first := once(t, op.post("/studio/invites", "note", "<b>ann</b>", "days", "1"))
	blob, _ := r.base.GetStr(t.Context(), "studio:state")
	if strings.Contains(blob, first) || strings.Contains(blob, strings.ReplaceAll(first, "-", "")) {
		t.Error("the code is in the store")
	}
	list := op.get("/studio/invites")
	if strings.Contains(list.body, first) || strings.Contains(list.body, "<b>ann") || !strings.Contains(list.body, "&lt;b&gt;ann") {
		t.Errorf("the list = %s", text(list.body))
	}

	// Refused at the platform: the code's still good.
	p := ann.post("/studio/connect", "platform", "twitch", "world", "shared", "invite", first)
	ann.get("/studio/callback?error=access_denied&state=" + stateOf(p))
	if p := ann.connect("twitch", "2 Bob", "shared", first); p.code != http.StatusForbidden {
		t.Errorf("someone else's channel = %d", p.code)
	}
	ann.mustConnect("twitch", "1 Ann", "shared", first)
	if body := op.get("/studio/invites").body; !strings.Contains(body, "used by Ann on Twitch") {
		t.Errorf("the list = %s", text(body))
	}
	bob := r.browser().signIn("twitch", "2 Bob")
	used := bob.connect("twitch", "2 Bob", "shared", first)

	second := once(t, op.post("/studio/invites"))
	id := regexp.MustCompile(`name="id" value="([^"]+)"`).FindStringSubmatch(op.get("/studio/invites").body)[1]
	// Revoked while bob's at the platform.
	p = bob.post("/studio/connect", "platform", "twitch", "world", "own", "invite", second)
	if p := op.post("/studio/invites/revoke", "id", id); p.code != http.StatusSeeOther {
		t.Errorf("revoke = %d", p.code)
	}
	revoked := bob.get("/studio/callback?code=2+Bob&state=" + stateOf(p))
	wrong := bob.connect("twitch", "2 Bob", "shared", "nope")
	for name, p := range map[string]reply{"used": used, "revoked": revoked} {
		if p.code != http.StatusForbidden || p.body != wrong.body {
			t.Errorf("a %s code = %d %s; want the same as a wrong one", name, p.code, text(p.body))
		}
	}
	if r.worldOf("tw", "bob") != "" {
		t.Error("bob got in")
	}
	r.consistent("revoked")
	r.restart()
	if body := op.get("/studio/invites").body; !strings.Contains(body, "used by Ann on Twitch") || !strings.Contains(body, "revoked") {
		t.Error("a restart forgot what became of the codes")
	}
}

func TestStudioInvitesPageIsTheOperators(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("twitch", "1 Ann")
	op := r.operator()
	for _, path := range []string{"/studio/invites", "/studio/invites/revoke", "/studio/invites/done"} {
		if p := ann.post(path); p.code != http.StatusForbidden {
			t.Errorf("%s as a streamer = %d", path, p.code)
		}
		if p := op.post(path, "csrf", ""); p.code != http.StatusForbidden {
			t.Errorf("%s without a CSRF token = %d", path, p.code)
		}
	}
	if body := ann.get("/studio/invites").body; !strings.Contains(body, "Admin token") || strings.Contains(body, "Codes so far") {
		t.Error("a streamer sees the codes")
	}
	op.post("/studio/invites/done")
	if body := op.get("/studio/invites").body; strings.Contains(body, "Codes so far") {
		t.Error("still in after Done")
	}
	var last reply
	guesser := r.browser()
	for range 12 {
		last = guesser.post("/studio/invites/enter", "admin", "guess")
	}
	if last.code != http.StatusTooManyRequests || last.header.Get("Retry-After") == "" {
		t.Errorf("a dozen guesses = %d", last.code)
	}
	for range 12 {
		last = ann.post("/studio/connect", "platform", "twitch", "invite", "guess")
	}
	if last.code != http.StatusTooManyRequests {
		t.Errorf("a dozen codes = %d", last.code)
	}
}

// Two streamers back from the platform with one code at the same moment.
func TestStudioOneCodeLetsOneIn(t *testing.T) {
	r := newStudio(t)
	code := r.invite()
	ann, bob := r.browser().signIn("twitch", "1 Ann"), r.browser().signIn("twitch", "2 Bob")
	urls := map[*browser]string{}
	for b, who := range map[*browser]string{ann: "1+Ann", bob: "2+Bob"} {
		p := b.post("/studio/connect", "platform", "twitch", "world", "own", "invite", code)
		urls[b] = "/studio/callback?code=" + who + "&state=" + stateOf(p)
	}
	var both sync.WaitGroup
	both.Add(2)
	r.at.set(func() { r.at.slow = func() { both.Done(); both.Wait() } })
	codes := make(chan int, 2)
	for b, u := range urls {
		go func() { codes <- b.get(u).code }()
	}
	got := []int{<-codes, <-codes}
	slices.Sort(got)
	if got[0] != http.StatusSeeOther || got[1] != http.StatusForbidden {
		t.Errorf("answers = %v; want one in and one refused", got)
	}
	if (r.worldOf("tw", "ann") == "") == (r.worldOf("tw", "bob") == "") {
		t.Error("want exactly one channel")
	}
	r.consistent("one code")
}

// Every write of every change fails in turn: once, for good until the next
// change, and for good until a restart. Whatever happened, nobody ends up half
// enrolled, and a code is used if and only if someone got in on it.
func TestStudioFailuresLeaveNothingHalfDone(t *testing.T) {
	changes := map[string]struct {
		setup func(r *studioRig, ann *browser)
		do    func(ann *browser, code string) reply
	}{
		"join shared": {do: func(ann *browser, code string) reply { return ann.connect("twitch", "1 Ann", "shared", code) }},
		"taken out by the operator": {
			setup: func(r *studioRig, ann *browser) { ann.mustConnect("twitch", "1 Ann", "own", r.invite()) },
			do: func(ann *browser, _ string) reply {
				return ann.operator().post("/studio/invites/remove", "adapter", "tw", "channel", "ann", "id", "1")
			},
		},
		"join own": {do: func(ann *browser, code string) reply { return ann.connect("twitch", "1 Ann", "own", code) }},
		"switch to own": {
			setup: func(r *studioRig, ann *browser) { ann.mustConnect("twitch", "1 Ann", "shared", r.invite()) },
			do:    func(ann *browser, _ string) reply { return ann.connect("twitch", "1 Ann", "own", "") },
		},
		"switch to shared, renamed": {
			setup: func(r *studioRig, ann *browser) { ann.mustConnect("twitch", "1 Ann", "own", r.invite()) },
			do:    func(ann *browser, _ string) reply { return ann.connect("twitch", "1 NewAnn", "shared", "") },
		},
		"leave": {
			setup: func(r *studioRig, ann *browser) {
				ann.mustConnect("twitch", "1 Ann", "shared", r.invite())
				ann.post("/studio/token", "world", "everyone")
			},
			do: func(ann *browser, _ string) reply {
				return ann.post("/studio/leave", "platform", "twitch", "channel", "ann")
			},
		},
		"remove": {
			setup: func(r *studioRig, ann *browser) { ann.mustConnect("twitch", "1 Ann", "own", r.invite()) },
			do:    func(ann *browser, _ string) reply { return ann.post("/studio/world/remove", "world", "ann") },
		},
	}
	for name, c := range changes {
		for _, mode := range []string{"once", "until the next change", "until a restart"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				for at := 1; ; at++ {
					r := newStudio(t)
					ann := r.browser().signIn("twitch", "1 Ann")
					if c.setup != nil {
						c.setup(r, ann)
					}
					code := r.invite()
					r.st.set(at, mode != "once")
					p := c.do(ann, code)
					if r.st.count() < at {
						if p.code >= 400 {
							t.Fatalf("with nothing failing = %d %s", p.code, text(p.body))
						}
						if at < 4 {
							t.Fatalf("only %d writes: the test isn't seeing them", at-1)
						}
						return
					}
					r.st.set(0, false)
					when := fmt.Sprintf("write %d failed", at)
					if mode == "until a restart" {
						r.restart()
					} else {
						r.invite() // any change finishes what's open
					}
					r.consistent(when)
					if len(r.pendingOps()) > 0 {
						t.Errorf("%s: still open: %v", when, r.pendingOps())
					}
					if c.setup == nil {
						used := strings.Contains(r.operator().get("/studio/invites").body, "used by Ann")
						if in := r.worldOf("tw", "ann") != ""; in != used {
							t.Errorf("%s: ann in is %v, but the code used is %v", when, in, used)
						}
						if p.code == http.StatusSeeOther && !used {
							t.Errorf("%s: told ann they're in, and they aren't", when)
						}
					}
					// And trying again works.
					if p := c.do(ann, code); p.code >= 500 {
						t.Errorf("%s: trying again = %d %s", when, p.code, text(p.body))
					}
					r.consistent(when + ", then tried again")
					if t.Failed() {
						return
					}
				}
			})
		}
	}
}

func (r *studioRig) pendingOps() []any {
	blob, err := r.base.GetStr(r.t.Context(), "studio:state")
	must(r.t, err)
	var st struct{ Open []any }
	must(r.t, json.Unmarshal([]byte(blob), &st))
	return st.Open
}

// Leaving works even if the platform won't take the grant back, and says so.
func TestStudioLeaveWithoutThePlatform(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("kick", "5 Ann").mustConnect("kick", "5 Ann", "shared", "")
	token := once(t, ann.post("/studio/token", "world", "everyone"))
	if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusOK {
		t.Fatalf("the token = %d", code)
	}
	r.at.set(func() { r.at.down = true })
	p := ann.post("/studio/leave", "platform", "kick", "channel", "ann")
	if p.code != 200 || !strings.Contains(p.body, "do that yourself") || !strings.Contains(p.body, "https://kick.com/settings/connections") {
		t.Errorf("leaving = %d %s", p.code, text(p.body))
	}
	r.consistent("left")
	if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusUnauthorized {
		t.Errorf("the token after leaving = %d", code)
	}
	if r.World("everyone") == nil {
		t.Error("the shared world went with its last streamer")
	}
}

func TestNetworkConfig(t *testing.T) {
	setConnEnv(t)
	good := fmt.Sprintf(studioConfig, "http://127.0.0.1", "http://127.0.0.1")
	line := "network: {enrollment: invite, shared_world: everyone, max_worlds: 2}"
	parse := func(network string) error {
		_, err := Parse([]byte(strings.Replace(good, line, network, 1)))
		return err
	}
	for network, want := range map[string]string{
		line: "", "": "", "network: {enrollment: off}": "", "network: {enrollment: open, shared_world: x}": "",
		"network: {enrollment: maybe}":                                                                   "off, invite or open",
		"network: {enrollment: open}":                                                                    "shared_world",
		"network: {enrollment: open, shared_world: No Spaces}":                                           "shared_world",
		"network: {enrollment: open, shared_world: default}":                                             "ruleset: stream",
		"network: {enrollment: open, shared_world: x, max_worlds: -1}":                                   "max_worlds",
		`network: {enrollment: open, shared_world: x, contact: {url: "https://a.example"}}`:              "no name",
		`network: {enrollment: open, shared_world: x, contact: {name: Ann, url: "javascript:alert(1)"}}`: "contact url",
		"network: {enrollment: open, shared_world: x, max_streams: 12}":                                  "max_streams",
	} {
		err := parse(network)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s = %v; want %q", network, err, want)
		}
	}
	nobody := regexp.MustCompile(`(?s)login:.*`).ReplaceAllString(good, "")
	if _, err := Parse([]byte(nobody)); err == nil || !strings.Contains(err.Error(), "network:") {
		t.Errorf("enrollment without login = %v", err)
	}
}

// The shared world is there from the first start, and it has to be one that
// streamers can share.
func TestSharedWorldAtStart(t *testing.T) {
	r := newStudio(t)
	if w := r.studio0("everyone"); w.Ruleset != "stream" || w.FromConfig {
		t.Fatalf("the shared world = %+v", w)
	}
	r.restart()
	must(t, r.AddWorld(t.Context(), WorldSpec{ID: "old", Ruleset: "classic"}))
	must(t, r.AddWorld(t.Context(), WorldSpec{ID: "anns", Ruleset: "stream", Founder: "twitch|1"}))
	must(t, r.Close())
	base := r.cfg
	for id, want := range map[string]string{"old": "stream", "anns": "of their own"} {
		r.cfg = func() *Config { c := base(); c.Network.SharedWorld = id; return c }
		if err := r.start(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("sharing %s = %v; want %q", id, err, want)
		}
	}
	r.cfg = base
	must(t, r.start())
}

// What the studio sets up is all there after a restart, on disk.
func TestStudioRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qw.db")
	setConnEnv(t)
	st, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r := newStudio(t)
	must(t, r.Close())
	r.st = &flaky{Store: st}
	must(t, r.start())
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", r.invite())
	bob := r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "shared", r.invite())
	ann.post("/studio/world", "world", "ann", "strict", "1")
	token := once(t, bob.post("/studio/token", "world", "everyone"))
	before := fmt.Sprintf("%+v", r.Worlds())
	must(t, r.Close())
	if st, err = sqlite.Open(path); err != nil {
		t.Fatal(err)
	}
	r.st = &flaky{Store: st}
	must(t, r.start())
	if now := fmt.Sprintf("%+v", r.Worlds()); now != before {
		t.Errorf("after a restart:\n%s\nwant\n%s", now, before)
	}
	r.consistent("restarted")
	if code, _, _ := getOverlay(t, r.web, "everyone", token); code != http.StatusOK {
		t.Errorf("bob's token = %d", code)
	}
}

// The server dies while removing a streamer's world, and by the time it's back
// the config has a world, or a channel, by that name. The change still finishes,
// and nobody else waits on it.
func TestStudioChangeMeetsTheConfig(t *testing.T) {
	for name, form := range map[string][]string{
		"/studio/world/remove": {"world", "ann"},
		"/studio/leave":        {"platform", "twitch", "channel", "ann"},
	} {
		for _, takes := range []string{"world", "channel", "adapter"} {
			t.Run(name+" "+takes, func(t *testing.T) {
				clash := false
				r := newStudio(t, func(c *Config) {
					if !clash {
						return
					}
					switch takes {
					case "world":
						c.Worlds = append(c.Worlds, WorldConfig{ID: "ann", Ruleset: "stream"})
					case "channel":
						c.Worlds[0].Channels = append(c.Worlds[0].Channels, ChannelBinding{Network: "tw", Channel: "ann"})
					case "adapter":
						c.Adapters = slices.DeleteFunc(c.Adapters, func(a AdapterConfig) bool { return a.Name == "tw" })
						c.Worlds[0].Channels = c.Worlds[0].Channels[:1]
					}
				})
				ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", r.invite())
				r.st.set(2, true)
				if p := ann.post(name, form...); p.code != http.StatusInternalServerError {
					t.Fatalf("with the store gone = %d", p.code)
				}
				r.st.set(0, false)
				clash = true
				r.restart()
				if left := r.pendingOps(); len(left) > 0 {
					t.Errorf("never finished: %v", left)
				}
				r.invite() // fails the test if it can't
				// Nothing of the old world is waiting for the config to change back.
				clash = false
				r.restart()
				if r.worldOf("tw", "ann") != "" {
					t.Error("the channel came back")
				}
				r.consistent("the config changed back")
			})
		}
	}
}

// A platform that takes its time holds up whoever's leaving, and nobody else.
func TestStudioSlowPlatformHoldsUpNobodyElse(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann, bob := r.browser().signIn("youtube", "UCannieannieannieanniean AnnTube"), r.browser().signIn("twitch", "2 Bob")
	ann.mustConnect("youtube", "UCannieannieannieanniean AnnTube", "shared", "")
	asked, answer := make(chan struct{}), make(chan struct{})
	r.at.set(func() { r.at.stuck = func() { close(asked); <-answer } })
	left := make(chan reply)
	go func() {
		left <- ann.post("/studio/leave", "platform", "youtube", "channel", "UCannieannieannieanniean")
	}()
	<-asked
	done := make(chan reply)
	go func() { done <- bob.connect("twitch", "2 Bob", "shared", "") }()
	select {
	case p := <-done:
		if p.code != http.StatusSeeOther {
			t.Errorf("bob = %d %s", p.code, text(p.body))
		}
	case <-time.After(5 * time.Second):
		t.Error("bob's waiting on ann's platform")
	}
	// Google cancels everything ann granted, so a new grant now would go too.
	again := r.browser().signIn("youtube", "UCannieannieannieanniean AnnTube")
	if p := again.connect("youtube", "UCannieannieannieanniean AnnTube", "shared", ""); p.code != http.StatusConflict {
		t.Errorf("connecting while the old grant's being cancelled = %d %s", p.code, text(p.body))
	}
	r.consistent("while leaving")
	r.at.set(func() { r.at.stuck = nil })
	// This one's grant is issued before the cancelling ends, and it's back after.
	r.at.set(func() { r.at.slow = func() { r.at.set(func() { r.at.slow = nil }); close(answer); <-left } })
	if p := again.connect("youtube", "UCannieannieannieanniean AnnTube", "shared", ""); p.code != http.StatusConflict {
		t.Errorf("connecting across the end of it = %d %s", p.code, text(p.body))
	}
	again.mustConnect("youtube", "UCannieannieannieanniean AnnTube", "shared", "")
	r.consistent("back")
}

// One trip to the platform is one code, however often the way back is replayed.
func TestStudioCallbackIsLimited(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	b := r.browser().signIn("twitch", "1 Ann")
	p := b.post("/studio/connect", "platform", "twitch", "world", "shared")
	var cookies []string
	for _, c := range (&http.Response{Header: p.header}).Cookies() {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	before := r.at.issued
	var last reply
	for range 50 {
		req, _ := http.NewRequest(http.MethodGet, r.web.URL+"/studio/callback?code=junk&state="+url.QueryEscape(stateOf(p)), nil)
		req.Header.Set("Cookie", strings.Join(cookies, "; "))
		last = b.do(req)
	}
	if last.code != http.StatusTooManyRequests {
		t.Errorf("the fiftieth = %d", last.code)
	}
	if n := r.at.issued - before; n > 20 { // the library asks twice when it's refused
		t.Errorf("%d requests to the platform", n)
	}
}

// Turning enrollment off after a crash still finishes what was going on.
func TestStudioFinishesWithEnrollmentOff(t *testing.T) {
	for at := 1; ; at++ {
		off := false
		r := newStudio(t, func(c *Config) {
			if off {
				c.Network.Enrollment = "off"
			}
		})
		ann, code := r.browser().signIn("twitch", "1 Ann"), r.invite()
		r.st.set(at, true)
		ann.connect("twitch", "1 Ann", "own", code)
		if r.st.count() < at {
			return
		}
		r.st.set(0, false)
		off = true
		r.restart()
		when := fmt.Sprintf("write %d failed, then off", at)
		r.consistent(when)
		if blob, _ := r.base.GetStr(t.Context(), "studio:state"); strings.Contains(blob, `"open"`) {
			t.Errorf("%s: still open: %s", when, blob)
		}
		if p := ann.get("/studio"); p.code != http.StatusNotFound {
			t.Errorf("%s: /studio = %d", when, p.code)
		}
	}
}

// Whatever goes wrong while someone leaves, the platform's asked to cancel their
// access in the end.
func TestStudioStillRevokesAfterAFailure(t *testing.T) {
	for path, form := range map[string][]string{
		"/studio/leave":        {"platform", "twitch", "channel", "ann"},
		"/studio/world/remove": {"world", "ann"},
	} {
		for _, then := range []string{"they try again", "somebody else changes something", "restart", "restart with enrollment off"} {
			t.Run(path+", "+then, func(t *testing.T) {
				for at := 1; ; at++ {
					off := false
					r := newStudio(t, func(c *Config) {
						c.Network.Enrollment = "open"
						if off {
							c.Network.Enrollment = "off"
						}
					})
					ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", "")
					r.st.set(at, true)
					ann.post(path, form...)
					if r.st.count() < at {
						if at < 4 {
							t.Fatalf("only %d writes: the test isn't seeing them", at-1)
						}
						return
					}
					r.st.set(0, false)
					switch then {
					case "they try again":
						p := ann.post(path, form...)
						if p.code != http.StatusOK || !strings.Contains(p.body, "Ann is out") {
							t.Errorf("write %d failed, then trying again = %d %s", at, p.code, text(p.body))
						}
					case "somebody else changes something":
						r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "shared", "")
					case "restart with enrollment off":
						off = true
						fallthrough
					case "restart":
						r.restart()
					}
					if r.worldOf("tw", "ann") != "" { // it never got going, so there's nothing to cancel
						if len(r.at.revocations()) > 0 {
							t.Errorf("write %d failed: cancelled a grant that's in use", at)
						}
						continue
					}
					ctx, stop := context.WithCancel(t.Context())
					ran := make(chan struct{})
					go func() { r.studio.Run(ctx); close(ran) }()
					r.owes(0)
					stop()
					<-ran
					// Twice is fine: we can't always tell that it worked.
					if got := slices.Compact(r.at.revocations()); !slices.Equal(got, []string{"twitch 1"}) {
						t.Errorf("write %d failed: the platform was asked to cancel %v", at, got)
					}
					r.consistent("left")
				}
			})
		}
	}
}

// owes waits until there are n grants still to cancel.
func (r *studioRig) owes(n int) {
	r.t.Helper()
	var got []any
	for range 200 {
		blob, err := r.base.GetStr(r.t.Context(), "studio:state")
		must(r.t, err)
		var st struct{ Owed []any }
		must(r.t, json.Unmarshal([]byte(blob), &st))
		if got = st.Owed; len(got) == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Errorf("still to cancel: %v; want %d", got, n)
}

// A platform that's down gets asked again, but not once they're back on YouTube:
// that would cancel the new grant too.
func TestStudioRevokesOnceThePlatformIsBack(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("youtube", tube+" AnnTube").signIn("twitch", "1 Ann")
	ann.mustConnect("youtube", tube+" AnnTube", "shared", "").mustConnect("twitch", "1 Ann", "shared", "")
	r.at.set(func() { r.at.down = true })
	for _, form := range [][]string{{"platform", "youtube", "channel", tube}, {"platform", "twitch", "channel", "ann"}} {
		if p := ann.post("/studio/leave", form...); p.code != http.StatusOK || !strings.Contains(p.body, "do that yourself") {
			t.Fatalf("leaving = %d %s", p.code, text(p.body))
		}
	}
	r.owes(2)
	if blob, _ := r.base.GetStr(t.Context(), "studio:state"); strings.Contains(blob, "twitch/1/Ann") {
		t.Error("the grant's in the store for anyone to read")
	}
	ann.mustConnect("youtube", tube+" AnnTube", "shared", "")
	r.owes(1)
	r.at.set(func() { r.at.down = false })
	r.restart()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go r.studio.Run(ctx)
	r.owes(0)
	if got := r.at.revocations(); !slices.Equal(got, []string{"twitch 1"}) {
		t.Errorf("cancelled %v", got)
	}
}

// Some platforms give out a new refresh token every time and the old one stops
// working, so whatever we got last has to outlive a try that fails.
func TestStudioRevokesWithRotatingTokens(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	r.at.set(func() { r.at.brief, r.at.down = true, true })
	ann := r.browser().signIn("kick", "1 Ann").mustConnect("kick", "1 Ann", "shared", "")

	// The server dies as soon as the platform's been asked, before it can note how that went.
	r.at.set(func() { r.at.stuck = func() { r.st.set(1, true) } })
	ann.post("/studio/leave", "platform", "kick", "channel", "ann")
	r.at.set(func() { r.at.stuck = nil })
	r.st.set(0, false)
	r.owes(1)
	if blob, _ := r.base.GetStr(t.Context(), "studio:state"); strings.Contains(blob, "kick/1/Ann") {
		t.Error("the new grant's in the store for anyone to read")
	}

	for _, down := range []bool{true, false} {
		asked := make(chan struct{}, 1)
		r.at.set(func() {
			r.at.down = down
			r.at.stuck = func() {
				select {
				case asked <- struct{}{}:
				default:
				}
			}
		})
		r.restart()
		ctx, stop := context.WithCancel(t.Context())
		ran := make(chan struct{})
		go func() { r.studio.Run(ctx); close(ran) }()
		select {
		case <-asked:
		case <-time.After(5 * time.Second):
			t.Errorf("down %v: the platform wasn't asked", down)
		}
		if !down {
			r.owes(0)
		}
		stop()
		<-ran
	}
	if got := r.at.revocations(); !slices.Equal(got, []string{"kick 1"}) {
		t.Errorf("cancelled %v", got)
	}
}

// If the store won't take the new token, the next try still has it.
func TestStudioKeepsARotatedTokenItCouldNotSave(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	r.at.set(func() { r.at.brief, r.at.down = true, true })
	ann := r.browser().signIn("kick", "1 Ann").mustConnect("kick", "1 Ann", "shared", "")
	r.at.set(func() {
		r.at.slow = func() { r.st.set(1, true) }   // from the refresh
		r.at.stuck = func() { r.st.set(0, false) } // to the revoke
	})
	ann.post("/studio/leave", "platform", "kick", "channel", "ann")
	r.at.set(func() { r.at.slow, r.at.stuck, r.at.down = nil, nil, false })
	if p := ann.post("/studio/leave", "platform", "kick", "channel", "ann"); !strings.Contains(p.body, "We've told Kick") {
		t.Errorf("trying again = %d %s", p.code, text(p.body))
	}
	r.owes(0)
}

// Someone whose leave failed may try again after it's been finished for them.
func TestStudioLeavingAgainOnceItIsDone(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go r.studio.Run(ctx)
	ann, bob := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", ""), r.browser().signIn("twitch", "2 Bob")
	r.st.set(2, true)
	if p := ann.post("/studio/leave", "platform", "twitch", "channel", "ann"); p.code != http.StatusInternalServerError {
		t.Fatalf("leaving = %d %s", p.code, text(p.body))
	}
	r.st.set(0, false)

	asked, answer := make(chan struct{}), make(chan struct{})
	r.at.set(func() { r.at.stuck = func() { asked <- struct{}{}; <-answer } })
	bob.mustConnect("twitch", "2 Bob", "shared", "")
	<-asked
	if p := ann.post("/studio/leave", "platform", "twitch", "channel", "ann"); p.code != http.StatusOK || !strings.Contains(p.body, "do that yourself") {
		t.Errorf("again, while the platform's being asked = %d %s", p.code, text(p.body))
	}
	r.at.set(func() { r.at.stuck = nil })
	close(answer)
	r.owes(0)
	if p := ann.post("/studio/leave", "platform", "twitch", "channel", "ann"); p.code != http.StatusOK || !strings.Contains(p.body, "We've told Twitch") {
		t.Errorf("again, once it's done = %d %s", p.code, text(p.body))
	}
	if p := bob.post("/studio/leave", "platform", "twitch", "channel", "ann"); p.code != http.StatusNotFound {
		t.Errorf("bob asking about ann's = %d %s", p.code, text(p.body))
	}
}

// Requests that didn't come from a platform don't use up anybody's tries.
func TestStudioCallbackLimitIsForRealOnes(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann, stranger := r.browser().signIn("twitch", "1 Ann"), r.browser()
	p := ann.post("/studio/connect", "platform", "twitch", "world", "shared")
	for range 30 {
		stranger.get("/studio/callback")
		stranger.get("/studio/callback?code=1+Ann&state=" + stateOf(p))
	}
	if got := ann.get("/studio/callback?code=1+Ann&state=" + stateOf(p)); got.code != http.StatusSeeOther {
		t.Errorf("ann, back from Twitch = %d %s", got.code, text(got.body))
	}
}

// Without the secrets key and the vault there's no deleting a grant, so a change
// that has to waits until they're back.
func TestStudioWaitsForTheVault(t *testing.T) {
	off := false
	r := newStudio(t, func(c *Config) {
		if off {
			c.Network, c.Connections, c.Login = NetworkConfig{}, ConnectionsConfig{}, LoginConfig{}
		}
	})
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", r.invite())
	r.st.set(2, true)
	ann.post("/studio/leave", "platform", "twitch", "channel", "ann")
	r.st.set(0, false)
	off = true
	r.restart()
	if len(r.pendingOps()) != 1 {
		t.Errorf("open: %v; want the leave", r.pendingOps())
	}
	off = false
	r.restart()
	if left := r.pendingOps(); len(left) > 0 || r.worldOf("tw", "ann") != "" {
		t.Errorf("back on, still open: %v", left)
	}
	if t2, _, _ := r.vault.Get(t.Context(), connections.ChannelKey("tw", "ann")); t2.AccessToken != "" {
		t.Error("the grant's still there")
	}
	r.consistent("back on")
}

// A platform that never takes a grant back isn't asked for ever.
func TestStudioGivesUpOnRevoking(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	r.at.set(func() { r.at.down = true })
	ann.post("/studio/leave", "platform", "twitch", "channel", "ann")
	r.owes(1)
	blob, err := r.base.GetStr(t.Context(), "studio:state")
	must(t, err)
	since := regexp.MustCompile(`"since":"\d{4}`)
	if !since.MatchString(blob) {
		t.Fatalf("no telling when it first failed: %s", blob)
	}
	must(t, r.base.SetStr(t.Context(), "studio:state", since.ReplaceAllString(blob, `"since":"2020`)))
	r.restart()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go r.studio.Run(ctx)
	r.owes(0)
}

// Google cancels everything a channel's owner allowed this server, not just the
// one grant. So while something else here plays or talks as that channel, leaving
// doesn't ask it to.
func TestStudioLeavingSparesWhatElseUsesTheChannel(t *testing.T) {
	const tube, other = "UCannieannieannieanniean", "UCbotbotbotbotbotbotbotbo"
	person := func(id string) connections.Token {
		return connections.Token{AccessToken: "youtube/" + id + "/X", TokenType: "bearer", Expiry: time.Now().Add(time.Hour)}
	}
	config := func(channel string) func(*Config) {
		return func(c *Config) {
			c.Adapters = append(c.Adapters, AdapterConfig{Name: "yt2", Type: "youtube"})
			c.Worlds[0].Channels = append(c.Worlds[0].Channels, ChannelBinding{Network: "yt2", Channel: channel})
		}
	}
	for name, tc := range map[string]struct {
		tweak func(*Config)
		key   string // where the other grant is
		grant connections.Token
		says  string
		asked bool // Google, to cancel
		owes  int
	}{
		"a stranger, and no bot":        {says: "We've told YouTube", asked: true},
		"a stranger":                    {key: connections.BotKey("yt"), grant: person(other), says: "We've told YouTube", asked: true},
		"the bot's own channel":         {key: connections.BotKey("yt"), grant: person(tube), says: "uses the same YouTube channel"},
		"another adapter's bot":         {tweak: config(other), key: connections.BotKey("yt2"), grant: person(tube), says: "uses the same YouTube channel"},
		"another adapter's channel":     {tweak: config(tube), key: connections.ChannelKey("yt2", tube), grant: person(tube), says: "uses the same YouTube channel"},
		"a config world's older grant":  {tweak: config(tube), key: connections.WorldKey("default", "yt2"), grant: person(tube), says: "uses the same YouTube channel"},
		"a bot that needs reconnecting": {key: connections.BotKey("yt"), grant: connections.Token{AccessToken: "gone", Expiry: time.Now().Add(-time.Hour)}, says: "We've told YouTube", asked: true},
		"a bot with no channel":         {key: connections.BotKey("yt"), grant: person("x/Channelless"), says: "We've told YouTube", asked: true},
		"no telling whose the bot is":   {key: connections.BotKey("yt"), grant: person("x/Broken"), says: "do that yourself", owes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			tweak := func(c *Config) {
				c.Network.Enrollment = "open"
				if tc.tweak != nil {
					tc.tweak(c)
				}
			}
			r := newStudio(t, tweak)
			ann := r.browser().signIn("youtube", tube+" AnnTube").mustConnect("youtube", tube+" AnnTube", "shared", "")
			if tc.key != "" {
				must(t, r.vault.Put(t.Context(), tc.key, tc.grant))
			}
			p := ann.post("/studio/leave", "platform", "youtube", "channel", tube)
			if p.code != http.StatusOK || !strings.Contains(html.UnescapeString(p.body), tc.says) || !strings.Contains(p.body, "https://myaccount.google.com/permissions") {
				t.Errorf("leaving = %d %s", p.code, text(p.body))
			}
			if got := r.at.revocations(); (len(got) > 0) != tc.asked {
				t.Errorf("Google was asked to cancel %v", got)
			}
			r.owes(tc.owes)
			if _, has, _ := r.vault.Get(t.Context(), connections.ChannelKey("yt", tube)); has {
				t.Error("ann's own grant is still here")
			}
			if tc.key != "" {
				if _, has, _ := r.vault.Get(t.Context(), tc.key); !has {
					t.Error("the other grant went")
				}
			}
		})
	}
}

// The operator can connect the same Google account between a try at cancelling a
// streamer's grant and the next one.
func TestStudioRetrySparesWhatWasConnectedSince(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	for _, who := range []string{"the hourly one", "theirs"} {
		t.Run(who, func(t *testing.T) {
			r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
			ann := r.browser().signIn("youtube", tube+" AnnTube").mustConnect("youtube", tube+" AnnTube", "shared", "")
			r.at.set(func() { r.at.down = true })
			ann.post("/studio/leave", "platform", "youtube", "channel", tube)
			r.owes(1)
			bot := connections.Token{AccessToken: "youtube/" + tube + "/AnnTube/bot", TokenType: "bearer", Expiry: time.Now().Add(time.Hour)}
			must(t, r.vault.Put(t.Context(), connections.BotKey("yt"), bot))
			r.at.set(func() { r.at.down = false })
			if who == "theirs" {
				for range 2 { // the second finds nothing left to do
					if p := ann.post("/studio/leave", "platform", "youtube", "channel", tube); !strings.Contains(p.body, "uses the same YouTube channel") {
						t.Errorf("trying again = %d %s", p.code, text(p.body))
					}
				}
			} else {
				r.restart()
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				go r.studio.Run(ctx)
			}
			r.owes(0)
			if got := r.at.revocations(); len(got) > 0 {
				t.Errorf("Google was asked to cancel %v, and the bot's grant with it", got)
			}
		})
	}
}

// Someone's old world is theirs whichever of their channels they bring back first.
func TestStudioFindsTheOldWorldFromAnyPlatform(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").signIn("youtube", tube+" AnnTube")
	ann.mustConnect("twitch", "1 Ann", "own", "").mustConnect("youtube", tube+" AnnTube", "own", "")
	ann.post("/studio/world/remove", "world", "ann")
	if r.World("ann") != nil {
		t.Fatal("ann's world is still there")
	}
	ann.mustConnect("youtube", tube+" AnnTube", "own", "").mustConnect("twitch", "1 Ann", "own", "")
	if yt, tw := r.worldOf("yt", tube), r.worldOf("tw", "ann"); yt != "ann" || tw != "ann" {
		t.Errorf("back in %q and %q; want the world with the old heroes", yt, tw)
	}
	r.consistent("came back")
}

// readBlip fails one read, counting from 1.
type readBlip struct {
	store.Store
	mu    sync.Mutex
	n, at int
}

func (f *readBlip) read() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n++; f.n == f.at {
		return errDisk
	}
	return nil
}

func (f *readBlip) GetStr(ctx context.Context, key string) (string, error) {
	if err := f.read(); err != nil {
		return "", err
	}
	return f.Store.GetStr(ctx, key)
}

func (f *readBlip) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if err := f.read(); err != nil {
		return nil, err
	}
	return f.Store.HGetAll(ctx, key)
}

// Whichever read fails while they leave with one of two channels, they still have
// a channel in that world, so they keep the token.
func TestStudioLeavingKeepsANeededToken(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	for at := 1; ; at++ {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
		ann := r.browser().signIn("twitch", "1 Ann").signIn("youtube", tube+" AnnTube")
		ann.mustConnect("twitch", "1 Ann", "shared", "").mustConnect("youtube", tube+" AnnTube", "shared", "")
		once(t, ann.post("/studio/token", "world", "everyone"))
		blip := &readBlip{Store: r.st.Store, at: at}
		r.st.Store = blip
		ann.post("/studio/leave", "platform", "twitch", "channel", "ann")
		blip.mu.Lock()
		done := blip.n < at
		blip.at = 0
		blip.mu.Unlock()
		if r.tokens() != 1 {
			t.Errorf("read %d failed, and the token's gone", at)
		}
		// Trying again gets them out, if it didn't the first time.
		ann.post("/studio/leave", "platform", "twitch", "channel", "ann")
		if in := r.worldOf("tw", "ann"); in != "" || r.tokens() != 1 {
			t.Errorf("read %d failed: after another try they're in %q with %d tokens", at, in, r.tokens())
		}
		if done {
			break
		}
	}
}

var ticked = regexp.MustCompile(`name="world" value="(\w+)" checked`)

// Linking two streamers' accounts leaves one with two worlds. Connecting a channel
// again, with the form as it comes, keeps it in the one it's in.
func TestStudioConnectAgainKeepsBothWorlds(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	r.browser().signIn("youtube", tube+" AnnTube").mustConnect("youtube", tube+" AnnTube", "own", "")
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", "").signIn("youtube", tube+" AnnTube")
	for _, c := range []struct{ platform, who, adapter, name, world string }{
		{"twitch", "1 Ann", "tw", "ann", "ann"},
		{"youtube", tube + " AnnTube", "yt", tube, "anntube"},
	} {
		var form string
		for _, f := range strings.Split(ann.get("/studio").body, `action="/studio/connect"`)[1:] {
			if strings.Contains(f[:strings.Index(f, "</form>")], `name="platform" value="`+c.platform+`"`) {
				form = f
			}
		}
		pick := ticked.FindStringSubmatch(form)
		if pick == nil || pick[1] != "own" || !strings.Contains(form[:strings.Index(form, "</form>")], "<code>"+c.world+"</code>") {
			t.Fatalf("%s: the form has %v ticked", c.platform, pick)
		}
		ann.mustConnect(c.platform, c.who, pick[1], "")
		if in := r.worldOf(c.adapter, c.name); in != c.world {
			t.Errorf("%s is in %q now; want %q", c.platform, in, c.world)
		}
	}
	if r.World("ann") == nil || r.World("anntube") == nil {
		t.Error("a world went")
	}
}

// Whichever read fails while they ask for a new token, they either get it or keep
// the one their overlay has, and aren't told that they've signed in differently.
func TestStudioFailedReadKeepsTheOldToken(t *testing.T) {
	for at := 1; ; at++ {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
		ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
		works := once(t, ann.post("/studio/token", "world", "everyone"))
		blip := &readBlip{Store: r.st.Store, at: at}
		r.st.Store = blip
		p := ann.post("/studio/token", "world", "everyone")
		blip.mu.Lock()
		done := blip.n < at
		blip.at = 0
		blip.mu.Unlock()
		if p.code == http.StatusOK {
			works = once(t, p)
		} else if p.code < 500 {
			t.Errorf("read %d failed: %d %s", at, p.code, text(p.body))
		}
		if code, _, _ := getOverlay(t, r.web, "everyone", works); code != http.StatusOK || r.tokens() != 1 {
			t.Errorf("read %d failed: %d %s, and the token they have = %d", at, p.code, text(p.body), code)
		}
		if done {
			if at < 5 {
				t.Fatalf("only %d reads: the test isn't seeing them", at-1)
			}
			return
		}
	}
}

// Whenever somebody's unlinked while they ask for a token, the one they're shown
// doesn't work, even if the server never hears that they left.
func TestStudioNoTokenForWhoeverLeft(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	for n := 1; ; n++ {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
		r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "").signIn("youtube", tube+" Mal")
		mal := r.browser().signIn("youtube", tube+" Mal")
		quiet := newPeople(r.base, quietLog())
		waiting := r.st.onRead(n, func() {
			p, err := quiet.PlanLeave(t.Context(), "twitch|1", "twitch|1", "youtube|"+tube)
			must(t, err)
			must(t, quiet.Leave(t.Context(), p))
		})
		p := mal.post("/studio/token", "world", "everyone")
		if waiting() {
			if n < 5 {
				t.Fatalf("only %d reads: the test isn't seeing them", n-1)
			}
			return
		}
		if p.code == http.StatusOK {
			if code, _, _ := getOverlay(t, r.web, "everyone", once(t, p)); code == http.StatusOK {
				t.Errorf("unlinked at read %d, and their token works", n)
			}
		}
	}
}

// Whichever read fails while they leave, the platform is asked to cancel the grant,
// if not on that try then on the next. One that can't be read at all doesn't keep them.
func TestStudioFailedReadStillCancels(t *testing.T) {
	leave := func(ann *browser) reply {
		return ann.post("/studio/leave", "platform", "twitch", "channel", "ann")
	}
	for at := 1; ; at++ {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
		ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
		blip := &readBlip{Store: r.st.Store, at: at}
		r.st.Store = blip
		leave(ann)
		blip.mu.Lock()
		done := blip.n < at
		blip.at = 0
		blip.mu.Unlock()
		if p := leave(ann); p.code != http.StatusOK || r.worldOf("tw", "ann") != "" {
			t.Errorf("read %d failed: trying again = %d %s", at, p.code, text(p.body))
		}
		if got := slices.Compact(r.at.revocations()); !slices.Equal(got, []string{"twitch 1"}) {
			t.Errorf("read %d failed: the platform was asked to cancel %v", at, got)
		}
		if done {
			break
		}
	}

	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	must(t, r.base.SetStr(t.Context(), connections.ChannelKey("tw", "ann"), "garbage"))
	if p := leave(ann); p.code != http.StatusOK || !strings.Contains(p.body, "do that yourself") || r.worldOf("tw", "ann") != "" {
		t.Errorf("with a grant nobody can read = %d %s", p.code, text(p.body))
	}
}

// The adapter can refresh a channel's token while its streamer is leaving. The new
// one's cancelled, even if a write fails after that and the server restarts.
func TestStudioCancelsATokenRefreshedMeanwhile(t *testing.T) {
	for path, form := range map[string][]string{
		"/studio/leave":        {"platform", "twitch", "channel", "ann"},
		"/studio/world/remove": {"world", "ann"},
	} {
		t.Run(path, func(t *testing.T) {
			for at := 0; ; at++ { // the write that fails; 0 is none
				var mu sync.Mutex
				var cancelled []string
				twitch := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					cancelled = append(cancelled, q.PostFormValue("token"))
				}))
				defer twitch.Close()
				r := newStudio(t, func(c *Config) {
					c.Network.Enrollment = "open"
					p := c.Connections.Providers["twitch"]
					p.RevokeURL = twitch.URL
					c.Connections.Providers["twitch"] = p
				})
				ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", "")
				key := connections.ChannelKey("tw", "ann")
				old, _, err := r.vault.Get(t.Context(), key)
				must(t, err)
				old.Expiry = time.Now().Add(2 * time.Minute) // due a refresh, but it still works
				must(t, r.vault.Put(t.Context(), key, old))
				src, err := r.hub("tw").ChannelGrant(t.Context(), "ann")
				must(t, err)
				var fresh string
				r.st.hold(func() {
					tok, err := src.Token()
					must(t, err)
					fresh = tok.AccessToken
					r.st.set(at, false) // it's the writes after this that matter
				})
				ann.post(path, form...)
				failed := at > 0 && r.st.count() >= at
				r.st.set(0, false)
				if fresh == "" || fresh == old.AccessToken {
					t.Fatal("it wasn't refreshed")
				}
				if failed {
					r.restart()
					if r.worldOf("tw", "ann") != "" {
						continue // it never got going
					}
					ctx, stop := context.WithCancel(t.Context())
					ran := make(chan struct{})
					go func() { r.studio.Run(ctx); close(ran) }()
					r.owes(0)
					stop()
					<-ran
				}
				mu.Lock()
				if got := slices.Compact(cancelled); !slices.Equal(got, []string{fresh}) {
					t.Errorf("write %d failed: cancelled %v; want %s", at, got, fresh)
				}
				mu.Unlock()
				if at > 0 && !failed {
					if at < 5 {
						t.Fatalf("only %d writes: the test isn't seeing them", at-1)
					}
					return
				}
			}
		})
	}
}

// Asking again for a world that's gone says what came of it, but only to whoever
// it was made for, and not that a channel is out when it's back.
func TestStudioRemovingAWorldAgain(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", "")
	bob := r.browser().signIn("twitch", "2 Bob")
	remove := func(b *browser) reply { return b.post("/studio/world/remove", "world", "ann") }
	remove(ann)
	if p := remove(ann); p.code != http.StatusOK || !strings.Contains(p.body, "Ann is out") || !strings.Contains(p.body, "We've told Twitch") {
		t.Errorf("again = %d %s", p.code, text(p.body))
	}
	for _, world := range []string{"ann", "everyone", "default", ""} {
		if p := bob.post("/studio/world/remove", "world", world); p.code != http.StatusNotFound {
			t.Errorf("bob asking for %q = %d %s", world, p.code, text(p.body))
		}
	}
	ann.mustConnect("twitch", "1 Ann", "shared", "")
	if p := remove(ann); p.code != http.StatusOK || strings.Contains(p.body, "is out") || r.worldOf("tw", "ann") != "everyone" {
		t.Errorf("once she's in the shared world = %d %s", p.code, text(p.body))
	}
}

// The operator takes Ann out: everything she has here, and nobody else's.
func TestStudioOperatorTakesAStreamerOut(t *testing.T) {
	r := newStudio(t)
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", r.invite())
	ann.signIn("youtube", "UCannieannieannieanniean AnnTube").mustConnect("youtube", "UCannieannieannieanniean AnnTube", "shared", "")
	bob := r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "shared", r.invite())
	op := r.operator()
	list := text(op.get("/studio/invites").body)
	if strings.Count(list, "Take Ann out")+strings.Count(list, "Take AnnTube out") != 1 || !strings.Contains(list, "Take Bob out") || strings.Contains(list, "somestreamer") {
		t.Errorf("want one entry each for Ann and Bob, and none for the config's channels: %s", list)
	}

	anns := []string{"adapter", "tw", "channel", "ann", "id", "1"}
	if p := bob.post("/studio/invites/remove", anns...); p.code != http.StatusForbidden || r.worldOf("tw", "ann") != "ann" {
		t.Fatalf("a streamer took another one out: %d", p.code)
	}
	if p := op.post("/studio/invites/remove", append(anns, "csrf", "")...); p.code != http.StatusForbidden || r.worldOf("tw", "ann") != "ann" {
		t.Fatalf("without a CSRF token = %d", p.code)
	}
	if p := op.post("/studio/invites/remove", "adapter", "tw", "channel", "ann", "id", "9"); p.code != http.StatusNotFound || r.worldOf("tw", "ann") != "ann" {
		t.Fatalf("whoever had the name before = %d", p.code)
	}

	p := op.post("/studio/invites/remove", anns...)
	if p.code != http.StatusOK || !strings.Contains(text(p.body), "Ann is out") || !strings.Contains(p.body, "until you let them back in") {
		t.Errorf("taking her out = %d %s", p.code, text(p.body))
	}
	if r.worldOf("tw", "ann") != "" || r.worldOf("yt", "UCannieannieannieanniean") != "" || r.World("ann") != nil {
		t.Error("Ann still has something here")
	}
	if r.worldOf("tw", "bob") != "everyone" {
		t.Error("Bob went too")
	}
	if got := r.at.revocations(); !slices.Contains(got, "twitch 1") || !slices.Contains(got, "youtube UCannieannieannieanniean") {
		t.Errorf("revoked %v", got)
	}
	r.consistent("taken out")
	if p := op.post("/studio/invites/remove", anns...); p.code != http.StatusNotFound {
		t.Errorf("again = %d", p.code)
	}
	if p := ann.connect("twitch", "1 Ann", "shared", ""); p.code != http.StatusForbidden || r.worldOf("tw", "ann") != "" {
		t.Errorf("back in without a code = %d", p.code)
	}
}

// Anyone can join with open enrollment, so that's where it's needed most.
func TestStudioOperatorWithOpenEnrollment(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	op := r.operator()
	if body := op.get("/studio/invites").body; strings.Contains(body, "Make a code") || !strings.Contains(body, "Take Ann out") {
		t.Errorf("the page = %s", text(body))
	}
	if p := op.post("/studio/invites"); p.code != http.StatusNotFound && p.code != http.StatusMethodNotAllowed {
		t.Errorf("made a code nobody needs: %d", p.code)
	}
	if p := op.post("/studio/invites/remove", "adapter", "tw", "channel", "ann", "id", "1"); p.code != http.StatusOK || !strings.Contains(p.body, "until you let them back in") {
		t.Errorf("taking her out = %d %s", p.code, text(p.body))
	}
	r.consistent("taken out")
}

// Find out you need a code before you sign in, not after. And only if you do.
func TestStudioSaysItsInviteOnly(t *testing.T) {
	for enrollment, want := range map[string]bool{"invite": true, "open": false} {
		r := newStudio(t, func(c *Config) { c.Network.Enrollment = enrollment })
		p := r.browser().get("/studio")
		if got := strings.Contains(p.body, "invite only"); p.code != http.StatusOK || got != want {
			t.Errorf("%s: %d, says it's invite only: %v; want %v", enrollment, p.code, got, want)
		}
	}
}

var letBackID = regexp.MustCompile(`action="/studio/invites/allow">.*?name="id" value="([^"]+)"`)

// Taken out is out: under another name, through another platform they'd linked, and
// with a fresh code. Until the operator says otherwise.
func TestStudioTakenOutStaysOut(t *testing.T) {
	for _, enrollment := range []string{"open", "invite"} {
		t.Run(enrollment, func(t *testing.T) {
			r := newStudio(t, func(c *Config) { c.Network.Enrollment = enrollment })
			code := func() string {
				if enrollment == "open" {
					return ""
				}
				return r.invite()
			}
			ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", code())
			ann.signIn("youtube", "UCannieannieannieanniean AnnTube")
			op := r.operator()
			if p := op.post("/studio/invites/remove", "adapter", "tw", "channel", "ann", "id", "1"); p.code != http.StatusOK {
				t.Fatalf("taking her out = %d", p.code)
			}
			r.restart()
			for name, p := range map[string]reply{
				"again":           ann.connect("twitch", "1 Ann", "shared", code()),
				"renamed":         ann.connect("twitch", "1 NewAnn", "own", code()),
				"on YouTube":      ann.connect("youtube", "UCannieannieannieanniean AnnTube", "shared", code()),
				"signed in fresh": r.browser().signIn("youtube", "UCannieannieannieanniean AnnTube").connect("youtube", "UCannieannieannieanniean AnnTube", "shared", code()),
			} {
				if p.code != http.StatusForbidden || !strings.Contains(p.body, "took your channel out") {
					t.Errorf("%s = %d %s", name, p.code, text(p.body))
				}
			}
			if body := ann.get("/studio").body; !strings.Contains(body, "took your channel out") || strings.Contains(body, "/studio/connect") {
				t.Errorf("her page = %s", text(body))
			}
			r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "shared", code()) // it's only her

			list := op.get("/studio/invites").body
			if !strings.Contains(text(list), "Ann on Twitch since") {
				t.Fatalf("the list = %s", text(list))
			}
			id := letBackID.FindStringSubmatch(strings.ReplaceAll(list, "\n", ""))
			if p := ann.post("/studio/invites/allow", "id", id[1]); p.code != http.StatusForbidden {
				t.Errorf("letting herself back in = %d", p.code)
			}
			if p := op.post("/studio/invites/allow", "id", id[1]); p.code != http.StatusSeeOther {
				t.Errorf("letting her back in = %d", p.code)
			}
			ann.mustConnect("twitch", "1 Ann", "shared", code())
			r.consistent("back in")
		})
	}
}

// She's on her way back from Twitch when the operator takes her out.
func TestStudioTakenOutWhileConnecting(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	p := ann.post("/studio/connect", "platform", "twitch", "world", "own")
	r.operator().post("/studio/invites/remove", "adapter", "tw", "channel", "ann", "id", "1")
	if p := ann.get("/studio/callback?code=1+Ann&state=" + stateOf(p)); p.code != http.StatusForbidden || r.worldOf("tw", "ann") != "" {
		t.Errorf("back from Twitch = %d, ann in %q", p.code, r.worldOf("tw", "ann"))
	}
	r.consistent("taken out")
}

// At the limit nobody new gets in, and whoever's in can still move around.
func TestStudioFull(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment, c.Network.MaxChannels = "open", 2 }) // the config's own is one
	bob := r.browser().signIn("twitch", "2 Bob")
	late := bob.post("/studio/connect", "platform", "twitch", "world", "shared")
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	if p := bob.get("/studio/callback?code=2+Bob&state=" + stateOf(late)); p.code != http.StatusConflict || !strings.Contains(p.body, "Sign-ups are full") {
		t.Errorf("full by the time he's back = %d %s", p.code, text(p.body))
	}
	if p := bob.connect("twitch", "2 Bob", "shared", ""); p.code != http.StatusConflict || r.worldOf("tw", "bob") != "" {
		t.Errorf("full = %d, bob in %q", p.code, r.worldOf("tw", "bob"))
	}
	if body := bob.get("/studio").body; !strings.Contains(body, "as many Twitch chats as it can") || strings.Contains(body, "Connect your Twitch channel") {
		t.Errorf("bob's page = %s", text(body))
	}
	ann.mustConnect("twitch", "1 Ann", "own", "").mustConnect("twitch", "1 NewAnn", "own", "")
	r.browser().signIn("kick", "5 Kay").mustConnect("kick", "5 Kay", "shared", "") // counted on its own
	r.consistent("full")
	ann.post("/studio/leave", "platform", "twitch", "channel", "newann")
	bob.mustConnect("twitch", "2 Bob", "shared", "")
}

// Everywhere that talks about codes says who has them.
func TestStudioNamesTheContact(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Contact = ContactConfig{Name: "Zoe <3", URL: "https://zoe.example"} })
	const link = `<a href="https://zoe.example">Zoe &lt;3</a>`
	ann := r.browser().signIn("twitch", "1 Ann")
	for name, p := range map[string]reply{"signed out": r.browser().get("/studio"), "signed in": ann.get("/studio"), "the front page": r.browser().get("/")} {
		if !strings.Contains(p.body, link) || strings.Contains(p.body, "whoever runs") {
			t.Errorf("%s doesn't say who to ask: %s", name, text(p.body))
		}
	}
	if p := ann.connect("twitch", "1 Ann", "shared", "nope"); !strings.Contains(p.body, "from Zoe &lt;3.") {
		t.Errorf("a wrong code = %s", text(p.body))
	}
}

// The operator hears about everybody who's new or gone, and nothing else.
func TestStudioTellsTheOperator(t *testing.T) {
	var mu sync.Mutex
	var got []string
	discord := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var m struct{ Content string }
		_ = json.NewDecoder(q.Body).Decode(&m)
		mu.Lock()
		got = append(got, m.Content)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discord.Close()
	was := http.DefaultTransport
	http.DefaultTransport = discord.Client().Transport
	defer func() { http.DefaultTransport = was }()
	t.Setenv("TEST_ALERTS", discord.URL+"/s3cret")
	r := newStudio(t, func(c *Config) {
		c.Network.Enrollment, c.Network.MaxChannels, c.Network.AlertsWebhookEnv = "open", 3, "TEST_ALERTS"
	})
	go r.alerts.Run(t.Context())

	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	ann.mustConnect("twitch", "1 Ann", "shared", "").mustConnect("twitch", "1 Ann", "own", "") // she's not new any more
	r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "own", "")
	r.browser().signIn("twitch", "3 Cat").connect("twitch", "3 Cat", "shared", "") // full
	ann.post("/studio/leave", "platform", "twitch", "channel", "ann")

	want := []string{
		"**Ann** (Twitch, <https://www.twitch.tv/ann>) signed up. They're in the shared world. 2 of 3 Twitch places taken.",
		"**Bob** (Twitch, <https://www.twitch.tv/bob>) signed up. They have a world of their own, bob. 3 of 3 Twitch places taken.",
		"That was the last Twitch place. New streamers are told that sign-ups are full.",
		"**Ann** (Twitch, <https://www.twitch.tv/ann>) left. 2 of 3 Twitch places taken.",
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		now := slices.Clone(got)
		mu.Unlock()
		if slices.Equal(now, want) {
			return
		}
		if len(now) > len(want) || time.Now().After(deadline) {
			t.Fatalf("told:\n%s\nwant:\n%s", strings.Join(now, "\n"), strings.Join(want, "\n"))
		}
	}
}

// No address yet, or a bad one: sign-ups work, and the log doesn't repeat it.
func TestStudioWithoutAnAlertsAddress(t *testing.T) {
	for _, address := range []string{"", "s3cret-not-an-address"} {
		t.Setenv("TEST_ALERTS", address)
		r := newStudio(t, func(c *Config) { c.Network.Enrollment, c.Network.AlertsWebhookEnv = "open", "TEST_ALERTS" })
		if r.alerts != nil {
			t.Errorf("%q: alerts are on", address)
		}
		r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	}
}

// The list of who's live has whoever's on air and wants to be there, and it's theirs
// to change.
func TestStudioLiveList(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	startServer(t, r.Server)
	ann, bob := r.browser().signIn("twitch", "1 Ann"), r.browser().signIn("twitch", "2 Bob")
	connect := func(b *browser, who string, form ...string) {
		t.Helper()
		p := b.post("/studio/connect", append([]string{"platform", "twitch"}, form...)...)
		if p := b.get("/studio/callback?code=" + url.QueryEscape(who) + "&state=" + stateOf(p)); p.code != http.StatusSeeOther {
			t.Fatalf("connecting %s = %d %s", who, p.code, text(p.body))
		}
	}
	connect(ann, "1 Ann", "world", "shared", "listed", "1")
	connect(bob, "2 Bob", "world", "own") // he unticked it
	list := func() string {
		t.Helper()
		var rows []struct{ Name, URL, World string }
		must(t, json.Unmarshal([]byte(r.browser().get("/front/live.json").body), &rows))
		var out []string
		for _, w := range rows {
			out = append(out, w.Name+" "+w.URL+" "+w.World)
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	const anns, bobs = "Ann on Twitch https://www.twitch.tv/ann everyone", "Bob on Twitch https://www.twitch.tv/bob bob"
	if got := list(); got != "" {
		t.Errorf("nobody's live, and the list is %s", got)
	}
	r.hub("tw").Live("ann", true)
	r.hub("tw").Live("bob", true)
	if got := list(); got != anns {
		t.Errorf("the list = %s; want only Ann", got)
	}
	if body := r.browser().get("/").body; !strings.Contains(body, "Live now") || !strings.Contains(body, "Ann on Twitch") || strings.Contains(body, "Bob") {
		t.Errorf("the front page = %s", text(body))
	}

	if p := ann.post("/studio/listed", "platform", "twitch", "channel", "bob", "listed", "1"); p.code != http.StatusNotFound {
		t.Errorf("Ann listing Bob = %d", p.code)
	}
	if p := bob.post("/studio/listed", "platform", "twitch", "channel", "bob", "listed", "1"); p.code != http.StatusSeeOther {
		t.Errorf("listing himself = %d", p.code)
	}
	if got := list(); got != anns+", "+bobs {
		t.Errorf("the list = %s; want both", got)
	}
	connect(bob, "2 Bob", "world", "shared", "listed", "1")
	ann.post("/studio/listed", "platform", "twitch", "channel", "ann")
	r.restart()
	r.hub("tw").Live("ann", true)
	r.hub("tw").Live("bob", true)
	if got := list(); got != strings.TrimSuffix(bobs, " bob")+" everyone" {
		t.Errorf("after a restart the list = %s; want only Bob, in the shared world", got)
	}
}

// A streamer can keep the bot out of their chat. The game goes on: it knows when
// they're live, their viewers play from its page, and cheers still count. Only the
// chat falls silent, both ways.
func TestStudioPageOnly(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	startServer(t, r.Server)
	ann, bob := r.browser().signIn("twitch", "1 Ann"), r.browser().signIn("twitch", "2 Bob")
	p := ann.post("/studio/connect", "platform", "twitch", "world", "own", "page_only", "1")
	if p = ann.get("/studio/callback?code=1+Ann&state=" + stateOf(p)); p.code != http.StatusSeeOther {
		t.Fatalf("connecting = %d %s", p.code, text(p.body))
	}
	info := func() string { return r.browser().get("/w/ann/api/world").body }
	quiet := func(when string, want bool) {
		t.Helper()
		if got := r.hub("tw").PageOnly("ann"); got != want {
			t.Errorf("%s: page-only %v", when, got)
		}
		if got := strings.Contains(info(), `"page_only":true`); got != want {
			t.Errorf("%s: the page thinks page-only %v", when, got)
		}
		before := len(r.tw.saidTo("ann"))
		r.hub("tw").Deliver(line("ann", "viewer", "!rpg"))
		boundSender{s: r.Server, w: r.World("ann")}.Say("tw", "ann", "news")
		if silent := len(r.tw.saidTo("ann")) == before; silent != want {
			t.Errorf("%s: silent %v in chat: %s", when, silent, r.tw.saidTo("ann"))
		}
	}
	quiet("signed up that way", true)
	if body := ann.get("/studio?done=connected-page").body; !strings.Contains(body, "Let the bot into my chat") || !strings.Contains(body, "stays out of your chat") {
		t.Errorf("the studio = %s", text(body))
	}
	r.hub("tw").Live("ann", true)
	if !strings.Contains(info(), `"live":true`) {
		t.Error("it doesn't know she's live")
	}

	if p := bob.post("/studio/page-only", "platform", "twitch", "channel", "ann"); p.code != http.StatusNotFound {
		t.Errorf("Bob letting the bot into Ann's chat = %d", p.code)
	}
	quiet("after Bob tried", true)
	nudges := r.tw.nudged()
	if p := ann.post("/studio/page-only", "platform", "twitch", "channel", "ann"); p.code != http.StatusSeeOther {
		t.Errorf("letting it in = %d", p.code)
	}
	if r.tw.nudged() != strings.TrimSpace(nudges+" ann") {
		t.Errorf("the adapter wasn't told: %q, then %q", nudges, r.tw.nudged())
	}
	quiet("let in", false)
	ann.post("/studio/page-only", "platform", "twitch", "channel", "ann", "page_only", "1")
	quiet("out again", true)
	r.restart()
	startServer(t, r.Server)
	quiet("after a restart", true)
}

// Kick can't do it, whatever the form says.
func TestStudioPageOnlyNotOnKick(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("kick", "1 Ann")
	if strings.Contains(ann.get("/studio").body, "page_only") {
		t.Error("it's on the form")
	}
	p := ann.post("/studio/connect", "platform", "kick", "world", "shared", "page_only", "1")
	ann.get("/studio/callback?code=1+Ann&state=" + stateOf(p))
	if c, ok := r.Channel("ki", "ann"); !ok || c.PageOnly {
		t.Errorf("signed up as %+v, %v", c, ok)
	}
	if p := ann.post("/studio/page-only", "platform", "kick", "channel", "ann", "page_only", "1"); p.code != http.StatusBadRequest || !strings.Contains(p.body, "Not on Kick") {
		t.Errorf("switching = %d %s", p.code, text(p.body))
	}
}

// On YouTube it says what still counts, and can be ticked or switched later.
func TestStudioPageOnlyOnYouTube(t *testing.T) {
	const tube = "UCannieannieannieanniean"
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	ann := r.browser().signIn("youtube", tube+" Ann")
	if p := text(ann.get("/studio").body); !strings.Contains(p, "Your Super Chats still count. New memberships don") || strings.Contains(p, "subs and cheers") {
		t.Errorf("the form says %s", p)
	}
	p := ann.post("/studio/connect", "platform", "youtube", "world", "shared", "page_only", "1")
	ann.get("/studio/callback?code=" + strings.ReplaceAll(tube+" Ann", " ", "+") + "&state=" + stateOf(p))
	if c, ok := r.Channel("yt", tube); !ok || !c.PageOnly {
		t.Fatalf("signed up as %+v, %v", c, ok)
	}
	for _, on := range []string{"", "1"} {
		if p := ann.post("/studio/page-only", "platform", "youtube", "channel", tube, "page_only", on); p.code != http.StatusSeeOther {
			t.Fatalf("switching to %q = %d %s", on, p.code, text(p.body))
		}
		if c, _ := r.Channel("yt", tube); c.PageOnly != (on != "") {
			t.Errorf("after %q: %+v", on, c)
		}
	}
}

// Connecting again in the same world can change what's ticked, and says so truthfully.
// Moving to another keeps the stream live.
func TestStudioConnectAgainChangesTheBoxes(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	startServer(t, r.Server)
	ann := r.browser().signIn("twitch", "1 Ann")
	connect := func(form ...string) asConnected {
		t.Helper()
		p := ann.post("/studio/connect", append([]string{"platform", "twitch"}, form...)...)
		if p = ann.get("/studio/callback?code=1+Ann&state=" + stateOf(p)); p.code != http.StatusSeeOther {
			t.Fatalf("connecting = %d %s", p.code, text(p.body))
		}
		c, _ := r.Channel("tw", "ann")
		return asConnected{c.World, c.Listed, c.PageOnly}
	}
	for i, c := range []struct {
		form []string
		want asConnected
	}{
		{[]string{"world", "shared", "listed", "1"}, asConnected{"everyone", true, false}},
		{[]string{"world", "shared", "page_only", "1"}, asConnected{"everyone", false, true}},
		{[]string{"world", "shared", "listed", "1"}, asConnected{"everyone", true, false}},
		{[]string{"world", "own", "listed", "1", "page_only", "1"}, asConnected{"ann", true, true}},
	} {
		if got := connect(c.form...); got != c.want {
			t.Errorf("%d: connected as %+v; want %+v", i, got, c.want)
		}
		if i == 0 {
			r.hub("tw").Live("ann", true)
		}
	}
	if body := r.browser().get("/w/ann/api/world").body; !strings.Contains(body, `"live":true`) {
		t.Error("she was live, moved, and her world doesn't know")
	}
	if body := r.browser().get("/").body; !strings.Contains(body, "Ann on Twitch") || !strings.Contains(body, "Join on that page, not in chat") {
		t.Errorf("the front page = %s", text(body))
	}
	nudges := r.tw.nudged()
	ann.post("/studio/page-only", "platform", "twitch", "channel", "ann", "page_only", "1") // as it is
	if got := r.tw.nudged(); got != nudges {
		t.Errorf("nothing changed, and the adapter was told: %q, then %q", nudges, got)
	}
	r.restart()
	if c, _ := r.Channel("tw", "ann"); !c.PageOnly || !c.Listed || c.World != "ann" {
		t.Errorf("after a restart: %+v", c)
	}
}

// asConnected is what there is to change when a streamer connects again.
type asConnected struct {
	World            string
	Listed, PageOnly bool
}
