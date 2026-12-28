package connections

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/store"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func newVault(t *testing.T) (*Vault, store.Store) {
	t.Helper()
	st := store.NewMem()
	v, err := NewVault(st, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return v, st
}

func TestVaultRoundTripIsEncrypted(t *testing.T) {
	v, st := newVault(t)
	ctx := context.Background()
	in := Token{AccessToken: "acc-SECRET", RefreshToken: "ref-SECRET", TokenType: "bearer",
		Expiry: time.Unix(1_900_000_000, 0).UTC(), Scopes: []string{"chat:read"}}
	key := WorldKey("default", "twitch-main")
	if key != "w:default:conn:twitch-main" || BotKey("twitch-main") != "conn:bot:twitch-main" {
		t.Fatalf("keys = %s, %s", key, BotKey("twitch-main"))
	}
	if err := v.Put(ctx, key, in); err != nil {
		t.Fatal(err)
	}
	raw, _ := st.GetStr(ctx, key)
	if raw == "" || strings.Contains(raw, "SECRET") || strings.Contains(raw, "chat:read") {
		t.Fatalf("stored value isn't sealed: %q", raw)
	}
	out, ok, err := v.Get(ctx, key)
	if err != nil || !ok {
		t.Fatalf("Get = %v, %v", ok, err)
	}
	if out.AccessToken != in.AccessToken || out.RefreshToken != in.RefreshToken || !out.Expiry.Equal(in.Expiry) || out.Scopes[0] != "chat:read" {
		t.Fatalf("round trip = %+v", out)
	}

	// A sealed token copied to another slot doesn't open.
	_ = st.SetStr(ctx, "w:other:conn:twitch-main", raw)
	if _, _, err := v.Get(ctx, "w:other:conn:twitch-main"); err == nil {
		t.Fatal("a token moved to another slot opened")
	}
	// Nor does it open with another key.
	other, _ := NewVault(st, []byte("fedcba9876543210fedcba9876543210"))
	if _, _, err := other.Get(ctx, key); err == nil {
		t.Fatal("a token opened with the wrong key")
	}
	if _, ok, err := v.Get(ctx, "conn:bot:nothing"); ok || err != nil {
		t.Fatalf("missing token: ok=%v err=%v", ok, err)
	}
}

func TestKeys(t *testing.T) {
	if _, err := NewVault(store.NewMem(), nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}
	if _, err := ParseKey(""); !errors.Is(err, ErrNoKey) {
		t.Fatalf("empty key: %v", err)
	}
	if _, err := ParseKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil || !strings.Contains(err.Error(), "32") {
		t.Fatalf("short key: %v", err)
	}
	if _, err := ParseKey("not base64 !!"); err == nil {
		t.Fatal("non-base64 key accepted")
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawURLEncoding} {
		if k, err := ParseKey(" " + enc.EncodeToString(testKey) + "\n"); err != nil || string(k) != string(testKey) {
			t.Fatalf("ParseKey = %q, %v", k, err)
		}
	}
}

// fakeProvider is an OAuth server: an authorize URL the test reads, and a
// token endpoint that checks PKCE on the code exchange and hands out
// numbered access tokens on refresh.
type fakeProvider struct {
	srv        *httptest.Server
	mu         sync.Mutex
	challenge  string
	refreshes  atomic.Int32
	rejectNext atomic.Bool
	busy       atomic.Int32 // answer refreshes with this status
	rotate     bool
}

