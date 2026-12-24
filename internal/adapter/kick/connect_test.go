package kick

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/internal/connecttest"
)

// Nothing's connected when the server starts. Signing the channel in at /connect
// gets chat going without a restart, and signing the bot in has it answer.
func TestConnectStartsChat(t *testing.T) {
	f := newFakeKick(t)
	srv := connecttest.Start(t, "kick", New(), fmt.Sprintf("api_url: %s, public_key: %s, rate: {burst: 100, per_second: 100}",
		f.srv.URL, strconv.Quote(publicPEM(t))), "streamer")
	n := 1000
	say := func() int { // a new viewer each time, so each gets a welcome
		n++
		return post(t, srv.Handler(), fmt.Sprint("m", n), "chat.message.sent", time.Now(), chatMsg(int64(n), fmt.Sprint("viewer", n), "!rpg"), false)
	}
	answered := func(as string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return strings.Contains(strings.Join(f.sent, "\n"), as+" user 100 welcome to the grind")
	}
	waitFor(t, "the adapter to start", func() bool { return say() == http.StatusOK })
	if answered("streamer-token") {
		t.Fatal("played a channel nobody connected")
	}
	srv.ConnectChannel(t, "streamer-token")
	waitFor(t, "an answer as the streamer", func() bool { say(); return answered("streamer-token") })
	srv.ConnectBot(t, "bot-token")
	waitFor(t, "an answer as the bot", func() bool { say(); return answered("bot-token") })
}

// Connecting again while the channel is playing doesn't cost it a line.
func TestReconnectKeepsReadingChat(t *testing.T) {
	f := newFakeKick(t)
	a, hub := newAdapter(t, f, true), streamerHub()
	running(t, a, hub)
	first := a.at("streamer")
	const total = 100
	for i := range total {
		if i == 10 {
			a.Rebind("streamer")
		}
		if code := post(t, a.Webhook(), fmt.Sprint("m", i), "chat.message.sent", time.Now(), chatMsg(42, "viewer", fmt.Sprint(i)), false); code != http.StatusOK {
			t.Fatalf("line %d = %d", i, code)
		}
	}
	waitFor(t, "the new grant", func() bool { return a.at("streamer") != first })
	if lines, _ := hub.snapshot(); len(lines) != total {
		t.Fatalf("%d lines; want %d", len(lines), total)
	}
}
