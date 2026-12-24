package connections

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// signIn connects target and returns the page it ends on.
func signIn(t *testing.T, prov *fakeProvider, base, target string) string {
	t.Helper()
	c := client()
	_, auth := startFlow(t, c, base, "let-me-in", target)
	if auth == nil {
		t.Fatalf("start refused %q", target)
	}
	prov.mu.Lock()
	prov.challenge = auth.Query().Get("code_challenge")
	prov.mu.Unlock()
	code, body := get(t, c, base+"/connect/callback?code=the-code&state="+url.QueryEscape(auth.Query().Get("state")))
	if code != 200 {
		t.Fatalf("callback = %d:\n%s", code, body)
	}
	return body
}

// The page says who's connected as what, starts on what isn't, and warns when
// one account is both the bot and the streamer.
func TestConnectPageNamesAccounts(t *testing.T) {
	prov := newFakeProvider(t)
	f, srv := newFlow(t, prov, nil)
	who := Account{ID: "1", Name: "Streamer"}
	f.WhoIs = func(context.Context, string, *oauth2.Token) (Account, error) { return who, nil }
	form := func() string { _, body := get(t, client(), srv.URL+"/connect"); return body }
	has := func(what, body string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %q:\n%s", what, w, body)
			}
		}
	}

	has("new form", form(), "tw — bot account: <strong>not connected", `<option value="tw|" selected>`)

	has("done page", signIn(t, prov, srv.URL, "tw|"), "tw — bot account, signed in as Streamer.")
	body := form()
	has("form with a bot", body, "tw — bot account: <strong>connected as Streamer", "default: <strong>not connected", `<option value="tw|default" selected>`)
	if strings.Contains(body, "is both") {
		t.Error("warned before the channel was connected")
	}

	has("done page for the same account", signIn(t, prov, srv.URL, "tw|default"), "Streamer is both the bot and the channel")
	has("form for the same account", form(), "Streamer is both the bot and the channel", `<option value="" selected disabled>`)

	who = Account{ID: "2", Name: "TheBot"}
	if body := signIn(t, prov, srv.URL, "tw|"); strings.Contains(body, "is both") {
		t.Errorf("still warns after the bot got its own account:\n%s", body)
	}
	has("fixed form", form(), "connected as TheBot", "connected as Streamer")
}

// Not finding out whose sign-in it was doesn't cost the sign-in.
func TestConnectWithoutAName(t *testing.T) {
	prov := newFakeProvider(t)
	f, srv := newFlow(t, prov, nil)
	f.WhoIs = func(context.Context, string, *oauth2.Token) (Account, error) {
		return Account{Name: "half"}, errors.New("down")
	}
	signIn(t, prov, srv.URL, "tw|")
	if tok, ok, _ := f.Vault.Get(t.Context(), BotKey("tw")); !ok || tok.Account != (Account{}) {
		t.Fatalf("stored = %+v, %v", tok, ok)
	}
	if _, body := get(t, client(), srv.URL+"/connect"); !strings.Contains(body, "tw — bot account: <strong>connected</strong>") {
		t.Errorf("form:\n%s", body)
	}
}

// A channel on its world's older grant is connected, until its own is taken back.
func TestConnectPageCountsTheWorldsGrant(t *testing.T) {
	f, srv := newFlow(t, newFakeProvider(t), nil)
	ann := Target{Adapter: "tw", World: "default", Channel: "ann"}
	f.Targets = []Target{ann}
	form := func() string { _, body := get(t, client(), srv.URL+"/connect"); return body }
	if err := f.Vault.Put(t.Context(), WorldKey("default", "tw"), Token{AccessToken: "a"}); err != nil {
		t.Fatal(err)
	}
	if body := form(); !strings.Contains(body, "ann: <strong>connected</strong>") {
		t.Errorf("form:\n%s", body)
	}
	if err := f.Vault.Withdraw(t.Context(), ann.Key()); err != nil {
		t.Fatal(err)
	}
	if body := form(); !strings.Contains(body, "ann: <strong>not connected</strong>") {
		t.Errorf("form after it was taken back:\n%s", body)
	}
}

func TestRefreshKeepsTheAccount(t *testing.T) {
	prov := newFakeProvider(t)
	v, _ := newVault(t)
	want := Account{ID: "1", Name: "Ann"}
	_ = v.Put(t.Context(), BotKey("tw"), Token{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute), Account: want})
	ts, err := v.TokenSource(t.Context(), prov.oauthConfig(), BotKey("tw"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Token(); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := v.Get(t.Context(), BotKey("tw")); got.AccessToken != "acc-1" || got.Account != want {
		t.Fatalf("after a refresh = %+v", got)
	}
}
