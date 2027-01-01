package server

import (
	"testing"
	"time"

	"github.com/castwright/questwright/internal/connections"
)

// A stored grant wakes every channel it's for, and no other.
func TestConnectedWakesItsChannels(t *testing.T) {
	n := mustNetwork(t, func(c *Config) {
		c.Worlds[0].Channels = append(c.Worlds[0].Channels, ChannelBinding{Network: "tw", Channel: "one"}, ChannelBinding{Network: "tw", Channel: "Two"})
		c.Worlds = append(c.Worlds, WorldConfig{ID: "other", Ruleset: "stream", Channels: []ChannelBinding{{Network: "tw", Channel: "three"}}})
	})
	for _, c := range []struct {
		target connections.Target
		want   string
	}{
		{connections.Target{Adapter: "tw", World: "default", Channel: "Two"}, "Two"},
		{connections.Target{Adapter: "tw", World: "default"}, "one Two"}, // the world's one grant
		{connections.Target{Adapter: "tw", World: "default", Channel: "gone"}, ""},
		{connections.Target{Adapter: "tw", World: "gone"}, ""},
		{connections.Target{Adapter: "nope"}, ""},
	} {
		n.tw.mu.Lock()
		n.tw.nudges = nil
		n.tw.mu.Unlock()
		n.connected(c.target)
		if got := n.tw.nudged(); got != c.want {
			t.Errorf("%+v woke %q; want %q", c.target, got, c.want)
		}
	}
}

// A new bot account gets a fresh run at once: over one that's going, and in
// place of the wait after one that failed.
func TestConnectedBotRunsTheAdapterAgain(t *testing.T) {
	n := mustNetwork(t)
	n.restartBase = time.Hour
	n.tw.fails.Store(1)
	startServer(t, n.Server)
	hubOf(t, n.net)
	for n.tw.runs.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // it's failed, and is waiting
	n.connected(connections.Target{Adapter: "tw"})
	hubOf(t, n.tw.fakeAdapter)
	n.connected(connections.Target{Adapter: "tw"})
	hubOf(t, n.tw.fakeAdapter)
	if n.net.runs.Load() != 1 {
		t.Errorf("the other adapter ran %d times", n.net.runs.Load())
	}
}