func newFakeProvider(t *testing.T) *fakeProvider {
	p := &fakeProvider{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			p.mu.Lock()
			want := p.challenge
			p.mu.Unlock()
			if r.PostForm.Get("code") != "the-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != want {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "acc-0", "refresh_token": "ref-0", "token_type": "bearer",
				"expires_in": 3600, "scope": []string{"chat:read", "chat:edit"},
			})
		case "refresh_token":
			if code := p.busy.Load(); code != 0 {
				w.WriteHeader(int(code))
				return
			}
			if p.rejectNext.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"revoked"}`)
				return
			}
			n := p.refreshes.Add(1)
			resp := map[string]any{"access_token": fmt.Sprintf("acc-%d", n), "token_type": "bearer", "expires_in": 3600}
			if p.rotate {
				resp["refresh_token"] = fmt.Sprintf("ref-%d", n)
			}
			_ = json.NewEncoder(w).Encode(resp)
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeProvider) endpoint() Endpoint {
	return Endpoint{AuthURL: p.srv.URL + "/authorize", TokenURL: p.srv.URL + "/token",
		BotScopes: []string{"chat:read", "chat:edit"}, ChannelScopes: []string{"channel:bot"},
		AuthParams: map[string]string{"force_verify": "true"}}
}

func (p *fakeProvider) oauthConfig() *oauth2.Config {
	return Provider{ClientID: "cid", ClientSecret: "csecret", Endpoint: p.endpoint()}.config("", nil)
}

// A token near expiry is refreshed before it runs out, and the new one is
// saved, so a restart picks it up.
func TestTokenSourceRefreshesEarlyAndSaves(t *testing.T) {
	prov := newFakeProvider(t)
	prov.rotate = true
	v, _ := newVault(t)
	ctx := context.Background()
	key := WorldKey("default", "tw")
	_ = v.Put(ctx, key, Token{AccessToken: "acc-old", RefreshToken: "ref-old", Expiry: time.Now().Add(2 * time.Minute), Scopes: []string{"chat:read"}})

	ts, err := v.TokenSource(ctx, prov.oauthConfig(), key)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.Token()
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "acc-1" || prov.refreshes.Load() != 1 {
		t.Fatalf("token = %s after %d refreshes; want a refresh 2m before expiry", tok.AccessToken, prov.refreshes.Load())
	}
	saved, _, _ := v.Get(ctx, key)
	if saved.AccessToken != "acc-1" || saved.RefreshToken != "ref-1" || saved.Scopes[0] != "chat:read" {
		t.Fatalf("saved = %+v; want the refreshed token, rotated refresh token, scopes kept", saved)
	}
	// A fresh token is reused, not refreshed again.
	if tok, _ := ts.Token(); tok.AccessToken != "acc-1" || prov.refreshes.Load() != 1 {
		t.Fatalf("a fresh token was refreshed again (%s)", tok.AccessToken)
	}
}

func TestTokenSourceKeepsRefreshTokenWhenNotRotated(t *testing.T) {
	prov := newFakeProvider(t)
	v, _ := newVault(t)
	ctx := context.Background()
	_ = v.Put(ctx, BotKey("tw"), Token{AccessToken: "acc-old", RefreshToken: "ref-keep", Expiry: time.Now().Add(-time.Minute)})
	ts, _ := v.TokenSource(ctx, prov.oauthConfig(), BotKey("tw"))
	if _, err := ts.Token(); err != nil {
		t.Fatal(err)
	}
	if saved, _, _ := v.Get(ctx, BotKey("tw")); saved.RefreshToken != "ref-keep" {
		t.Fatalf("refresh token = %q; want it kept", saved.RefreshToken)
	}
}

func TestTokenSourceNeedsReconnect(t *testing.T) {
	prov := newFakeProvider(t)
	v, _ := newVault(t)
	ctx := context.Background()
	if _, err := v.TokenSource(ctx, prov.oauthConfig(), BotKey("none")); !errors.Is(err, ErrReconnect) {
		t.Fatalf("no grant: %v; want ErrReconnect", err)
	}

	_ = v.Put(ctx, BotKey("tw"), Token{AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)})
	prov.rejectNext.Store(true)
	ts, _ := v.TokenSource(ctx, prov.oauthConfig(), BotKey("tw"))
	if _, err := ts.Token(); !errors.Is(err, ErrReconnect) {
		t.Fatalf("revoked refresh: %v; want ErrReconnect", err)
	}

	_ = v.Put(ctx, BotKey("norefresh"), Token{AccessToken: "a", Expiry: time.Now().Add(-time.Minute)})
	ts, _ = v.TokenSource(ctx, prov.oauthConfig(), BotKey("norefresh"))
	if _, err := ts.Token(); !errors.Is(err, ErrReconnect) {
		t.Fatalf("expired with no refresh token: %v; want ErrReconnect", err)
	}
}

func newFlow(t *testing.T, prov *fakeProvider, now func() time.Time) (*Flow, *httptest.Server) {
	t.Helper()
	v, _ := newVault(t)
	f := &Flow{
		Vault: v, Key: testKey, AdminToken: "let-me-in",
		Providers: map[string]Provider{"tw": {ClientID: "cid", ClientSecret: "csecret", Endpoint: prov.endpoint()}},
		Targets:   []Target{{Adapter: "tw"}, {Adapter: "tw", World: "default"}},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:       now,
	}
	srv := httptest.NewServer(f.Handler())
	t.Cleanup(srv.Close)
	f.PublicURL = srv.URL
	return f, srv
}

func client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// startFlow posts the form and returns the provider's authorize URL.
func startFlow(t *testing.T, c *http.Client, base, admin, target string) (*http.Response, *url.URL) {
	t.Helper()
	resp, err := c.PostForm(base+"/connect/start", url.Values{"admin": {admin}, "target": {target}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		return resp, nil
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return resp, loc
}

func get(t *testing.T, c *http.Client, u string) (int, string) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// The whole connect: form → provider sign-in with PKCE → callback stores the
// grant, encrypted, where the adapter will look for it.
func TestConnectFlowStoresGrant(t *testing.T) {
	prov := newFakeProvider(t)
	f, srv := newFlow(t, prov, nil)
	c := client()

	code, body := get(t, c, srv.URL+"/connect")
	if code != 200 || !strings.Contains(body, "tw — channel for world default") || !strings.Contains(body, "tw — bot account") {
		t.Fatalf("form = %d:\n%s", code, body)
	}

	_, auth := startFlow(t, c, srv.URL, "let-me-in", "tw|default")
	if auth == nil {
		t.Fatal("start didn't redirect to the provider")
	}
	q := auth.Query()
	if auth.Path != "/authorize" || q.Get("client_id") != "cid" || q.Get("scope") != "channel:bot" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" ||
		q.Get("redirect_uri") != srv.URL+"/connect/callback" || q.Get("force_verify") != "true" {
		t.Fatalf("authorize URL = %s", auth)
	}
	prov.mu.Lock()
	prov.challenge = q.Get("code_challenge")
	prov.mu.Unlock()

	code, body = get(t, c, srv.URL+"/connect/callback?code=the-code&state="+url.QueryEscape(q.Get("state")))
	if code != 200 || !strings.Contains(body, "Connected") {
		t.Fatalf("callback = %d:\n%s", code, body)
	}
	tok, ok, err := f.Vault.Get(context.Background(), WorldKey("default", "tw"))
	if err != nil || !ok || tok.AccessToken != "acc-0" || tok.RefreshToken != "ref-0" || len(tok.Scopes) != 2 {
		t.Fatalf("stored = %+v ok=%v err=%v", tok, ok, err)
	}

	// The cookie is spent: replaying the callback fails.
	if code, _ := get(t, c, srv.URL+"/connect/callback?code=the-code&state="+url.QueryEscape(q.Get("state"))); code != http.StatusBadRequest {
		t.Fatalf("replayed callback = %d; want 400", code)
	}
}

func TestConnectFlowBotGrantUsesBotScopes(t *testing.T) {
	prov := newFakeProvider(t)
	_, srv := newFlow(t, prov, nil)
	_, auth := startFlow(t, client(), srv.URL, "let-me-in", "tw|")
	if auth == nil || auth.Query().Get("scope") != "chat:read chat:edit" {
		t.Fatalf("bot authorize URL = %v", auth)
	}
}

func TestConnectFlowRejects(t *testing.T) {
	prov := newFakeProvider(t)
	now := time.Now()
	clock := func() time.Time { return now }
	_, srv := newFlow(t, prov, clock)

	if resp, _ := startFlow(t, client(), srv.URL, "wrong", "tw|default"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("wrong admin token = %d; want 403", resp.StatusCode)
	}
	if resp, _ := startFlow(t, client(), srv.URL, "let-me-in", "tw|elsewhere"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown target = %d; want 400", resp.StatusCode)
	}
	if code, _ := get(t, client(), srv.URL+"/connect/callback?code=the-code&state=x"); code != http.StatusBadRequest {
		t.Errorf("callback with no cookie = %d; want 400", code)
	}

	c := client()
	startFlow(t, c, srv.URL, "let-me-in", "tw|default")
	if code, _ := get(t, c, srv.URL+"/connect/callback?code=the-code&state=forged"); code != http.StatusBadRequest {
		t.Errorf("state mismatch = %d; want 400", code)
	}

	c = client()
	_, auth := startFlow(t, c, srv.URL, "let-me-in", "tw|default")
	if code, body := get(t, c, srv.URL+"/connect/callback?error=access_denied&state="+url.QueryEscape(auth.Query().Get("state"))); code != http.StatusBadRequest || !strings.Contains(body, "access_denied") {
		t.Errorf("declined sign-in = %d %q", code, body)
	}

	c = client()
	_, auth = startFlow(t, c, srv.URL, "let-me-in", "tw|default")
	now = now.Add(11 * time.Minute)
	if code, _ := get(t, c, srv.URL+"/connect/callback?code=the-code&state="+url.QueryEscape(auth.Query().Get("state"))); code != http.StatusBadRequest {
		t.Errorf("expired flow = %d; want 400", code)
	}

	// A wrong PKCE verifier (the provider remembers another challenge) fails the exchange.
	now = time.Now()
	c = client()
	_, auth = startFlow(t, c, srv.URL, "let-me-in", "tw|default")
	prov.mu.Lock()
	prov.challenge = "some-other-challenge"
	prov.mu.Unlock()
	if code, _ := get(t, c, srv.URL+"/connect/callback?code=the-code&state="+url.QueryEscape(auth.Query().Get("state"))); code != http.StatusBadGateway {
		t.Errorf("PKCE mismatch = %d; want 502", code)
	}
}

func TestEmptyAdminTokenLocksTheDoor(t *testing.T) {
	prov := newFakeProvider(t)
	f, srv := newFlow(t, prov, nil)
	f.AdminToken = ""
	if resp, _ := startFlow(t, client(), srv.URL, "", "tw|default"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("empty admin token = %d; want 403", resp.StatusCode)
	}
}

// Guesses at the admin token are counted by address, and by the proxy's word for
// it only if we're told to trust that.
func TestConnectLimitsGuesses(t *testing.T) {
	for _, trust := range []bool{false, true} {
		now := time.Unix(1000, 0)
		f, _ := newFlow(t, newFakeProvider(t), func() time.Time { return now })
		f.TrustForwarded = trust
		h := f.Handler()
		start := func(admin, forwarded string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/connect/start", strings.NewReader(url.Values{"admin": {admin}, "target": {"tw|default"}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("X-Forwarded-For", forwarded)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w
		}
		for i := range 10 {
			if w := start("guess", "1.2.3.4"); w.Code != http.StatusForbidden {
				t.Fatalf("guess %d = %d", i+1, w.Code)
			}
		}
		if w := start(f.AdminToken, "1.2.3.4"); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" {
			t.Errorf("trust %v: after ten guesses, the right token = %d, Retry-After %q", trust, w.Code, w.Header().Get("Retry-After"))
		}
		want := http.StatusTooManyRequests
		if trust {
			want = http.StatusSeeOther
		}
		if w := start(f.AdminToken, "5.6.7.8"); w.Code != want {
			t.Errorf("trust %v: from another address behind the proxy = %d; want %d", trust, w.Code, want)
		}
		now = now.Add(time.Minute)
		if w := start(f.AdminToken, "1.2.3.4"); w.Code != http.StatusSeeOther {
			t.Errorf("trust %v: a minute later = %d", trust, w.Code)
		}
	}
}

// A provider that's busy hasn't turned the grant down: the next try can work.
func TestTokenSourceWaitsOutABusyProvider(t *testing.T) {
	prov := newFakeProvider(t)
	v, _ := newVault(t)
	ctx := context.Background()
	_ = v.Put(ctx, BotKey("tw"), Token{AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)})
	ts, _ := v.TokenSource(ctx, prov.oauthConfig(), BotKey("tw"))
	for _, code := range []int32{http.StatusTooManyRequests, http.StatusRequestTimeout, http.StatusServiceUnavailable} {
		prov.busy.Store(code)
		if _, err := ts.Token(); err == nil || errors.Is(err, ErrReconnect) {
			t.Errorf("a %d on refresh = %v; want an error that isn't ErrReconnect", code, err)
		}
	}
	prov.busy.Store(0)
	if _, err := ts.Token(); err != nil {
		t.Errorf("once it's not busy: %v", err)
	}
}
