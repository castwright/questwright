package kick

import (
	"net/http"
	"testing"
	"time"
)

// Kick doesn't resend a webhook that never arrived, so the adapter asks now and
// then. What a webhook just said still wins.
func TestMissedLiveWebhook(t *testing.T) {
	every, settle := liveCheckEvery, liveSettle
	liveCheckEvery, liveSettle = 10*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { liveCheckEvery, liveSettle = every, settle })
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	running(t, a, hub)
	waitFor(t, "live", func() bool { return hub.lastLive() == "streamer:true" })
	set := func(off bool) { f.mu.Lock(); f.offAir = off; f.mu.Unlock() }
	set(true)
	waitFor(t, "off air, with no webhook", func() bool { return hub.lastLive() == "streamer:false" })

	if code := post(t, a.Webhook(), "l1", "livestream.status.updated", time.Now(),
		map[string]any{"broadcaster": map[string]any{"user_id": 100}, "is_live": true}, false); code != http.StatusOK {
		t.Fatalf("webhook = %d", code)
	}
	time.Sleep(50 * time.Millisecond) // several checks, still saying off air
	if got := hub.lastLive(); got != "streamer:true" {
		t.Errorf("right after the webhook: %s", got)
	}
	waitFor(t, "the check to count again", func() bool { return hub.lastLive() == "streamer:false" })
}
