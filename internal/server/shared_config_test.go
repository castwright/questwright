package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/presence"
)

const operatorToken = "the-operators-own-stream-token"

// shareDefault has streamers join the config's own world.
func shareDefault(c *Config) {
	c.Network.Enrollment, c.Network.SharedWorld = "open", "default"
	c.Worlds[0].Ruleset, c.Worlds[0].StreamTokenEnv = "stream", "QW_TEST_STREAM"
}

func newSharedConfig(t *testing.T, tweaks ...func(*Config)) *studioRig {
	t.Helper()
	t.Setenv("QW_TEST_STREAM", operatorToken)
	return newStudio(t, append([]func(*Config){shareDefault}, tweaks...)...)
}

func channelsOf(w WorldInfo) []string {
	var out []string
	for _, c := range w.Channels {
		out = append(out, c.Channel)
	}
	return out
}

func TestSharedConfigWorldJoinAndLeave(t *testing.T) {
	r := newSharedConfig(t)
	if ws := r.Worlds(); len(ws) != 1 || !ws[0].FromConfig || !ws[0].Open {
		t.Fatalf("worlds = %+v", ws)
	}
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	token := once(t, ann.post("/studio/token", "world", "default"))
	check := func(when string, want ...string) {
		t.Helper()
		if got := channelsOf(r.studio0("default")); !slices.Equal(got, want) {
			t.Errorf("%s: channels = %v; want %v", when, got, want)
		}
		r.consistent(when)
	}
	check("joined", "#home", "houseband", "ann")
	if c, _ := r.Channel("tw", "ann"); c.FromConfig {
		t.Error("ann's channel passes for the config's")
	}
	if c, _ := r.Channel("tw", "houseband"); !c.FromConfig {
		t.Error("the config's channel passes for a streamer's")
	}

	r.restart()
	check("after a restart", "#home", "houseband", "ann")
	if code, _, _ := getOverlay(t, r.web, "default", token); code != http.StatusOK {
		t.Errorf("ann's token after a restart = %d", code)
	}

	// Turning sign-ups off doesn't put anyone out.
	base := r.cfg
	r.cfg = func() *Config { c := base(); c.Network.Enrollment = "off"; return c }
	r.restart()
	check("with sign-ups off", "#home", "houseband", "ann")
	r.cfg = base
	r.restart()

	// What's in the config stays as it is.
	ctx := t.Context()
	house := ChannelSpec{Network: "tw", Channel: "houseband"}
	for name, err := range map[string]error{
		"remove the world":     r.RemoveWorld(ctx, "default"),
		"change its rules":     r.SetWorldRules(ctx, "default", true, true),
		"unbind its channel":   r.Unbind(ctx, "default", "tw", "houseband"),
		"move its channel":     r.MoveChannel(ctx, "default", house),
		"unlist its channel":   r.SetListed(ctx, "tw", "houseband", false),
		"page-only on a fixed": r.SetPageOnly(ctx, "tw", "houseband", true),
	} {
		if !errors.Is(err, ErrConfigWorld) {
			t.Errorf("%s = %v", name, err)
		}
	}
	check("after all that", "#home", "houseband", "ann")
	if p := r.browser().signIn("twitch", "9 Houseband").connect("twitch", "9 Houseband", "shared", ""); p.code != http.StatusConflict {
		t.Errorf("signing up the config's channel = %d", p.code)
	}

	if p := ann.post("/studio/leave", "platform", "twitch", "channel", "ann"); p.code >= 400 {
		t.Fatalf("leaving = %d %s", p.code, text(p.body))
	}
	check("left", "#home", "houseband")
	if code, _, _ := getOverlay(t, r.web, "default", token); code != http.StatusUnauthorized {
		t.Errorf("ann's token after leaving = %d", code)
	}
}

// A streamer with a world of their own can come over, and go back.
func TestSharedConfigWorldSwitch(t *testing.T) {
	r := newSharedConfig(t)
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "own", "")
	for _, c := range []struct{ pick, in string }{{"shared", "default"}, {"own", "ann"}, {"shared", "default"}} {
		ann.mustConnect("twitch", "1 Ann", c.pick, "")
		if got := r.worldOf("tw", "ann"); got != c.in {
			t.Errorf("picked %s: plays in %q", c.pick, got)
		}
		r.consistent(c.pick)
	}
}

