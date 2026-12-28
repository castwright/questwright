package twitch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/store"
)

// vaultHub has the streamer's grant in a vault, like the server does.
type vaultHub struct {
	*fakeHub
	vault *connections.Vault
	cfg   *oauth2.Config
}

func (h vaultHub) ChannelGrant(ctx context.Context, _ string) (oauth2.TokenSource, error) {
	return h.vault.TokenSource(ctx, h.cfg, "grant")
}

// Twitch can stop taking a token before it runs out. A refresh is worth one try,
// and one only.
func TestTokenTurnedDownEarlyIsRefreshed(t *testing.T) {
	for _, fresh := range []string{"streamer-token", "just-as-bad"} {
		t.Run(fresh, func(t *testing.T) {
			f := newFakeTwitch(t)
			var refreshes atomic.Int32
			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				refreshes.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"r2","expires_in":14400}`, fresh)
			}))
			defer tokens.Close()
			v, err := connections.NewVault(store.NewMem(), []byte("0123456789abcdef0123456789abcdef"))
			if err == nil {
				err = v.Put(t.Context(), "grant", connections.Token{AccessToken: "turned-down", RefreshToken: "r", Expiry: time.Now().Add(3 * time.Hour)})
			}
			if err != nil {
				t.Fatal(err)
			}
			hub := vaultHub{connectedHub(), v, &oauth2.Config{ClientID: "cid", Endpoint: oauth2.Endpoint{TokenURL: tokens.URL, AuthStyle: oauth2.AuthStyleInParams}}}
			if fresh == "streamer-token" {
				run(t, newTestAdapter(t, f), hub)
				waitFor(t, "the channel's events", func() bool { return strings.Contains(f.subscriptions(), "channel.cheer@streamer-token") })
			} else {
				ts, _ := hub.ChannelGrant(t.Context(), "")
				if _, err := validate(t.Context(), http.DefaultClient, f.srv.URL, ts); err != errInvalid {
					t.Errorf("validate = %v; want errInvalid", err)
				}
			}
			if n := refreshes.Load(); n != 1 {
				t.Errorf("%d refreshes; want 1", n)
			}
		})
	}
}
