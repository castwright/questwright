package connections

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A grant that's sat unused has an old access token, and that's not one a
// platform will take back.
func TestRefreshedBeforeRevoking(t *testing.T) {
	var refreshes int
	var revoked string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		refreshes++
		if r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("refresh_token") != "ref" {
			t.Errorf("refresh asked with %v", r.PostForm)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"new","token_type":"bearer","expires_in":3600}`)
	})
	mux.HandleFunc("POST /revoke", func(_ http.ResponseWriter, r *http.Request) { revoked = r.PostFormValue("token") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p := Provider{ClientID: "cid", ClientSecret: "s", Endpoint: Endpoint{TokenURL: srv.URL + "/token", RevokeURL: srv.URL + "/revoke"}}
	for _, c := range []struct {
		expires time.Duration
		want    string
		asks    int
	}{{time.Hour, "old", 0}, {-time.Hour, "new", 1}} {
		refreshes = 0
		tok, err := p.Refreshed(t.Context(), Token{AccessToken: "old", RefreshToken: "ref", Expiry: time.Now().Add(c.expires)})
		if err != nil {
			t.Fatal(err)
		}
		if err := Revoke(t.Context(), srv.Client(), "twitch", p, tok); err != nil {
			t.Fatal(err)
		}
		if revoked != c.want || refreshes != c.asks {
			t.Errorf("expiring in %v: revoked %q after %d refreshes; want %q after %d", c.expires, revoked, refreshes, c.want, c.asks)
		}
	}
}
