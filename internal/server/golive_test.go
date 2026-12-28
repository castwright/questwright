package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// GoingLive makes the fake one that wants to be told.
func (r *rebinder) GoingLive(channel string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.told = append(r.told, channel)
}

func (r *rebinder) takeTold() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.told
	r.told = nil
	slices.Sort(out)
	return out
}

// Going live, by their own tools or by one of their channels, is news for that
// streamer's channels and nobody else's.
func TestGoingLiveReachesTheirOwnChannels(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	ann := signIn(t, n, "twitch|id-ann")
	link(t, n, ann, "twitch|id-ann2")
	signIn(t, n, "twitch|id-bob")
	must(t, n.AddWorld(t.Context(), slow("shared", theirs("ann"), theirs("ann2"), theirs("bob"))))
	own := slow("own", theirs("cat"), theirs("cat2"))
	own.Founder = "twitch|id-cat"
	cat := signIn(t, n, "twitch|id-cat")
	must(t, n.AddWorld(t.Context(), own))
	web := httptest.NewServer(n.Handler())
	defer web.Close()

	for _, tc := range []struct {
		world, acct string
		want        []string
	}{
		{"shared", ann, []string{"ann", "ann2"}},
		{"own", cat, []string{"cat", "cat2"}},
	} {
		token, err := n.NewStreamToken(t.Context(), tc.world, tc.acct)
		must(t, err)
		req, _ := http.NewRequest(http.MethodPost, web.URL+"/w/"+tc.world+"/api/live", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		must(t, err)
		var got struct{ Checking int }
		must(t, json.NewDecoder(resp.Body).Decode(&got))
		_ = resp.Body.Close()
		if told := n.tw.takeTold(); !slices.Equal(told, tc.want) || got.Checking != len(tc.want) {
			t.Errorf("%s: told %v and answered %d; want %v", tc.world, told, got.Checking, tc.want)
		}
	}

	h := n.hub("tw")
	h.Live("ann", true)
	h.Live("ann", true) // no news
	if told := n.tw.takeTold(); !slices.Equal(told, []string{"ann2"}) {
		t.Errorf("ann live on one channel: told %v; want just ann2", told)
	}
	h.Live("ann", false)
	h.Live("bob", true)
	if told := n.tw.takeTold(); len(told) != 0 {
		t.Errorf("told %s; want nobody", strings.Join(told, ", "))
	}
}

// A classic world doesn't watch for streams itself, but its other channels still
// want to know.
func TestGoingLiveInAClassicWorld(t *testing.T) {
	n := mustNetwork(t, func(c *Config) {
		c.Worlds[0].Ruleset = "classic"
		c.Worlds[0].Channels = []ChannelBinding{{Network: "tw", Channel: "ann"}, {Network: "tw", Channel: "ann2"}}
	})
	defer n.Close()
	h := n.hub("tw")
	for _, step := range []struct {
		live bool
		want []string
	}{{false, nil}, {true, []string{"ann2"}}, {true, nil}, {false, nil}, {true, []string{"ann2"}}} {
		h.Live("ann", step.live)
		if told := n.tw.takeTold(); !slices.Equal(told, step.want) {
			t.Errorf("live %v: told %v; want %v", step.live, told, step.want)
		}
	}
}
