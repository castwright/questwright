package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
)

const adminConfig = `
store: memory
adapters:
  - {name: tw, type: twitch}
  - {name: tw2, type: twitch}
  - {name: yt, type: youtube}
  - {name: libera, type: irc}
  - {name: disc, type: discord}
worlds:
  - id: alpha
    ruleset: stream
    channels:
      - {network: tw, channel: streamer}
      - {network: tw2, channel: streamer}
      - {network: yt, channel: UCstreamer}
      - {network: libera, channel: "#idle"}
      - {network: disc, channel: "555"}
    admins:
      - {network: tw, account: "42"}
      - {network: yt, account: UCadmin}
      - {network: libera, account: Boss}
      - {network: disc, account: 123456789012345678}
  - id: beta
    ruleset: stream
    channels:
      - {network: tw, channel: other}
`

// adminServer runs adminConfig on fakes, keyed by network.
func adminServer(t *testing.T) (*Server, map[string]*fakeAdapter) {
	t.Helper()
	cfg, err := Parse([]byte(adminConfig))
	if err != nil {
		t.Fatal(err)
	}
	fakes := map[string]*fakeAdapter{}
	for _, a := range cfg.Adapters {
		fakes[a.Name] = newFake()
	}
	types := adapter.Types{}
	for _, typ := range []string{"twitch", "youtube", "irc", "discord"} {
		types[typ] = func(name string, _ func(any) error, _ *slog.Logger) (adapter.Adapter, error) { return fakes[name], nil }
	}
	srv, err := New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, fakes
}

// An admin is one account on one network, in one world. A nick proves nothing.
func TestWhoIsAnAdmin(t *testing.T) {
	const refused, obeyed = "the gods do not heed you", "the realm freezes"
	for _, c := range []struct {
		name, network string
		msg           chat.Message
		want          string
	}{
		{"the admin", "tw", chat.Message{Channel: "streamer", Nick: "dana", Account: "42"}, obeyed},
		{"the admin, renamed", "tw", chat.Message{Channel: "streamer", Nick: "someone_else", Account: "42"}, obeyed},
		{"nobody verified", "tw", chat.Message{Channel: "streamer", Nick: "dana"}, refused},
		{"a nick that's the admin's ID", "tw", chat.Message{Channel: "streamer", Nick: "42"}, refused},
		{"that nick on another account", "tw", chat.Message{Channel: "streamer", Nick: "42", Account: "43"}, refused},
		{"the same ID on another network", "tw2", chat.Message{Channel: "streamer", Nick: "dana", Account: "42"}, refused},
		{"the same ID on another platform", "disc", chat.Message{Channel: "555", Nick: "dana", Account: "42"}, refused},
		{"another world's admin", "tw", chat.Message{Channel: "other", Nick: "dana", Account: "42"}, refused},
		{"YouTube", "yt", chat.Message{Channel: "UCstreamer", Nick: "dana", Account: "UCadmin"}, obeyed},
		{"YouTube IDs are case-sensitive", "yt", chat.Message{Channel: "UCstreamer", Nick: "dana", Account: "UCADMIN"}, refused},
		{"an ID written as a number", "disc", chat.Message{Channel: "555", Nick: "dana", Account: "123456789012345678"}, obeyed},
		{"IRC, logged in", "libera", chat.Message{Channel: "#idle", Nick: "away", Account: "Boss"}, obeyed},
		{"IRC accounts ignore case", "libera", chat.Message{Channel: "#idle", Nick: "away", Account: "boss"}, obeyed},
		{"IRC, the nick but not logged in", "libera", chat.Message{Channel: "#idle", Nick: "Boss"}, refused},
		{"IRC, the nick on another account", "libera", chat.Message{Channel: "#idle", Nick: "Boss", Account: "mallory"}, refused},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, fakes := adminServer(t)
			c.msg.Text = "!rpg pause"
			(&hub{s: srv, name: c.network, log: quietLog()}).Deliver(c.msg)
			if got := fakes[c.network].saidTo(c.msg.Channel); !strings.Contains(got, c.want) {
				t.Errorf("answer = %q; want %q", got, c.want)
			}
		})
	}
}

func TestParseRejectsBadAdmins(t *testing.T) {
	const head = `
store: memory
adapters:
  - {name: tw, type: twitch}
  - {name: yt, type: youtube}
  - {name: libera, type: irc}
  - {name: kick, type: kick}
worlds:
  - id: alpha
    channels:
      - {network: tw, channel: streamer}
      - {network: yt, channel: UCstreamer}
      - {network: libera, channel: "#idle"}
    admins:
      - {network: tw, account: "42"}
      - `
	for name, c := range map[string]struct{ entry, want string }{
		"no network":            {`{account: "42"}`, "network is required"},
		"unknown network":       {`{network: twich, account: "42"}`, `no adapter named "twich"`},
		"no account":            {`{network: tw}`, "account is required"},
		"empty account":         {`{network: tw, account: ""}`, "account is required"},
		"blank account":         {`{network: libera, account: "  "}`, "account is required"},
		"network not in world":  {`{network: kick, account: "42"}`, `no channel on "kick"`},
		"a Twitch name":         {`{network: tw, account: dana}`, `"dana"`},
		"a YouTube handle":      {`{network: yt, account: "@dana"}`, `"@dana"`},
		"IRC for not logged in": {`{network: libera, account: "*"}`, `"*"`},
		"by nick":               {`{network: libera, nick: dana}`, "nick"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(head + c.entry + "\n"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse error = %v; want it to mention %q", err, c.want)
			}
			if name != "by nick" && !strings.Contains(err.Error(), "worlds (alpha): admins[1]") {
				t.Errorf("Parse error = %v; want it to name the world and the entry", err)
			}
		})
	}
}

// How to play lists the admin commands only where someone can use them.
func TestHelpPageLeavesOutAdminCommands(t *testing.T) {
	srv, _ := adminServer(t)
	must(t, srv.AddWorld(t.Context(), WorldSpec{ID: "added"}))
	for world, want := range map[string]bool{"alpha": true, "beta": false, "added": false} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/w/"+world+"/api/help", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", world, rec.Code)
		}
		var help struct {
			Groups []game.HelpGroup
			Admin  *game.HelpGroup
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &help); err != nil {
			t.Fatal(err)
		}
		if len(help.Groups) == 0 || (help.Admin != nil) != want {
			t.Errorf("%s: admin commands listed = %v; want %v", world, help.Admin != nil, want)
		}
	}
}
