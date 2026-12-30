package live

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/castwright/questwright/game"
)

func TestAct(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.Viewer = func(q *http.Request) (Viewer, bool, error) {
			v, ok, err := testViewer(q)
			v.CSRF = "tok"
			return v, ok, err
		}
	})
	r.enroll("alice")
	post := func(viewer, token, body string) (int, actView) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/api/act", strings.NewReader(body))
		if viewer != "" {
			req.Header.Set("X-Test-Viewer", viewer)
		}
		req.Header.Set("X-CSRF-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var v actView
		_ = json.NewDecoder(resp.Body).Decode(&v)
		return resp.StatusCode, v
	}
	const travel = `{"do":"travel","what":"Quietford"}`
	for _, c := range []struct {
		viewer, token, body string
		want                int
	}{
		{"", "tok", travel, http.StatusUnauthorized},
		{"net|alice", "", travel, http.StatusForbidden},
		{"net|alice", "tok", `{`, http.StatusBadRequest},
		{"net|alice", "tok", `{"do":"setlevel","what":"99"}`, http.StatusBadRequest},
		{"net|alice", "tok", `{"do":"travel","what":"` + strings.Repeat("x", maxActBody) + `"}`, http.StatusBadRequest},
		{"net|bob", "tok", travel, http.StatusOK}, // no hero: told so
		{"net|alice", "tok", travel, http.StatusOK},
	} {
		code, v := post(c.viewer, c.token, c.body)
		if code != c.want {
			t.Errorf("%s %.40s = %d; want %d", c.viewer, c.body, code, c.want)
		}
		if code == http.StatusOK && (v.Hero == nil) != (c.viewer == "net|bob") {
			t.Errorf("%s got hero %+v", c.viewer, v.Hero)
		}
		if c.viewer == "net|alice" && code == http.StatusOK && v.Said != "alice sets out for Quietford." {
			t.Errorf("said %q", v.Said)
		}
	}
	// A look goes out to everyone, and nothing that isn't one is taken.
	const look = `{"do":"look","what":"hair:bun hat:none"}`
	if code, v := post("net|alice", "tok", look); code != http.StatusOK || v.Hero == nil || v.Hero.Look != "hair:bun hat:none" {
		t.Errorf("look = %d, %+v", code, v.Hero)
	}
	if code, _ := post("net|alice", "tok", `{"do":"look","what":"hair:<script>"}`); code != http.StatusBadRequest {
		t.Errorf("a look that isn't one = %d", code)
	}
	var last int
	for range actRate {
		last, _ = post("net|alice", "tok", travel)
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("never told to slow down: %d", last)
	}

	// What's on offer is your business, not everybody's.
	var other map[string]any
	_ = json.NewDecoder(r.get(t, "/api/hero/"+r.id("net|alice"), "net|bob").Body).Decode(&other)
	if _, ok := other["offers"]; ok || other["name"] != "alice" {
		t.Errorf("somebody else's sheet: %v", other)
	}
	var me struct{ Hero struct{ Offers []game.Offer } }
	_ = json.NewDecoder(r.get(t, "/api/me", "net|alice").Body).Decode(&me)
	if me.Hero.Offers == nil {
		t.Error("your own sheet has no offers")
	}
}

// Your guild is for you to see: its vault, and who's in it.
func TestGuild(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Viewer = testViewer })
	r.enroll("alice")
	r.enroll("bob")
	if resp := r.get(t, "/api/guild", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("signed out = %d", resp.StatusCode)
	}
	ask := func(viewer string) (g guildAnswer) {
		t.Helper()
		resp := r.get(t, "/api/guild", viewer)
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&g) != nil || g.Guilds == nil {
			t.Fatalf("%s = %d %+v", viewer, resp.StatusCode, g)
		}
		return g
	}
	if g := ask("net|alice"); g.Guild != nil || len(g.Guilds) != 0 {
		t.Errorf("before there are any: %+v", g)
	}
	if err := r.api.c.Store.SetStr(t.Context(), "rpg:guilds", `{"guilds":{"night watch":{"name":"Night Watch","founder":"net|bob","members":["net|bob"],"vault":700}}}`); err != nil {
		t.Fatal(err)
	}
	if g := ask("net|alice"); g.Guild != nil || len(g.Guilds) != 1 || g.Guilds[0].Name != "Night Watch" {
		t.Errorf("alice could join %+v", g)
	}
	if g := ask("net|bob"); g.Guild == nil || g.Guild.Vault != 700 || len(g.Guilds) != 0 {
		t.Errorf("bob's guild: %+v", g)
	}
}
