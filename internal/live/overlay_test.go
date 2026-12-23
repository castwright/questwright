package live

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
)

func msgFrom(nick, text string) chat.Message {
	return chat.Message{Network: "net", Channel: "#chan", Nick: nick, Text: text}
}

const overlayToken = "0123456789abcdef0123456789abcdef"

func (r *rig) overlay(t *testing.T, token, etag string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/api/overlay", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func overlayRig(t *testing.T, now *time.Time) *rig {
	return newRig(t, func(c *Config) {
		c.StreamToken = overlayToken
		c.Now = func() time.Time { return *now }
		c.Chatters = func(_ context.Context, key string) []Chatter {
			if key == "net|alice" {
				return []Chatter{{Platform: "twitch", UserID: "42", Login: "alice_tv"}}
			}
			return nil
		}
	})
}

func TestOverlayNeedsItsToken(t *testing.T) {
	now := time.Now()
	r := overlayRig(t, &now)
	for _, tok := range []string{"", "wrong", overlayToken + "x", overlayToken[1:]} {
		resp := r.overlay(t, tok, "")
		if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("token %q: %d; want 401 and a challenge", tok, resp.StatusCode)
		}
	}
	if resp := r.overlay(t, overlayToken, ""); resp.StatusCode != http.StatusOK {
		t.Errorf("the right token: %d", resp.StatusCode)
	}
	// The query string ends up in logs, so a token there doesn't count.
	if resp := r.get(t, "/api/overlay?token="+overlayToken, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("token in the URL: %d; want 401", resp.StatusCode)
	}
	off := newRig(t, nil)
	if resp := off.overlay(t, overlayToken, ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no token configured: %d; want 404", resp.StatusCode)
	}
}

func TestOverlayListsOnlineHeroes(t *testing.T) {
	now := time.Now()
	r := overlayRig(t, &now)
	r.enroll("alice")
	r.enroll("bob")
	r.enroll("gone")
	r.g.Absent("net", "gone", "", 0)
	r.g.Handle(msgFrom("bob", "!rpg class wizard"))

	resp := r.overlay(t, overlayToken, "")
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), "net|") {
		t.Errorf("a raw hero key got out: %s", body)
	}
	resp.Body = io.NopCloser(strings.NewReader(string(body)))
	v := decode[overlayView](t, resp)
	if len(v.Heroes) != 2 {
		t.Fatalf("heroes = %+v; want alice and bob", v.Heroes)
	}
	byName := map[string]OverlayHero{}
	for _, h := range v.Heroes {
		byName[h.Name] = h
	}
	a, b := byName["alice"], byName["bob"]
	if len(a.Chat) != 1 || a.Chat[0] != (Chatter{Platform: "twitch", UserID: "42", Login: "alice_tv"}) {
		t.Errorf("alice's chatters = %+v", a.Chat)
	}
	if b.Class != "wizard" || b.Chat == nil || len(b.Chat) != 0 || b.MaxHP <= 0 || b.HP <= 0 {
		t.Errorf("bob = %+v; want a wizard with HP and an empty chat list", b)
	}
	if a.ID == "" || a.ID == b.ID {
		t.Errorf("ids %q and %q; want two different ones", a.ID, b.ID)
	}
}

func TestOverlayUnchangedIs304(t *testing.T) {
	now := time.Now()
	r := overlayRig(t, &now)
	r.enroll("alice")
	first := r.overlay(t, overlayToken, "")
	tag := first.Header.Get("ETag")
	id := decode[overlayView](t, first).Heroes[0].ID
	now = now.Add(time.Minute)
	if resp := r.overlay(t, overlayToken, tag); tag == "" || resp.StatusCode != http.StatusNotModified {
		t.Fatalf("same heroes: %d with ETag %q; want 304", resp.StatusCode, tag)
	}
	r.enroll("bob")
	now = now.Add(time.Minute)
	resp := r.overlay(t, overlayToken, tag)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a new hero: %d; want 200", resp.StatusCode)
	}
	found := false
	for _, h := range decode[overlayView](t, resp).Heroes {
		found = found || h.ID == id
	}
	if !found {
		t.Error("alice's id changed between polls")
	}
}

func TestOverlayRateLimit(t *testing.T) {
	now := time.Now()
	r := overlayRig(t, &now)
	for range 100 {
		r.overlay(t, "wrong", "") // strangers can't use up the overlay's share
	}
	for i := range streamRate {
		if resp := r.overlay(t, overlayToken, ""); resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, resp.StatusCode)
		}
	}
	if resp := r.overlay(t, overlayToken, ""); resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("one too many: %d; want 429 with Retry-After", resp.StatusCode)
	}
	now = now.Add(time.Minute)
	if resp := r.overlay(t, overlayToken, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("a minute later: %d", resp.StatusCode)
	}
}
