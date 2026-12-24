package connections

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Two channels on one platform in one world each get their own grant.
func TestConnectFlowPerChannel(t *testing.T) {
	prov := newFakeProvider(t)
	f, srv := newFlow(t, prov, nil)
	f.Targets = []Target{{Adapter: "tw", World: "default", Channel: "Ann"}, {Adapter: "tw", World: "default", Channel: "bob"}, {Adapter: "tw", World: "solo", Channel: "cat"}}
	c := client()
	if _, body := get(t, c, srv.URL+"/connect"); !strings.Contains(body, "tw — channel for world default: Ann") {
		t.Fatalf("form:\n%s", body)
	}
	if _, auth := startFlow(t, c, srv.URL, "let-me-in", "tw|default"); auth != nil {
		t.Fatal("a target that could be either channel was accepted")
	}
	if _, auth := startFlow(t, c, srv.URL, "let-me-in", "tw|solo"); auth == nil {
		t.Fatal("the short form of a world's only channel was refused")
	}
	_, auth := startFlow(t, c, srv.URL, "let-me-in", "tw|default|bob")
	if auth == nil {
		t.Fatal("start refused a channel")
	}
	q := auth.Query()
	prov.mu.Lock()
	prov.challenge = q.Get("code_challenge")
	prov.mu.Unlock()
	if code, body := get(t, c, srv.URL+"/connect/callback?code=the-code&state="+url.QueryEscape(q.Get("state"))); code != 200 {
		t.Fatalf("callback = %d:\n%s", code, body)
	}
	ctx := context.Background()
	if _, ok, _ := f.Vault.Get(ctx, ChannelKey("tw", "BOB")); !ok {
		t.Error("bob's grant isn't stored under bob")
	}
	if _, ok, _ := f.Vault.Get(ctx, ChannelKey("tw", "ann")); ok {
		t.Error("ann got bob's grant")
	}
}

// A refresh that finishes after its grant was deleted doesn't bring it back,
// and one that finishes after a reconnect doesn't undo it.
func TestRefreshRespectsDeleteAndReplace(t *testing.T) {
	prov := newFakeProvider(t)
	v, _ := newVault(t)
	ctx := context.Background()
	key := ChannelKey("tw", "ann")
	old := Token{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)}

	_ = v.Put(ctx, key, old)
	ts, _ := v.TokenSource(ctx, prov.oauthConfig(), key)
	_ = v.Delete(ctx, key)
	if _, err := ts.Token(); !errors.Is(err, ErrReconnect) {
		t.Fatalf("token from a deleted grant: %v; want ErrReconnect", err)
	}
	if _, ok, _ := v.Get(ctx, key); ok {
		t.Fatal("a refresh brought back a deleted grant")
	}

	_ = v.Put(ctx, key, old)
	ts, _ = v.TokenSource(ctx, prov.oauthConfig(), key)
	_ = v.Put(ctx, key, Token{AccessToken: "new", RefreshToken: "r2", Expiry: time.Now().Add(time.Hour)})
	_, _ = ts.Token()
	if got, _, _ := v.Get(ctx, key); got.AccessToken != "new" {
		t.Fatalf("a refresh overwrote the new grant with %q", got.AccessToken)
	}
}

// Shutting down, or restarting an adapter, in the middle of a refresh doesn't
// lose the refresh token the provider just swapped. Nothing starts one after.
func TestRefreshOutlivesItsContext(t *testing.T) {
	prov := newFakeProvider(t)
	prov.rotate = true
	v, _ := newVault(t)
	key := ChannelKey("tw", "ann")
	stale := Token{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(v.Put(t.Context(), key, stale))
	ctx, cancel := context.WithCancel(t.Context())
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel() // the provider has the request: the old refresh token is as good as spent
		req, _ := http.NewRequest(http.MethodPost, prov.srv.URL+"/token", r.Body)
		req.Header = r.Header
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, resp.Body)
	}))
	defer front.Close()
	cfg := prov.oauthConfig()
	cfg.Endpoint.TokenURL = front.URL
	ts, err := v.TokenSource(ctx, cfg, key)
	must(err)
	_, _ = ts.Token()
	got, _, err := v.Get(t.Context(), key)
	must(err)
	if got.RefreshToken != "ref-1" {
		t.Fatalf("saved refresh token = %q; want the new one", got.RefreshToken)
	}

	must(v.Put(t.Context(), key, stale))
	ts, err = v.TokenSource(context.WithoutCancel(ctx), cfg, key)
	must(err)
	_, err = ts.Token()
	must(err)
	must(v.Put(t.Context(), key, stale))
	ctx, cancel = context.WithCancel(t.Context())
	ts, err = v.TokenSource(ctx, cfg, key)
	must(err)
	cancel()
	before := prov.refreshes.Load()
	if _, err := ts.Token(); !errors.Is(err, context.Canceled) || prov.refreshes.Load() != before {
		t.Errorf("a refresh began after its context ended: %v", err)
	}
}
