package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/presence"
)

type beatReply struct {
	Status     int
	Present    bool
	Superseded bool
	Reason     string
	Next       int
}

func sendBeat(t *testing.T, c *http.Client, web *httptest.Server, csrf, body string) beatReply {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, web.URL+"/w/default/api/heartbeat", strings.NewReader(body))
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := beatReply{Status: resp.StatusCode}
	_ = json.NewDecoder(resp.Body).Decode(&r)
	return r
}

const twitchBob = "twitch|1234"

func streamWorld(c *Config) { c.Worlds[0].Ruleset = "stream" }

func bobSays(srv *Server, text string) {
	srv.Deliver("default", chat.Message{Network: "tw", Channel: "somestreamer", Nick: "bob", Account: "1234", Text: text})
}

func twitchHub(srv *Server) *hub { return &hub{s: srv, name: "tw", log: quietLog()} }

// A signed-in tab keeps a hero online while the stream is live.
func TestHeartbeatEndToEnd(t *testing.T) {
	srv, web, _ := loginServer(t, streamWorld)
	w := srv.World("default")
	c, csrf := signInBrowser(t, web)
	const tab = `{"tab":"t1","visible":true,"player":{"playing":true,"muted":false}}`

	if r := sendBeat(t, c, web, csrf, tab); r.Status != 200 || r.Present || r.Reason != "no_hero" || r.Next != 60 {
		t.Fatalf("before playing = %+v", r)
	}
	bobSays(srv, "!rpg")
	w.Game.Absent("tw", "bob", "", presence.Timeout) // chat went quiet
	if r := sendBeat(t, c, web, csrf, tab); r.Present || r.Reason != "offline" {
		t.Fatalf("stream offline = %+v", r)
	}
	twitchHub(srv).Live("SomeStreamer", true)
	if r := sendBeat(t, c, web, csrf, tab); !r.Present || r.Reason != "" {
		t.Fatalf("stream live = %+v", r)
	}
	if !w.Game.IsOnline(twitchBob) {
		t.Fatal("the tab didn't put bob online")
	}
	if r := sendBeat(t, c, web, csrf, `{"tab":"t2"}`); !r.Present || r.Superseded {
		t.Fatalf("a second tab = %+v", r)
	}
	if r := sendBeat(t, c, web, csrf, tab); !r.Superseded {
		t.Fatalf("the first tab = %+v; want superseded", r)
	}
	if n := len(w.Game.Online()); n != 1 {
		t.Fatalf("%d heroes online for one viewer", n)
	}
}

func TestHeartbeatRefusals(t *testing.T) {
	_, web, _ := loginServer(t, streamWorld)
	if r := sendBeat(t, http.DefaultClient, web, "x", `{"tab":"t1"}`); r.Status != http.StatusUnauthorized {
		t.Errorf("signed out = %d", r.Status)
	}
	c, csrf := signInBrowser(t, web)
	if r := sendBeat(t, c, web, "wrong", `{"tab":"t1"}`); r.Status != http.StatusForbidden {
		t.Errorf("wrong CSRF token = %d", r.Status)
	}
	for _, body := range []string{"", "{}", `{"tab":"` + strings.Repeat("x", 65) + `"}`} {
		if r := sendBeat(t, c, web, csrf, body); r.Status != http.StatusBadRequest {
			t.Errorf("body %.20q = %d", body, r.Status)
		}
	}
	last := 0
	for range 11 {
		last = sendBeat(t, c, web, csrf, `{"tab":"t1"}`).Status
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("11th beat in a minute = %d", last)
	}
}

func TestHeartbeatClassicWorldUnsupported(t *testing.T) {
	_, web, _ := loginServer(t)
	c, csrf := signInBrowser(t, web)
	if r := sendBeat(t, c, web, csrf, `{"tab":"t1"}`); r.Present || r.Reason != "unsupported" {
		t.Fatalf("classic world = %+v", r)
	}
}

