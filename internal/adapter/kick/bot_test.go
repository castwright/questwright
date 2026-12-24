package kick

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Not being able to check the bot right now isn't the same as not having one:
// the run fails, so the server tries again, rather than reply as the streamer.
func TestUnreadableBotIsRetried(t *testing.T) {
	away := errors.New("the store is away")
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	try := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return a.Run(ctx, hub)
	}
	hub.botErr = away
	if err := try(); !errors.Is(err, away) {
		t.Errorf("store away: Run = %v; want %v", err, away)
	}
	hub.botErr = nil
	f.down = map[string]bool{"bot-token": true}
	var ae *apiError
	if err := try(); !errors.As(err, &ae) || ae.Status != http.StatusServiceUnavailable {
		t.Errorf("Kick down: Run = %v; want its 503", err)
	}
}

// A bot sign-in that's no good leaves the talking to the streamer.
func TestRejectedBotRepliesAsStreamer(t *testing.T) {
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	hub.bot = "revoked-token"
	running(t, a, hub)
	a.Say("kick", "streamer", "hi")
	waitFor(t, "a reply", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return strings.Join(f.sent, "") == "streamer-token user 100 hi"
	})
}
