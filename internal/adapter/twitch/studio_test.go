package twitch

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connecttest"
	"github.com/castwright/questwright/internal/server"
)

// hosted is a hosted network with nothing in it yet, over the fake Twitch.
type hosted struct {
	t    *testing.T
	f    *fakeTwitch
	cfg  string
	srv  *server.Server
	web  *httptest.Server
	stop func()
}

func (h *hosted) start() {
	h.t.Helper()
	cfg, err := server.Parse([]byte(h.cfg))
	if err != nil {
		h.t.Fatal(err)
	}
	h.srv, err = server.New(cfg, adapter.Types{"twitch": New()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		h.t.Fatal(err)
	}
	h.web = httptest.NewServer(h.srv.Handler())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.srv.Run(ctx) }()
	h.stop = func() {
		cancel()
		if err := <-done; err != nil {
			h.t.Errorf("Run = %v", err)
		}
		h.web.Close()
		_ = h.srv.Close()
	}
}

type visitor struct {
	h    *hosted
	c    *http.Client
	csrf string
}

func (h *hosted) visitor() *visitor {
	jar, _ := cookiejar.New(nil)
	return &visitor{h: h, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (v *visitor) read(resp *http.Response, err error) (code int, body, location string) {
	v.h.t.Helper()
	if err != nil {
		v.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header.Get("Location")
}

func (v *visitor) get(path string) (int, string, string) {
	v.h.t.Helper()
	return v.read(v.c.Get(v.h.web.URL + path))
}

func (v *visitor) post(path string, form url.Values) (int, string, string) {
	v.h.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	form.Set("csrf", v.csrf)
	return v.read(v.c.PostForm(v.h.web.URL+path, form))
}

func state(location string) string {
	u, _ := url.Parse(location)
	return url.QueryEscape(u.Query().Get("state"))
}

// enroll signs in with Twitch and connects that channel to the shared world.
func (h *hosted) enroll(code, invite string) *visitor {
	h.t.Helper()
	v := h.visitor()
	_, _, loc := v.get("/login/twitch")
	v.get("/login/callback?code=" + code + "&state=" + state(loc))
	_, me, _ := v.get("/login/me")
	var who struct{ CSRF string }
	_ = json.Unmarshal([]byte(me), &who)
	v.csrf = who.CSRF
	status, body, loc := v.post("/studio/connect", url.Values{"platform": {"twitch"}, "world": {"shared"}, "invite": {invite}})
	if m := onward.FindStringSubmatch(body); m != nil {
		loc = html.UnescapeString(m[1])
	}
	if status != http.StatusOK || !strings.Contains(loc, "channel%3Aread%3Asubscriptions") {
		h.t.Fatalf("connect = %d %s\n%s", status, loc, body)
	}
	if status, body, loc = v.get("/studio/callback?code=" + code + "&state=" + state(loc)); loc != "/studio?done=connected" {
		h.t.Fatalf("callback = %d %s\n%s", status, loc, body)
	}
	return v
}

var onward = regexp.MustCompile(`href="([^"]+/oauth2/authorize[^"]+)"`)

var copied = regexp.MustCompile(`<div class="once"><code>([^<]+)</code>`)

func (v *visitor) once(path string, form url.Values) string {
	v.h.t.Helper()
	status, body, _ := v.post(path, form)
	m := copied.FindStringSubmatch(body)
	if m == nil {
		v.h.t.Fatalf("%s = %d with nothing to copy:\n%s", path, status, body)
	}
	return m[1]
}

func (h *hosted) invites(n int) (codes []string) {
	h.t.Helper()
	op := h.visitor()
	op.post("/studio/invites/enter", url.Values{"admin": {"let-me-in"}})
	_, body, _ := op.get("/studio/invites")
	op.csrf = regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(body)[1]
	for range n {
		codes = append(codes, op.once("/studio/invites", nil))
	}
	return codes
}

// overlay is who a stream token sees, by name.
func (h *hosted) overlay(token string) (int, string) {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.web.URL+"/w/everyone/api/overlay", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	code, body, _ := h.visitor().read(http.DefaultClient.Do(req))
	return code, body
}

func (h *hosted) tip(token, id string) string {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.web.URL+"/w/everyone/api/tips",
		strings.NewReader(fmt.Sprintf(`{"id":%q,"at":%q,"cents":500}`, id, time.Now().Format(time.RFC3339))))
	req.Header.Set("Authorization", "Bearer "+token)
	_, body, _ := h.visitor().read(http.DefaultClient.Do(req))
	return body
}

func (h *hosted) say(channel, id, login, text string) {
	h.t.Helper()
	h.f.notify(h.f.sessionOf("bot-token"), fmt.Sprintf("m-%s-%s-%d", channel, id, time.Now().UnixNano()), "channel.chat.message", map[string]any{
		"broadcaster_user_login": channel, "chatter_user_id": id, "chatter_user_login": login,
		"message": map[string]string{"text": text},
	})
}

func (h *hosted) ttl(id string) int64 {
	h.t.Helper()
	sheet, err := h.srv.World("everyone").Store.HGetAll(h.t.Context(), "rpg:p:twitch|"+id)
	if err != nil {
		h.t.Fatal(err)
	}
	return sheet["ttl"]
}

// saidIn is what the bot said in a channel since the last from lines.
func (h *hosted) saidIn(channel string, from int) (lines []string, next int) {
	all := strings.Split(h.f.sentLines(), "\n")
	for _, l := range all[min(from, len(all)):] {
		if strings.HasPrefix(l, channel+" ") {
			lines = append(lines, l)
		}
	}
	return lines, len(all)
}

// Two streamers sign up with invites and share a world. A viewer of both has one
// hero, what happens on one's stream stays there, and after one leaves and the
// server restarts, exactly the other is back.
func TestHostedNetworkEndToEnd(t *testing.T) {
	f := newFakeTwitch(t)
	f.live = []string{"100", "200"}
	t.Setenv("QW_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	t.Setenv("QW_ADMIN", "let-me-in")
	t.Setenv("QW_TWITCH_SECRET", "csecret")
	h := &hosted{t: t, f: f, cfg: fmt.Sprintf(`
store: {sqlite_path: %[3]q}
adapters:
  - name: tw
    type: twitch
    api_url: %[1]s/helix
    id_url: %[1]s
    eventsub_url: %[2]s/ws
    chatters_interval: 50ms
    rate: {burst: 100, per_second: 100}
worlds: [{id: default, ruleset: stream, interval: 1h}]
http: {addr: "127.0.0.1:0", public_url: "http://qw.example"}
network: {enrollment: invite, shared_world: everyone}
connections:
  secrets_key_env: QW_KEY
  admin_token_env: QW_ADMIN
  providers:
    twitch: {client_id: cid, client_secret_env: QW_TWITCH_SECRET, auth_url: %[1]s/oauth2/authorize, token_url: %[1]s/oauth2/token, revoke_url: %[1]s/oauth2/revoke, api_url: %[1]s}
login:
  providers:
    twitch: {client_id: cid, client_secret_env: QW_TWITCH_SECRET, auth_url: %[1]s/oauth2/authorize, token_url: %[1]s/oauth2/token, api_url: %[1]s}
`, f.srv.URL, "ws"+strings.TrimPrefix(f.srv.URL, "http"), filepath.Join(t.TempDir(), "qw.db"))}
	h.start()
	defer func() { h.stop() }()
	connecttest.Connect(t, h.web.URL, "tw|", "bot-code")

	codes := h.invites(2)
	first, second := h.enroll("streamer-code", codes[0]), h.enroll("second-code", codes[1])
	listening := func(channels int) func() bool {
		return func() bool {
			subs := f.subscriptions()
			return strings.Count(subs, "channel.chat.message@bot-token") >= channels &&
				strings.Contains(subs, "channel.subscribe@streamer-token") && strings.Contains(subs, "channel.subscribe@second-token")
		}
	}
	waitFor(t, "both channels' subscriptions", listening(2))

	// One hero in both chats, and a viewer who's only in each.
	h.say("streamer", "42", "viewer", "!rpg")
	waitFor(t, "the welcome in the first chat", func() bool { return strings.Contains(f.sentLines(), "100 900 welcome to the grind, viewer") })
	h.say("second", "42", "viewer", "!rpg")
	h.say("second", "43", "regular", "!rpg")
	waitFor(t, "the welcome in the second chat", func() bool { return strings.Contains(f.sentLines(), "200 900 welcome to the grind, regular") })
	if strings.Contains(f.sentLines(), "200 900 welcome to the grind, viewer") {
		t.Error("the viewer of both was welcomed as somebody new in the second chat")
	}

	firstToken := first.once("/studio/token", url.Values{"world": {"everyone"}})
	secondToken := second.once("/studio/token", url.Values{"world": {"everyone"}})
	// The viewer of both counts for whichever chat they spoke in last.
	h.say("streamer", "42", "viewer", "back over here")
	waitFor(t, "viewer on the first streamer's overlay", func() bool { _, body := h.overlay(firstToken); return strings.Contains(body, `"viewer"`) })
	if _, body := h.overlay(firstToken); strings.Contains(body, "regular") {
		t.Errorf("the first streamer's overlay lists a viewer of the second's: %s", body)
	}
	if _, body := h.overlay(secondToken); !strings.Contains(body, "regular") || strings.Contains(body, `"viewer"`) {
		t.Errorf("the second streamer's overlay = %s; want just regular on it", body)
	}

	// A sub on the first channel is news there and nowhere else.
	_, from := h.saidIn("200", 0)
	f.notify(f.sessionOf("streamer-token"), "e1", "channel.subscribe", map[string]any{"user_id": "42", "user_login": "viewer", "tier": "1000"})
	waitFor(t, "the sub in the first chat", func() bool { l, _ := h.saidIn("100", from); return len(l) > 0 })
	if l, _ := h.saidIn("200", from); len(l) > 0 {
		t.Errorf("the second chat heard about it: %q", l)
	}
	before := h.ttl("43")
	for i := range 8 {
		if body := h.tip(firstToken, fmt.Sprint("t", i)); !strings.Contains(body, `"accepted":true`) {
			t.Fatalf("tip = %s", body)
		}
	}
	if h.ttl("43") != before {
		t.Error("tips to the first streamer helped the second's viewer")
	}

	// The first leaves.
	if status, body, _ := first.post("/studio/leave", url.Values{"platform": {"twitch"}, "channel": {"streamer"}}); status != http.StatusOK || !strings.Contains(body, "We've told Twitch") {
		t.Fatalf("leave = %d\n%s", status, body)
	}
	f.mu.Lock()
	revoked := f.revoked["streamer-token"] && !f.revoked["second-token"] && !f.revoked["bot-token"]
	f.mu.Unlock()
	if !revoked {
		t.Error("leaving should revoke that streamer's grant and no other")
	}
	check := func(when string) {
		t.Helper()
		if code, _ := h.overlay(firstToken); code != http.StatusUnauthorized {
			t.Errorf("%s: the first streamer's token = %d; want 401", when, code)
		}
		if code, _ := h.overlay(secondToken); code != http.StatusOK {
			t.Errorf("%s: the second streamer's token = %d", when, code)
		}
		if _, ok := h.srv.Channel("tw", "streamer"); ok {
			t.Errorf("%s: the first channel is still there", when)
		}
		if c, _ := h.srv.Channel("tw", "second"); c.World != "everyone" || c.ID != "200" {
			t.Errorf("%s: the second channel = %+v", when, c)
		}
		if h.ttl("42") == 0 || h.ttl("43") == 0 {
			t.Errorf("%s: a hero's gone", when)
		}
	}
	check("after leaving")

	h.stop()
	f.mu.Lock()
	f.subs = nil
	clear(f.owner)
	f.mu.Unlock()
	h.start()
	check("after a restart")
	waitFor(t, "the second channel's subscriptions", func() bool {
		return strings.Contains(f.subscriptions(), "channel.chat.message@bot-token") && strings.Contains(f.subscriptions(), "channel.subscribe@second-token")
	})
	if subs := f.subscriptions(); strings.Contains(subs, "streamer-token") || strings.Count(subs, "channel.chat.message@") != 1 {
		t.Errorf("after a restart it listens to more than it should: %s", subs)
	}
	h.say("second", "43", "regular", "!rpg")
	waitFor(t, "an answer in the second chat", func() bool { l, _ := h.saidIn("200", from); return len(l) > 0 })
	if _, body, _ := second.get("/studio"); !strings.Contains(body, "<strong>second</strong> plays in") {
		t.Errorf("the second streamer's page after a restart:\n%s", body)
	}
}
