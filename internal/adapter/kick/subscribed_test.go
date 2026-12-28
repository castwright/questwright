package kick

import (
	"slices"
	"testing"
	"time"
)

// Kick unsubscribes an app whose webhooks have failed for a day. Chat comes back
// without a restart.
func TestDroppedSubscriptionsComeBack(t *testing.T) {
	every := subscribedCheckEvery
	subscribedCheckEvery = 10 * time.Millisecond
	t.Cleanup(func() { subscribedCheckEvery = every })
	f := newFakeKick(t)
	running(t, newAdapter(t, f, true), streamerHub())
	chat := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Contains(f.subscribed, "chat.message.sent@streamer-token/webhook")
	}
	if chat() {
		t.Fatal("subscribed to chat twice")
	}
	f.mu.Lock()
	f.dropped = true
	f.mu.Unlock()
	waitFor(t, "chat to be subscribed to again", chat)
}
