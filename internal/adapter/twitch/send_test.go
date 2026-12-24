package twitch

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	channelGap = 10 * time.Millisecond
	os.Exit(m.Run())
}

func (f *fakeTwitch) badgedLines() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.badged, "\n")
}

// Lines go out with the app's token, for the Chat Bot badge.
func TestSendWithTheAppsToken(t *testing.T) {
	f := newFakeTwitch(t)
	a := newTestAdapter(t, f)
	run(t, a, connectedHub())
	f.sessionOf("bot-token")
	a.Say("", "streamer", "hello")
	waitFor(t, "the line", func() bool { return f.sentLines() != "" })
	if f.badgedLines() != "100 900 hello" || f.sentLines() != "100 900 hello" {
		t.Errorf("badged %q, sent %q", f.badgedLines(), f.sentLines())
	}
}

// A channel that won't have the app still hears everything, once, and isn't
// asked every time. A new grant for it is worth another try.
func TestSendFallsBackToTheBot(t *testing.T) {
	f := newFakeTwitch(t)
	f.noApp["100"] = true
	hub := connectedHub()
	a := newTestAdapter(t, f)
	run(t, a, hub)
	f.sessionOf("bot-token")
	a.Say("", "streamer", "one")
	waitFor(t, "the first line", func() bool { return f.sentLines() == "100 900 one" })
	f.mu.Lock()
	f.noApp["100"] = false
	f.mu.Unlock()
	a.Say("", "streamer", "two")
	waitFor(t, "the second line", func() bool { return f.sentLines() == "100 900 one\n100 900 two" })
	if got := f.badgedLines(); got != "" {
		t.Errorf("tried the app again straight away: %q", got)
	}

	a.Rebind("streamer")
	waitFor(t, "a badge after the new grant", func() bool {
		a.Say("", "streamer", "three")
		time.Sleep(20 * time.Millisecond)
		return strings.Contains(f.badgedLines(), "three")
	})
}

// No app token at all costs the badge and nothing else.
func TestSendWithoutAnAppToken(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.noApp = true
	a := newTestAdapter(t, f)
	run(t, a, hub)
	f.sessionOf("bot-token")
	a.Say("", "streamer", "hello")
	waitFor(t, "the line", func() bool { return f.sentLines() == "100 900 hello" })
	if got := f.badgedLines(); got != "" {
		t.Errorf("badged %q", got)
	}
}

// Two lines at once in one channel go out far enough apart for Twitch.
func TestLinesInAChannelAreSpaced(t *testing.T) {
	old := channelGap
	channelGap = 150 * time.Millisecond
	t.Cleanup(func() { channelGap = old }) // runs after the adapter has stopped
	f := newFakeTwitch(t)
	a := newTestAdapter(t, f)
	run(t, a, connectedHub())
	f.sessionOf("bot-token")
	a.Say("", "streamer", "one")
	a.Say("", "streamer", "two")
	waitFor(t, "the first line", func() bool { return f.sentLines() != "" })
	start := time.Now()
	waitFor(t, "the second line", func() bool { return strings.Contains(f.sentLines(), "two") })
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("the second line came %s after the first", d)
	}
}

// The default rate can't send more than Twitch's 20 messages in any 30 seconds.
func TestDefaultRateIsUnderTheLimit(t *testing.T) {
	var c Config
	if err := c.defaults(); err != nil {
		t.Fatal(err)
	}
	if most := float64(c.Rate.Burst) + 30*c.Rate.PerSecond; most >= 20 {
		t.Errorf("up to %.1f messages in 30 seconds", most)
	}
}