// Talking and being on the chatters list both count: a viewer stays online
// until neither has them, whichever ends first.
func TestLurkerOutlastsTheirLastMessage(t *testing.T) {
	for _, first := range []string{"message", "list"} {
		t.Run(first+" ends first", func(t *testing.T) {
			srv, _, _ := loginServer(t, streamWorld)
			w := srv.World("default")
			twitchHub(srv).Live("somestreamer", true)
			now := time.Now()
			w.activity = presence.NewActivity(10*time.Minute, func() time.Time { return now })
			t.Cleanup(w.activity.Attach(w.chatSink()))
			list := twitchHub(srv).Presence("somestreamer")
			list.Present("", "bob", "1234", "somestreamer")
			bobSays(srv, "!rpg")

			message := func() { now = now.Add(10 * time.Minute); w.activity.Sweep() }
			left := func() { list.Absent("", "bob", "", presence.Timeout) }
			ends := []func(){message, left}
			if first == "list" {
				ends = []func(){left, message}
			}
			ends[0]()
			if !w.Game.IsOnline(twitchBob) {
				t.Fatal("offline while the other source still has bob")
			}
			ends[1]()
			if w.Game.IsOnline(twitchBob) {
				t.Fatal("still online with nothing holding bob")
			}
		})
	}
}

// Strict: a Twitch viewer needs both the tab and the chatters list.
func TestStrictPresence(t *testing.T) {
	srv, _, _ := loginServer(t, streamWorld, func(c *Config) {
		c.Worlds[0].Presence.Strict = true
		c.Worlds[0].Live = liveAlways
	})
	w := srv.World("default")
	sink := twitchHub(srv).Presence("somestreamer")
	bobSays(srv, "!rpg")
	sink.Present("", "bob", "1234", "somestreamer")
	if w.Game.IsOnline(twitchBob) {
		t.Fatal("chat alone put bob online in a strict world")
	}
	if _, err := srv.accounts[0].SignIn(t.Context(), twitchBob, "Bob"); err != nil {
		t.Fatal(err)
	}
	if why := w.gate(twitchBob); why != "" {
		t.Fatalf("in chat: gate = %q", why)
	}
	if r := srv.heartbeat.Beat(presence.Beat{World: "default", Account: twitchBob, Session: "s", Tab: "t"}); !r.Present || !w.Game.IsOnline(twitchBob) {
		t.Fatalf("tab and chat = %+v", r)
	}
	sink.Absent("", "bob", "", presence.Timeout)
	if why := w.gate(twitchBob); why != "not_in_chat" {
		t.Fatalf("left chat: gate = %q", why)
	}

	// A hero from a platform with no chatters list only needs the tab, and
	// its own chat still counts.
	srv.Deliver("default", chat.Message{Network: "chat", Channel: "#idle", Nick: "al", Text: "!rpg"})
	if !w.Game.IsOnline("chat|al") {
		t.Fatal("strict changed another platform's chat presence")
	}
	if why := w.gate("chat|al"); why != "" {
		t.Fatalf("no Twitch identity: gate = %q", why)
	}
}

func TestWatchLive(t *testing.T) {
	types := map[string]string{"tw": "twitch", "yt": "youtube", "irc": "irc"}
	bind := func(nets ...string) (wc WorldConfig) {
		for _, n := range nets {
			wc.Channels = append(wc.Channels, ChannelBinding{Network: n, Channel: "c"})
		}
		return wc
	}
	if !newWatch(bind("irc"), types).isLive() {
		t.Error("a chat-only world has no stream to wait for")
	}
	wc := bind("tw")
	wc.Live = liveAlways
	if !newWatch(wc, types).isLive() {
		t.Error("live: always isn't")
	}
	w := newWatch(bind("tw", "yt", "irc"), types)
	if w.isLive() {
		t.Error("live before any stream said so")
	}
	w.setLive("tw", true)
	w.setLive("yt", true)
	w.setLive("tw", false)
	if !w.isLive() {
		t.Error("one of two streams ending took the world offline")
	}
	w.setLive("yt", false)
	if w.isLive() {
		t.Error("live with every stream over")
	}
}

func TestPresenceConfigValidation(t *testing.T) {
	const base = "store: memory\nadapters: [{name: tw, type: twitch}, {name: irc, type: irc}]\nworlds:\n  - "
	for world, want := range map[string]string{
		"{id: a, live: sometimes}": "live",
		"{id: a, presence: {strict: true}, channels: [{network: tw, channel: c}]}":                   "ruleset: stream",
		"{id: a, ruleset: stream, presence: {strict: true}, channels: [{network: irc, channel: c}]}": "Twitch channel",
	} {
		if _, err := Parse([]byte(base + world)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v; want %q", world, err, want)
		}
	}
	ok := "{id: a, ruleset: stream, live: always, presence: {strict: true}, channels: [{network: tw, channel: c}]}"
	if cfg, err := Parse([]byte(base + ok)); err != nil || !cfg.Worlds[0].Presence.Strict {
		t.Errorf("valid config: %v", err)
	}
}

