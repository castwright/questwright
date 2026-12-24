package connections

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// connectTo goes through the pages for target and returns the last one.
func connectTo(t *testing.T, prov *fakeProvider, base, target string) (int, string) {
	t.Helper()
	c := client()
	_, auth := startFlow(t, c, base, "let-me-in", target)
	if auth == nil {
		t.Fatal("start didn't redirect to the provider")
	}
	prov.mu.Lock()
	prov.challenge = auth.Query().Get("code_challenge")
	prov.mu.Unlock()
	return get(t, c, base+"/connect/callback?code=the-code&state="+url.QueryEscape(auth.Query().Get("state")))
}

// Whoever uses a grant hears about it once it's there to read.
func TestConnectedHearsOfStoredGrants(t *testing.T) {
	prov := newFakeProvider(t)
	f, srv := newFlow(t, prov, nil)
	heard := make(chan Target, 1)
	f.Connected = func(target Target) {
		if _, ok, err := f.Vault.Get(t.Context(), target.Key()); !ok || err != nil {
			t.Errorf("told about %v before it was stored: %v", target, err)
		}
		heard <- target
	}
	for form, want := range map[string]Target{"tw|": {Adapter: "tw"}, "tw|default": {Adapter: "tw", World: "default"}} {
		if code, body := connectTo(t, prov, srv.URL, form); code != 200 || !strings.Contains(body, "no restart") {
			t.Fatalf("callback = %d:\n%s", code, body)
		}
		select {
		case got := <-heard:
			if got != want {
				t.Errorf("heard of %v; want %v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("never heard of %v", want)
		}
	}
	select {
	case got := <-heard:
		t.Errorf("heard of %v twice", got)
	default:
	}
}

// The grant is stored, so the page says so whatever happens next.
func TestConnectedPageDoesntDependOnTheWakeUp(t *testing.T) {
	stuck := make(chan struct{})
	defer close(stuck)
	for name, fn := range map[string]func(Target){
		"slow":   func(Target) { <-stuck },
		"broken": func(Target) { panic("no") },
	} {
		t.Run(name, func(t *testing.T) {
			prov := newFakeProvider(t)
			f, srv := newFlow(t, prov, nil)
			f.Connected = fn
			if code, body := connectTo(t, prov, srv.URL, "tw|"); code != 200 || !strings.Contains(body, "Connected") {
				t.Fatalf("callback = %d:\n%s", code, body)
			}
		})
	}
}
