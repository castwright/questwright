// Package connecttest runs a server with one adapter against a fake platform,
// and signs in through its real /connect pages. For the adapters' tests.
package connecttest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/server"
)

const config = `
store: memory
adapters:
  - {name: %[1]s, type: %[1]s, %[2]s}
worlds:
  - id: default
    ruleset: stream
    interval: 1h
    channels: [{network: %[1]s, channel: %[3]s}]
http:
  addr: "127.0.0.1:0"
  public_url: "https://qw.example"
connections:
  secrets_key_env: QW_KEY
  admin_token_env: QW_ADMIN
  providers:
    %[1]s:
      client_id: cid
      client_secret_env: QW_SECRET
      auth_url: %[4]s/authorize
      token_url: %[4]s/token
      api_url: %[4]s
`

// Server is a running server with nothing connected yet.
type Server struct {
	*server.Server
	platform, web string
}

// Start runs a server whose one adapter is called platform, is of that type and
// has settings (YAML, as in a flow mapping). Its world "default" plays in
// channel. It stops when the test ends.
func Start(t *testing.T, platform string, factory adapter.Factory, settings, channel string) *Server {
	t.Helper()
	t.Setenv("QW_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	t.Setenv("QW_ADMIN", "let-me-in")
	t.Setenv("QW_SECRET", "csecret")
	// The platform's sign-in: the code is the access token it's good for.
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": r.PostFormValue("code"), "refresh_token": "r", "expires_in": 14400, "token_type": "bearer",
		})
	}))
	t.Cleanup(idp.Close)
	cfg, err := server.Parse(fmt.Appendf(nil, config, platform, settings, channel, idp.URL))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(cfg, adapter.Types{platform: factory}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(srv.Handler())
	t.Cleanup(web.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
		_ = srv.Close()
	})
	return &Server{Server: srv, platform: platform, web: web.URL}
}

// ConnectChannel signs in at /connect for the world's channel, as whoever token
// belongs to.
func (s *Server) ConnectChannel(t *testing.T, token string) {
	t.Helper()
	Connect(t, s.web, s.platform+"|default", token)
}

// ConnectBot signs in at /connect for the bot account.
func (s *Server) ConnectBot(t *testing.T, token string) {
	t.Helper()
	Connect(t, s.web, s.platform+"|", token)
}

// Connect runs the /connect sign-in at base for one target, as a browser would,
// with the platform answering with code.
func Connect(t *testing.T, base, target, code string) {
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
