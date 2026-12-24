package youtube

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Not being able to check the bot right now isn't the same as not having one:
// the run fails, so the server tries again, rather than reply as the streamer.
func TestUnreadableBotIsRetried(t *testing.T) {
	away := errors.New("the store is away")
	try := func(t *testing.T, api string, hub *fakeHub) error {
		t.Helper()
		a, err := New()("youtube", func(v any) error { v.(*Config).APIURL = api; return nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return a.Run(ctx, hub)
	}
	t.Run("store", func(t *testing.T) {
		hub := streamerHub()
		hub.botErr = away
		if err := try(t, newFakeYouTube(t).srv.URL, hub); !errors.Is(err, away) {
			t.Errorf("Run = %v; want %v", err, away)
		}
	})
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"YouTube down":  {http.StatusServiceUnavailable, ``},
		"quota run out": {http.StatusForbidden, `{"error":{"errors":[{"reason":"quotaExceeded"}]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			defer srv.Close()
			var ae *apiError
			if err := try(t, srv.URL, streamerHub()); !errors.As(err, &ae) || ae.Status != c.status {
				t.Errorf("Run = %v; want YouTube's %d", err, c.status)
			}
		})
	}
}

// A bot sign-in that's no good leaves the talking to the streamer.
func TestRejectedBotRepliesAsStreamer(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	hub.bot = "revoked-token"
	a := start(t, f, hub)
	waitFor(t, "live", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.live["UCstreamer"] != nil })
	a.Say("youtube", "UCstreamer", "hi")
	waitFor(t, "a reply", func() bool {
		return f.get(func(f *fakeYouTube) bool { return len(f.inserted) == 1 && f.inserted[0] == "streamer-token chat1 hi" })
	})
}
