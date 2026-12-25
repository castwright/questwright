package live

import (
	"errors"
	"net/http"
	"testing"

	"github.com/castwright/questwright/presence"
)

// When the sign-in can't be looked up, nothing says signed out: the page would stop
// its heartbeat for good, or stream without the viewer's own events.
func TestUnsureIsNotSignedOut(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.Viewer = func(*http.Request) (Viewer, bool, error) { return Viewer{}, false, errors.New("the store is away") }
		c.Beat = func(presence.Beat) presence.BeatResult { t.Error("a beat got through"); return presence.BeatResult{} }
	})
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/me"},
		{http.MethodGet, "/api/stream"},
		{http.MethodPost, "/api/heartbeat"},
	} {
		req, _ := http.NewRequest(c.method, r.srv.URL+c.path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d; want 503", c.method, c.path, resp.StatusCode)
		}
	}
}
