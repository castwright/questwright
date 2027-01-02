package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/publicapi"
)

const testStreamToken = "test-stream-token-0123456789"

type overlayHero struct {
	Name string
	Chat []struct{ Platform, UserID, Login string }
}

func getOverlay(t *testing.T, web *httptest.Server, world, token string) (int, string, []overlayHero) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, web.URL+"/w/"+world+"/api/overlay", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var raw struct {
		Heroes []struct {
			Name string
			Chat []struct {
				Platform string
				UserID   string `json:"user_id"`
				Login    string
			}
		}
	}
	_ = json.Unmarshal(body, &raw)
	var out []overlayHero
	for _, h := range raw.Heroes {
		o := overlayHero{Name: h.Name}
		for _, c := range h.Chat {
			o.Chat = append(o.Chat, struct{ Platform, UserID, Login string }{c.Platform, c.UserID, c.Login})
		}
		out = append(out, o)
	}
	return resp.StatusCode, string(body), out
}

// overlayServer has a Twitch and YouTube world with a token, and a Discord
// world without one.
func overlayServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	t.Setenv("TEST_STREAM_TOKEN", testStreamToken)
	cfg := testConfig("stream", "stream")
	cfg.HTTP.PublicAPI = true
	cfg.Adapters = []AdapterConfig{{Name: "tw", Type: "twitch"}, {Name: "yt", Type: "youtube"}, {Name: "dis", Type: "discord"}}
	cfg.Worlds[0].StreamTokenEnv = "TEST_STREAM_TOKEN"
	cfg.Worlds[0].BaseTTL = Duration(time.Minute) // whole seconds, so a godsend has something to cut
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "tw", Channel: "streamer"}, {Network: "yt", Channel: "UCx"}}
	cfg.Worlds[1].Channels = []ChannelBinding{{Network: "dis", Channel: "9"}}
	types := adapter.Types{}
	for _, typ := range []string{"twitch", "youtube", "discord"} {
		types[typ] = fakeTypes(map[string]*fakeAdapter{"tw": newFake(), "yt": newFake(), "dis": newFake()})["fake"]
	}
	srv, err := New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	goLive(srv, "streamer")
	web := httptest.NewServer(srv.Handler())
	t.Cleanup(web.Close)
	return srv, web
}

func playsAs(srv *Server, network, channel, nick, id string) {
	(&hub{s: srv, name: network, log: quietLog()}).Deliver(chat.Message{Channel: channel, Nick: nick, Account: id, Text: "!rpg"})
}

// linkForTest links a platform identity to acct the way the web flow does.
func linkForTest(srv *Server, acct, id string) error {
	ctx := context.Background()
	m := srv.World("default").accounts
	p, err := m.PlanLink(ctx, acct, id)
	if err != nil {
		return err
	}
	return m.Link(ctx, p)
}

func TestOverlayNamesTheChatters(t *testing.T) {
	srv, web := overlayServer(t)
	playsAs(srv, "tw", "streamer", "Bob_TV", "1234")
	playsAs(srv, "yt", "UCx", "Carol C", "UCcarol")

	code, body, heroes := getOverlay(t, web, "default", testStreamToken)
	if code != http.StatusOK || len(heroes) != 2 {
		t.Fatalf("%d %s; want two heroes", code, body)
	}
	for _, h := range heroes {
		if len(h.Chat) != 1 {
			t.Fatalf("%s's chatters = %+v; want one", h.Name, h.Chat)
		}
		c := h.Chat[0]
		switch h.Name {
		case "Bob_TV":
			if c.Platform != "twitch" || c.UserID != "1234" || c.Login != "bob_tv" {
				t.Errorf("Bob = %+v", c)
			}
		case "Carol C": // display names aren't unique, so there's no login to give
			if c.Platform != "youtube" || c.UserID != "UCcarol" || c.Login != "" {
				t.Errorf("Carol = %+v", c)
			}
		default:
			t.Errorf("unexpected hero %q", h.Name)
		}
	}

	playsAs(srv, "tw", "streamer", "bobby", "1234") // renamed
	if _, body, _ := getOverlay(t, web, "default", testStreamToken); !strings.Contains(body, `"login":"bobby"`) {
		t.Errorf("after a rename: %s", body)
	}
}

// A linked hero shows only what this world's own chats could: not that the
// same person is on Discord too, and not the account it's kept under.
func TestOverlayKeepsOtherLinksPrivate(t *testing.T) {
	srv, web := overlayServer(t)
	w := srv.World("default")
	const acct = "secret-account"
	for _, id := range []string{"twitch|1234", "youtube|UCbob", "discord|not-for-overlays"} {
		if err := linkForTest(srv, acct, id); err != nil {
			t.Fatal(err)
		}
	}
	playsAs(srv, "tw", "streamer", "bob", "1234")
	if !w.Game.IsOnline(acct) {
		t.Fatalf("online = %v; want the linked hero", w.Game.Online())
	}
	_, body, heroes := getOverlay(t, web, "default", testStreamToken)
	if len(heroes) != 1 || len(heroes[0].Chat) != 2 {
		t.Fatalf("%s; want one hero with a Twitch and a YouTube chatter", body)
	}
	// Hero IDs are random hex, so nothing here can turn up in one by chance.
	for _, private := range []string{acct, "discord", "not-for-overlays"} {
		if strings.Contains(body, private) {
			t.Errorf("%q got out: %s", private, body)
		}
	}
}