// The config's channels are one stream, and everyone who joined has their own.
func TestSharedConfigWorldKeepsStreamersApart(t *testing.T) {
	r := newSharedConfig(t)
	ann := r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	annToken := once(t, ann.post("/studio/token", "world", "default"))
	tw, w := r.hub("tw"), r.World("default")
	goLive(r.Server, "houseband", "ann")
	tw.Deliver(line("houseband", "housefan", "!rpg"))
	tw.Deliver(line("ann", "annfan", "!rpg"))

	house, anns := r.tw.saidTo("houseband"), r.tw.saidTo("ann")
	for range 10 {
		tw.StreamEvent(game.StreamEvent{Kind: game.Gift, Channel: "houseband", Count: 5})
	}
	if got := strings.TrimPrefix(r.tw.saidTo("ann"), anns); got != "" {
		t.Errorf("ann's chat heard about the operator's stream:\n%s", got)
	}
	if r.tw.saidTo("houseband") == house {
		t.Error("the operator's own chat heard nothing")
	}
	house = r.tw.saidTo("houseband")
	for range 10 {
		tw.StreamEvent(game.StreamEvent{Kind: game.Gift, Channel: "ann", Count: 5})
	}
	if got := strings.TrimPrefix(r.tw.saidTo("houseband"), house); got != "" {
		t.Errorf("the operator's chat heard about ann's stream:\n%s", got)
	}

	sees := func(token string) string {
		t.Helper()
		code, body, _ := getOverlay(t, r.web, "default", token)
		if code != http.StatusOK {
			t.Fatalf("overlay = %d %s", code, body)
		}
		return body
	}
	if got := sees(operatorToken); !strings.Contains(got, "housefan") || strings.Contains(got, "annfan") {
		t.Errorf("the operator's overlay = %s", got)
	}
	if got := sees(annToken); strings.Contains(got, "housefan") || !strings.Contains(got, "annfan") {
		t.Errorf("ann's overlay = %s", got)
	}
	for _, wrong := range []string{"", "nope", operatorToken + "x"} {
		if code, _, _ := getOverlay(t, r.web, "default", wrong); code != http.StatusUnauthorized {
			t.Errorf("token %q = %d", wrong, code)
		}
	}

	// The operator's viewers on another platform are still the operator's.
	w.Game.Absent("tw", "housefan", "id-housefan", presence.Timeout)
	cheer := game.StreamEvent{Kind: game.Cheer, Network: "tw", Channel: "houseband", Amount: 500}
	if w.Game.StreamEvent(cheer) {
		t.Error("with none of the operator's viewers here, their cheer helped someone else's")
	}
	r.hub("net").Deliver(line("#home", "ircfan", "!rpg"))
	if !w.Game.StreamEvent(cheer) {
		t.Error("a cheer on the operator's Twitch skipped their IRC viewer")
	}
}

// The operator may have granted access for the whole world, back when that's how it
// was done. It's no use to anyone who's joined.
func TestSharedConfigWorldGrants(t *testing.T) {
	r := newSharedConfig(t)
	r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	ctx := t.Context()
	must(t, r.vault.Put(ctx, connections.WorldKey("default", "tw"), connections.Token{AccessToken: "the operator's", Expiry: time.Now().Add(time.Hour)}))
	must(t, r.vault.Delete(ctx, connections.ChannelKey("tw", "ann")))
	if _, err := r.hub("tw").ChannelGrant(ctx, "houseband"); err != nil {
		t.Errorf("the config's channel: %v", err)
	}
	if _, err := r.hub("tw").ChannelGrant(ctx, "ann"); !errors.Is(err, connections.ErrReconnect) {
		t.Errorf("ann's channel got a grant that isn't ann's: %v", err)
	}
}

func TestSharedConfigWorldFrontPage(t *testing.T) {
	r := newSharedConfig(t)
	r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	ws := r.frontWorlds()
	if len(ws) != 1 || len(ws[0].Channels) != 1 || ws[0].Channels[0].Channel != "houseband" {
		t.Errorf("the front page names %+v", ws)
	}
	r.hub("tw").Live("ann", true)
	r.hub("tw").Live("houseband", true)
	live := func() (out []string) {
		for _, s := range r.liveNow() {
			out = append(out, s.Channel.Channel)
		}
		return out
	}
	if got := live(); !slices.Equal(got, []string{"houseband"}) {
		t.Errorf("ann didn't ask to be listed, but live now = %v", got)
	}
	must(t, r.SetListed(t.Context(), "tw", "ann", true))
	if got := live(); !slices.Equal(got, []string{"houseband", "ann"}) {
		t.Errorf("with ann listed, live now = %v", got)
	}
}

// Going live in one place has the operator's other channels looked at, and nobody else's.
func TestSharedConfigWorldGoingLive(t *testing.T) {
	r := newSharedConfig(t)
	r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	streams := map[string]string{}
	for _, c := range r.World("default").channels() {
		streams[c.channel] = c.stream()
	}
	if streams["houseband"] != streams["#home"] || streams["ann"] == streams["houseband"] {
		t.Errorf("streams = %v", streams)
	}
}

// Whoever shared the old world is still in when the config takes its name, but a
// streamer's own world isn't up for grabs.
func TestSharedConfigWorldTakesOver(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	r.browser().signIn("twitch", "1 Ann").mustConnect("twitch", "1 Ann", "shared", "")
	r.browser().signIn("twitch", "2 Bob").mustConnect("twitch", "2 Bob", "own", "")
	base := r.cfg
	takes := func(id string) func() *Config {
		return func() *Config {
			c := base()
			c.Worlds[0].ID, c.Worlds[0].Ruleset, c.Network.SharedWorld = id, "stream", id
			return c
		}
	}
	r.cfg = takes("everyone")
	r.restart()
	if got := channelsOf(r.studio0("everyone")); !slices.Equal(got, []string{"#home", "houseband", "ann"}) {
		t.Errorf("channels = %v", got)
	}
	must(t, r.Close())
	r.cfg = takes("bob")
	if err := r.start(); err == nil || !strings.Contains(err.Error(), "of their own") {
		t.Errorf("sharing bob's world = %v", err)
	}
	r.cfg = base
	must(t, r.start())
}