// A viewer who has never chatted makes a hero from the page and is online with
// the next beat.
func TestEnlistFromTheWeb(t *testing.T) {
	srv, web, _ := loginServer(t, streamWorld)
	twitchHub(srv).Live("somestreamer", true)
	c, csrf := signInBrowser(t, web)
	enlist := func(token string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, web.URL+"/w/default/api/enlist", nil)
		req.Header.Set("X-CSRF-Token", token)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, _ := enlist("wrong"); code != http.StatusForbidden {
		t.Fatalf("wrong token = %d", code)
	}
	code, body := enlist(csrf)
	if code != http.StatusOK || !strings.Contains(body, `"name":"Bob"`) || !strings.Contains(body, `"stash":[]`) {
		t.Fatalf("enlist = %d %s", code, body)
	}
	if r := sendBeat(t, c, web, csrf, `{"tab":"t1"}`); !r.Present {
		t.Fatalf("beat = %+v", r)
	}
	// Again is harmless, and never resets a hero who's got somewhere.
	g := srv.World("default").Game
	bobSays(srv, "!rpg")
	g.SetAuthz(func(chat.Message) bool { return true })
	bobSays(srv, "!rpg setlevel bob 7")
	if code, _ := enlist(csrf); code != http.StatusOK {
		t.Fatalf("second enlist = %d", code)
	}
	if lvl, _ := g.HeroLevel(twitchBob); lvl != 7 {
		t.Fatalf("enlisting again left bob at level %d", lvl)
	}
}

// Classic worlds are about being in the channel, so there's no web way in.
func TestNoEnlistInClassic(t *testing.T) {
	_, web, _ := loginServer(t)
	c, csrf := signInBrowser(t, web)
	req, _ := http.NewRequest(http.MethodPost, web.URL+"/w/default/api/enlist", nil)
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("enlist = %d; want 404", resp.StatusCode)
	}
}

// The world snapshot says where to watch, and only that: other bindings are
// the operator's business.
func TestWorldNamesItsStreams(t *testing.T) {
	srv, _, _ := loginServer(t, streamWorld)
	twitchHub(srv).Live("somestreamer", true)
	got := srv.World("default").streamInfo()
	if !got.Live || got.Ruleset != "stream" || len(got.Channels) != 1 || got.Channels[0].Channel != "somestreamer" {
		t.Fatalf("stream info = %+v", got)
	}
}

// Two people with one name are two heroes online on Discord and YouTube, where
// names repeat. In classic and stream worlds alike, they don't trade places.
func TestSharedNicknamesOnPlatformsThatAllowThem(t *testing.T) {
	for _, platform := range []string{"discord", "youtube"} {
		for _, rules := range []string{"classic", "stream"} {
			t.Run(platform+" "+rules, func(t *testing.T) {
				cfg := testConfig(rules)
				cfg.Adapters = []AdapterConfig{{Name: "chatty", Type: platform}}
				cfg.Worlds[0].Channels = []ChannelBinding{{Network: "chatty", Channel: "1"}}
				fake := newFake()
				srv, err := New(cfg, adapter.Types{platform: func(string, func(any) error, *slog.Logger) (adapter.Adapter, error) { return fake, nil }}, quietLog())
				if err != nil {
					t.Fatal(err)
				}
				w := srv.World("default")
				now := time.Now()
				if w.activity != nil {
					shared := w.activity.Shared
					w.activity = presence.NewActivity(10*time.Minute, func() time.Time { return now })
					w.activity.Shared = shared
					t.Cleanup(w.activity.Attach(w.chatSink()))
				}
				h := &hub{s: srv, name: "chatty", log: quietLog()}
				h.Live("1", true)
				says := func(id, text string) {
					h.Deliver(chat.Message{Channel: "1", Nick: "Bob", Account: id, Text: text})
				}
				says("11", "!rpg")
				now = now.Add(6 * time.Minute)
				says("22", "!rpg")
				if got := len(w.Game.Online()); got != 2 {
					t.Fatalf("%d heroes online; want both Bobs", got)
				}
				if w.activity == nil {
					return
				}
				now = now.Add(5 * time.Minute)
				w.activity.Sweep()
				if on := w.Game.Online(); len(on) != 1 || !strings.Contains(fmt.Sprint(on), "22") {
					t.Fatalf("online = %v; want only the Bob who spoke last", on)
				}
			})
		}
	}
}
