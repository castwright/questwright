package twitch

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// A line Twitch was too busy for goes out once Twitch says it can. After a few
// tries it's given up on, and one that may have been sent is never sent twice.
func TestBusyTwitchStillGetsTheLine(t *testing.T) {
	old := busyWait
	busyWait = time.Millisecond
	t.Cleanup(func() { busyWait = old })
	for _, c := range []struct {
		name        string
		fails, code int
		reset       bool
		asked       int
		ok          bool
	}{
		{name: "busy once", fails: 1, code: http.StatusTooManyRequests, asked: 2, ok: true},
		{name: "busy until later", fails: 1, code: http.StatusTooManyRequests, reset: true, asked: 2, ok: true},
		{name: "busy for good", fails: 99, code: http.StatusTooManyRequests, asked: sendTries},
		{name: "broken", fails: 99, code: http.StatusBadGateway, asked: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked, until := 0, time.Unix(time.Now().Unix()+2, 0)
			var early bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked++
				if asked > c.fails {
					early = c.reset && time.Now().Before(until)
					_, _ = io.WriteString(w, `{"data":[{"is_sent":true}]}`)
					return
				}
				if c.reset {
					w.Header().Set("Ratelimit-Reset", strconv.FormatInt(until.Unix(), 10))
				}
				w.WriteHeader(c.code)
			}))
			t.Cleanup(srv.Close)
			h := &helix{http: srv.Client(), apiURL: srv.URL, tokens: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "x"})}
			err := h.send(t.Context(), "1", "2", "hello")
			var ae *apiError
			if (err == nil) != c.ok || !c.ok && (!errors.As(err, &ae) || ae.Status != c.code) {
				t.Errorf("send = %v", err)
			}
			if asked != c.asked || early {
				t.Errorf("asked %d times, too early: %v; want %d", asked, early, c.asked)
			}
		})
	}
}