// A name picked on the web isn't a Twitch login: taking it for one would put
// their hero on whoever really has it.
func TestOverlayDoesNotTrustWebNames(t *testing.T) {
	srv, web := overlayServer(t)
	w := srv.World("default")
	w.Game.Enlist("twitch|666", "tw", "famous_streamer")
	w.Game.PresentHero("twitch|666", "tw", "streamer")
	_, body, heroes := getOverlay(t, web, "default", testStreamToken)
	if len(heroes) != 1 || len(heroes[0].Chat) != 1 || heroes[0].Chat[0].Login != "" {
		t.Fatalf("%s; want the hero with no login", body)
	}
}

func TestOverlayTokenIsPerWorld(t *testing.T) {
	_, web := overlayServer(t)
	if code, _, _ := getOverlay(t, web, "other", testStreamToken); code != http.StatusNotFound {
		t.Errorf("a world with no token = %d; want 404", code)
	}
	if code, _, _ := getOverlay(t, web, "default", "nope"); code != http.StatusUnauthorized {
		t.Errorf("wrong token = %d; want 401", code)
	}
}

func TestStreamTokenMustBeSetAndLong(t *testing.T) {
	for _, val := range []string{"", "short"} {
		t.Setenv("TEST_STREAM_TOKEN", val)
		cfg := testConfig("stream")
		cfg.Worlds[0].StreamTokenEnv = "TEST_STREAM_TOKEN"
		if _, err := New(cfg, nil, quietLog()); err == nil || !strings.Contains(err.Error(), "TEST_STREAM_TOKEN") || (val != "" && strings.Contains(err.Error(), val)) {
			t.Errorf("token %q: err = %v; want one naming the variable, not its value", val, err)
		}
	}
}

// A Twitch login can be renamed away and picked up by someone else. Only its
// latest wearer gets to be matched by it.
func TestOverlayLoginMovesToItsNewOwner(t *testing.T) {
	srv, web := overlayServer(t)
	playsAs(srv, "tw", "streamer", "bob", "1234")
	playsAs(srv, "tw", "streamer", "bob", "5678")
	srv.World("default").Game.PresentHero("twitch|1234", "tw", "streamer") // still here, in a game tab
	_, body, heroes := getOverlay(t, web, "default", testStreamToken)
	if len(heroes) != 2 || strings.Count(body, `"login":"bob"`) != 1 || !strings.Contains(body, `"user_id":"5678","login":"bob"`) {
		t.Fatalf("%s; want only 5678 as bob", body)
	}
}

func TestStreamTokensMustDiffer(t *testing.T) {
	t.Setenv("TEST_STREAM_TOKEN", testStreamToken)
	cfg := testConfig("stream", "stream")
	cfg.Worlds[0].StreamTokenEnv, cfg.Worlds[1].StreamTokenEnv = "TEST_STREAM_TOKEN", "TEST_STREAM_TOKEN"
	if _, err := New(cfg, nil, quietLog()); err == nil || strings.Contains(err.Error(), testStreamToken) {
		t.Errorf("err = %v; want a refusal that doesn't show the token", err)
	}
}

// What anyone can read must not say that two accounts are one person: not by
// showing a hero's key, and not by showing one hero under both names.
func TestPublicPagesKeepLinksPrivate(t *testing.T) {
	srv, web := overlayServer(t)
	w := srv.World("default")
	playsAs(srv, "tw", "streamer", "linda_tv", "77")
	if err := linkForTest(srv, "twitch|77", "youtube|UClinda"); err != nil {
		t.Fatal(err)
	}
	playsAs(srv, "yt", "UCx", "Linda Streams", "UClinda")
	if code, body := postTip(t, web, "default", "t1"); code != http.StatusOK || !strings.Contains(body, `"accepted":true`) {
		t.Fatalf("tip: %d %s", code, body) // puts her in the feed
	}
	w.Game.Tick() // puts her on the map
	id := game.HeroID(t.Context(), w.Store, "twitch|77")
	pages := map[string]string{
		"/w/default/api/boards": id, "/w/default/api/hall": id, "/w/default/api/hero/" + id: `"name":"linda_tv"`,
		"/w/default/api/world": `"players":[{"key":"` + id + `"`,
	}
	// Every public API route, so a new one can't skip this. Not all of them
	// name heroes.
	shows := map[string]string{"leaderboard": id, "heroes/{hero}": id, "feed": "linda_tv"}
	for _, route := range publicapi.Routes() {
		_, rest, _ := strings.Cut(route, "{id}/")
		pages[strings.NewReplacer("{id}", "default", "{hero}", id).Replace(route)] = shows[rest]
	}
	for path, shows := range pages {
		resp, err := http.Get(web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(b)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, shows) {
			t.Errorf("%s: %d, without %q", path, resp.StatusCode, shows)
		}
		for _, private := range []string{"Linda Streams", "UClinda", "twitch|77", "twitch%7C77"} {
			if strings.Contains(body, private) {
				t.Errorf("%s shows %q", path, private)
			}
		}
	}
	for _, path := range []string{
		"/w/default/api/hero/twitch%7C77",
		"/api/v1/worlds/default/heroes/twitch%7C77", "/api/v1/worlds/default/heroes/linda_tv",
	} {
		resp, err := http.Get(web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d; want 404, or it confirms whose hero is whose", path, resp.StatusCode)
		}
	}
}
