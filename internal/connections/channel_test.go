package connections

import (
	"context"
	"errors"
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
