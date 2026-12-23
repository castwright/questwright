package twitch

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/server"
)

// connect runs the /connect sign-in for one target, as a browser would, with
// the fake Twitch answering code with a token.
func connect(t *testing.T, base, target, code string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.PostForm(base+"/connect/start", url.Values{"admin": {"let-me-in"}, "target": {target}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("start %s = %d %v", target, resp.StatusCode, err)
	}
	if !strings.Contains(loc.Query().Get("scope"), ":") {
		t.Fatalf("authorize URL has no scopes: %s", loc)
	}
	resp, err = c.Get(base + "/connect/callback?code=" + code + "&state=" + url.QueryEscape(loc.Query().Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback %s = %d:\n%s", target, resp.StatusCode, body)
	}
}

// The whole thing through the server: connect the bot and the streamer at
// /connect, then a viewer plays from Twitch chat and a raid raises a boss.
func TestTwitchWorldEndToEnd(t *testing.T) {
	f := newFakeTwitch(t)
	t.Setenv("QW_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	t.Setenv("QW_ADMIN", "let-me-in")
	t.Setenv("QW_TWITCH_SECRET", "csecret")
	ws := "ws" + strings.TrimPrefix(f.srv.URL, "http")
	cfg, err := server.Parse(fmt.Appendf(nil, `
store: memory
adapters:
  - name: twitch-main
    type: twitch
    api_url: %[1]s/helix
    id_url: %[1]s
    eventsub_url: %[2]s/ws
    chatters_interval: 50ms
    rate: {burst: 100, per_second: 100}
worlds:
  - id: default
    ruleset: stream
    interval: 1h
    channels: [{network: twitch-main, channel: streamer}]
http:
  addr: "127.0.0.1:0"
  public_url: "https://qw.example"
connections:
  secrets_key_env: QW_KEY
  admin_token_env: QW_ADMIN
  providers:
    twitch:
      client_id: cid
      client_secret_env: QW_TWITCH_SECRET
      auth_url: %[1]s/oauth2/authorize
      token_url: %[1]s/oauth2/token
`, f.srv.URL, ws))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(cfg, adapter.Types{"twitch": New()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(srv.Handler())
	defer web.Close()
	connect(t, web.URL, "twitch-main|", "bot-code")
	connect(t, web.URL, "twitch-main|default", "streamer-code")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
		_ = srv.Close()
	}()

	chatSession := f.sessionOf("bot-token")
	f.sessionOf("streamer-token")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	f.notify(chatSession, "m1", "channel.chat.message", map[string]any{
		"broadcaster_user_login": "streamer", "chatter_user_id": "42", "chatter_user_login": "viewer",
		"message": map[string]string{"text": "!rpg"},
	})
	waitFor(t, "the welcome in Twitch chat", func() bool { return strings.Contains(f.sentLines(), "100 900 welcome to the grind, viewer") })

	events := f.sessionOf("streamer-token")
	f.notify(events, "e1", "channel.raid", map[string]any{"from_broadcaster_user_id": "77", "from_broadcaster_user_login": "raider", "viewers": 25})
	waitFor(t, "a world boss", func() bool {
		b, _ := game.ReadWorldBoss(context.Background(), srv.World("default").Store)
		return b != nil
	})
}
