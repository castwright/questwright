package twitch

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connecttest"
	"github.com/castwright/questwright/internal/server"
)

// The whole thing through the server: connect the bot and the streamer at
// /connect, then a viewer plays from Twitch chat and a raid raises a boss.
func TestTwitchWorldEndToEnd(t *testing.T) {
	f := newFakeTwitch(t)
	f.live = []string{"100"}
	t.Setenv("QW_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	t.Setenv("QW_ADMIN", "let-me-in")
	t.Setenv("QW_TWITCH_SECRET", "csecret")
	quickRetry(t)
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
	connecttest.Connect(t, web.URL, "twitch-main|", "bot-code")
	connecttest.Connect(t, web.URL, "twitch-main|default", "streamer-code")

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
	defer func() {
		if t.Failed() {
			t.Log("subscriptions:", f.subscriptions())
		}
	}()
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	f.notify(chatSession, "m1", "channel.chat.message", map[string]any{
		"broadcaster_user_login": "streamer", "chatter_user_id": "42", "chatter_user_login": "viewer",
		"message": map[string]string{"text": "!rpg"},
	})
	waitFor(t, "the welcome in Twitch chat", func() bool { return strings.Contains(f.sentLines(), "100 900 welcome to the grind, viewer") })
	if !strings.Contains(f.badgedLines(), "welcome to the grind") {
		t.Error("the welcome went out without the app's own token, so with no Chat Bot badge")
	}

	events := f.sessionOf("streamer-token")
	f.notify(events, "e1", "channel.raid", map[string]any{"from_broadcaster_user_id": "77", "from_broadcaster_user_login": "raider", "viewers": 25})
	waitFor(t, "a world boss", func() bool {
		b, _ := game.ReadWorldBoss(context.Background(), srv.World("default").Store)
		return b != nil
	})
}
