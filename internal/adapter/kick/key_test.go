package kick

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// countKeys counts how often Kick is asked for its key.
type countKeys struct{ asked atomic.Int32 }

func (c *countKeys) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/public-key" {
		c.asked.Add(1)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Kick may change its signing key while we run. A bad signature has us ask again,
// but not every time: anyone can send one.
func TestNewWebhookKey(t *testing.T) {
	old, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	send := func(a *Adapter, id string, tamper bool) int {
		return post(t, a.Webhook(), id, "chat.message.sent", time.Now(), chatMsg(42, "viewer", "!rpg"), tamper)
	}
	start := func(pin bool) (*Adapter, *fakeHub, *countKeys) {
		a, hub, count := newAdapter(t, newFakeKick(t), pin), streamerHub(), &countKeys{}
		a.http.Transport = count
		running(t, a, hub)
		count.asked.Store(0)
		a.mu.Lock()
		a.key = &old.PublicKey
		a.mu.Unlock()
		return a, hub, count
	}

	a, hub, count := start(false)
	if code := send(a, "1", false); code != http.StatusOK {
		t.Fatalf("signed with the new key = %d", code)
	}
	waitFor(t, "the line", func() bool { lines, _ := hub.snapshot(); return len(lines) == 1 })
	for range 5 {
		if code := send(a, "2", true); code != http.StatusUnauthorized {
			t.Fatalf("tampered with = %d", code)
		}
	}
	if n := count.asked.Load(); n != 1 {
		t.Errorf("asked for the key %d times; want 1", n)
	}

	a, _, count = start(true) // the config's key is the only one
	if code := send(a, "3", false); code != http.StatusUnauthorized || count.asked.Load() != 0 {
		t.Errorf("with a pinned key: %d, asked %d times", code, count.asked.Load())
	}
}
