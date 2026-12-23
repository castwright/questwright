package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
)

const connConfig = `
store: %s
adapters:
  - {name: tw, type: fake}
  - {name: chat, type: fake}
worlds:
  - id: default
    channels:
      - {network: tw, channel: somestreamer}
      - {network: chat, channel: "#idle"}
  - id: other
http:
  addr: "127.0.0.1:0"
  public_url: "https://qw.example/"
connections:
  secrets_key_env: QW_TEST_KEY
  admin_token_env: QW_TEST_ADMIN
  providers:
    fake:
      client_id: cid
      client_secret_env: QW_TEST_SECRET
      auth_url: %s/authorize
      token_url: %s/token
      bot_scopes: [chat]
      channel_scopes: [channel]
`

func setConnEnv(t *testing.T) {
	t.Setenv("QW_TEST_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	t.Setenv("QW_TEST_ADMIN", "let-me-in")
	t.Setenv("QW_TEST_SECRET", "csecret")
}

// tokenEndpoint hands out numbered access tokens on refresh.
func tokenEndpoint(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "refresh_token" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": fmt.Sprintf("acc-%d", n.Add(1)), "token_type": "bearer", "expires_in": 3600,
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func connServer(t *testing.T, storeYAML, provider string) *Server {
	t.Helper()
	cfg, err := Parse(fmt.Appendf(nil, connConfig, storeYAML, provider, provider))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"tw": newFake(), "chat": newFake()}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// Every adapter whose type has a provider gets a bot grant and one per world
// it's bound in; the form lists them.
func TestConnectPageListsTargets(t *testing.T) {
	setConnEnv(t)
	srv := connServer(t, "memory", "https://unused.example")
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/connect")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	page := string(body)
	for _, want := range []string{"tw — bot account", "tw — channel for world default", "chat — bot account"} {
		if !strings.Contains(page, want) {
			t.Errorf("connect page lacks %q", want)
		}
	}
	if strings.Contains(page, "world other") {
		t.Error("a world with no channel on the adapter was offered")
	}
}

// A grant survives a restart (the store holds it, sealed), and an expired one
// refreshes through the provider and is saved again.
func TestGrantSurvivesRestartAndRefreshes(t *testing.T) {
	t.Run("redis", func(t *testing.T) {
		testGrantSurvivesRestart(t, fmt.Sprintf("{redis_addr: %q}", miniredis.RunT(t).Addr()))
	})
	t.Run("sqlite", func(t *testing.T) {
		testGrantSurvivesRestart(t, fmt.Sprintf("{sqlite_path: %q}", filepath.Join(t.TempDir(), "qw.db")))
	})
}

func testGrantSurvivesRestart(t *testing.T, storeYAML string) {
	setConnEnv(t)
	tokens, refreshes := tokenEndpoint(t)
	ctx := context.Background()

	first := connServer(t, storeYAML, tokens.URL)
	_ = first.vault.Put(ctx, connections.WorldKey("default", "tw"), connections.Token{
		AccessToken: "acc-live", RefreshToken: "ref", Expiry: time.Now().Add(time.Hour),
	})
	_ = first.vault.Put(ctx, connections.BotKey("tw"), connections.Token{
		AccessToken: "acc-stale", RefreshToken: "ref", Expiry: time.Now().Add(-time.Minute),
	})
	_ = first.Close()

	second := connServer(t, storeYAML, tokens.URL)
	defer second.Close()
	h := &hub{s: second, name: "tw", log: quietLog()}

	ts, err := h.ChannelGrant(ctx, "SomeStreamer")
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := ts.Token(); err != nil || tok.AccessToken != "acc-live" {
		t.Fatalf("channel grant after restart = %v, %v", tok, err)
	}

	bot, err := h.BotGrant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := bot.Token(); err != nil || tok.AccessToken != "acc-1" || refreshes.Load() != 1 {
		t.Fatalf("expired bot grant = %v, %v (refreshes %d)", tok, err, refreshes.Load())
	}
	if saved, _, _ := second.vault.Get(ctx, connections.BotKey("tw")); saved.AccessToken != "acc-1" {
		t.Fatalf("refreshed token wasn't saved: %+v", saved)
	}
}

func TestGrantErrors(t *testing.T) {
	setConnEnv(t)
	srv := connServer(t, "memory", "https://unused.example")
	defer srv.Close()
	ctx := context.Background()
	tw := &hub{s: srv, name: "tw", log: quietLog()}
	if _, err := tw.ChannelGrant(ctx, "#nowhere"); err == nil || !strings.Contains(err.Error(), "isn't bound") {
		t.Errorf("unbound channel: %v", err)
	}
	if _, err := tw.BotGrant(ctx); !errors.Is(err, connections.ErrReconnect) {
		t.Errorf("never connected: %v; want ErrReconnect", err)
	}

	cfg := testConfig("stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "fake"}}
	plain, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"net": newFake()}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if _, err := (&hub{s: plain, name: "net"}).BotGrant(ctx); err == nil || !strings.Contains(err.Error(), "no OAuth provider") {
		t.Errorf("no provider: %v", err)
	}
	var _ adapter.Hub = (*hub)(nil)
}

// No key or no admin token stops the server at start, not at first sign-in.
func TestConnectionsNeedKeyAndAdminToken(t *testing.T) {
	for name, unset := range map[string]string{"no key": "QW_TEST_KEY", "no admin token": "QW_TEST_ADMIN"} {
		t.Run(name, func(t *testing.T) {
			setConnEnv(t)
			t.Setenv(unset, "")
			cfg, err := Parse(fmt.Appendf(nil, connConfig, "memory", "https://x", "https://x"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"tw": newFake(), "chat": newFake()}), quietLog()); err == nil || !strings.Contains(err.Error(), unset) {
				t.Fatalf("New = %v; want an error naming %s", err, unset)
			}
		})
	}
}

func TestParseConnections(t *testing.T) {
	cfg, err := Parse([]byte(`
store: memory
adapters: [{name: tw, type: twitch}]
worlds: [{id: default}]
http: {public_url: "https://qw.example/"}
connections:
  secrets_key_env: K
  admin_token_env: A
  providers:
    twitch: {client_id: cid, client_secret_env: S}
`))
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Connections.Providers["twitch"]
	if p.AuthURL != connections.Endpoints["twitch"].AuthURL || len(p.ChannelScopes) == 0 || cfg.HTTP.PublicURL != "https://qw.example" {
		t.Fatalf("defaults not filled: %+v, public_url %q", p, cfg.HTTP.PublicURL)
	}

	head := "store: memory\nworlds: [{id: a}]\n"
	good := "  secrets_key_env: K\n  admin_token_env: A\n"
	cases := map[string]struct{ yaml, want string }{
		"no key env":      {head + "http: {public_url: https://x}\nconnections:\n  admin_token_env: A\n  providers: {twitch: {client_id: c, client_secret_env: S}}\n", "secrets_key_env"},
		"no admin env":    {head + "http: {public_url: https://x}\nconnections:\n  secrets_key_env: K\n  providers: {twitch: {client_id: c, client_secret_env: S}}\n", "admin_token_env"},
		"no public url":   {head + "connections:\n" + good + "  providers: {twitch: {client_id: c, client_secret_env: S}}\n", "public_url"},
		"no client id":    {head + "http: {public_url: https://x}\nconnections:\n" + good + "  providers: {twitch: {client_secret_env: S}}\n", "client_id"},
		"no secret env":   {head + "http: {public_url: https://x}\nconnections:\n" + good + "  providers: {twitch: {client_id: c}}\n", "client_secret_env"},
		"unknown, no URL": {head + "http: {public_url: https://x}\nconnections:\n" + good + "  providers: {myspace: {client_id: c, client_secret_env: S}}\n", "myspace"},
		"secret inline":   {head + "http: {public_url: https://x}\nconnections:\n" + good + "  providers: {twitch: {client_id: c, client_secret: hunter2}}\n", "client_secret"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse = %v; want it to mention %q", err, c.want)
			}
		})
	}
}
