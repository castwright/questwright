package login

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
)

// unlink DMs !unlink from a platform account.
func (h *harness) unlink(network, id string) {
	m := account.New(h.svc.store, &sayRecorder{}, h.svc.log)
	m.SetNetworkType("disc", "discord")
	m.SetNetworkType("tw", "twitch")
	m.Handle(chat.Message{Network: network, Account: id, Nick: "x", Text: "!unlink", Private: true})
}

// Two browsers are signed in to one account, one with each platform. When one
// is unlinked, only its own browser is cut off.
func TestUnlinkEndsTheLeaversSessions(t *testing.T) {
	for _, tc := range []struct {
		network, id string
		leaver      string // where the leaver's open session ends up, "" when signed out
		twitch      bool
	}{
		{network: "disc", id: "99"},
		{network: "tw", id: "1234", leaver: "twitch|1234#2", twitch: true},
	} {
		h := newHarness(t)
		h.idp.add("tw", user{"1234", "Bob"})
		h.idp.add("dc", user{"99", "Bobd"})
		byTwitch, byDiscord := browser(t), browser(t)
		h.signIn(byTwitch, "twitch", "tw", "").Body.Close()
		h.signIn(byTwitch, "discord", "dc", "").Body.Close() // links it
		h.signIn(byDiscord, "discord", "dc", "").Body.Close()
		for _, c := range []*http.Client{byTwitch, byDiscord} {
			if m := h.me(c); m.Account != "twitch|1234" || len(m.Identities) != 2 {
				t.Fatalf("before: %+v", m)
			}
		}

		h.unlink(tc.network, tc.id)

		leaver, stayer := byDiscord, byTwitch
		if tc.twitch {
			leaver, stayer = byTwitch, byDiscord
		}
		if m := h.me(leaver); m.Account != tc.leaver || m.SignedIn != (tc.leaver != "") {
			t.Errorf("%s left: its session is %+v; want it on %q", tc.network, m, tc.leaver)
		}
		if m := h.me(stayer); m.Account != "twitch|1234" || len(m.Identities) != 1 {
			t.Errorf("%s left: the other session is %+v", tc.network, m)
		}
	}
}

// A link waiting for a yes was for the account they were on, so it goes too.
func TestUnlinkDropsAPendingLink(t *testing.T) {
	h := newHarness(t)
	h.idp.add("tw", user{"1234", "Bob"})
	h.idp.add("dc", user{"99", "Bobd"})
	h.idp.add("kick", user{"7", "Bobk"})
	c := browser(t)
	h.signIn(c, "twitch", "tw", "").Body.Close()
	h.signIn(c, "discord", "dc", "").Body.Close()
	h.heroes.levels["twitch|1234"] = map[string]int64{"main": 9}
	h.heroes.levels["kick|7"] = map[string]int64{"main": 2}
	h.signIn(c, "kick", "kick", "").Body.Close()
	before := h.me(c)
	if before.Pending == nil {
		t.Fatal("the link should be waiting for a yes")
	}

	h.unlink("tw", "1234")
	h.post(c, "/login/confirm", before.CSRF, url.Values{}).Body.Close()

	if m := h.me(c); m.Pending != nil || m.Account != "twitch|1234#2" {
		t.Errorf("me = %+v", m)
	}
	if got := h.accts.Resolve("kick", "7", "x"); got == "twitch|1234" {
		t.Error("linked kick to the account they'd left")
	}
	if len(h.heroes.retired) != 0 {
		t.Errorf("retired %v", h.heroes.retired)
	}
}
