package twitch

import (
	"strings"
	"testing"
	"time"
)

func quickRetry(t *testing.T) {
	old := retryAfter
	retryAfter = 20 * time.Millisecond
	t.Cleanup(func() { retryAfter = old }) // after run's, which was registered later
}

// One failed request doesn't leave a chat unread until the next restart.
func TestChatIsTriedAgain(t *testing.T) {
	for _, typ := range chatEvents {
		t.Run(typ, func(t *testing.T) {
			quickRetry(t)
			f := newFakeTwitch(t)
			f.flaky = typ
			run(t, newTestAdapter(t, f), connectedHub())
			waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
			time.Sleep(100 * time.Millisecond)
			if n := strings.Count(f.subscriptions(), "@"); n != 9 {
				t.Errorf("%d subscriptions; what worked was made again", n)
			}
		})
	}
}

// One failed request doesn't cost the streamer's subs, cheers or raids either.
func TestEventsAreTriedAgain(t *testing.T) {
	old := subscribeRetry
	subscribeRetry = time.Millisecond
	t.Cleanup(func() { subscribeRetry = old })
	for _, typ := range []string{"channel.subscribe", "channel.raid", "channel.follow"} {
		t.Run(typ, func(t *testing.T) {
			f := newFakeTwitch(t)
			f.flaky = typ
			run(t, newTestAdapter(t, f), connectedHub())
			waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
		})
	}
}

// Twitch takes the chat subscription back, say because the bot was unmodded. Once
// it's allowed in again, it reads the chat without anyone reconnecting.
func TestRevokedChatComesBack(t *testing.T) {
	quickRetry(t)
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	chat := f.sessionOf("bot-token")

	f.mu.Lock()
	f.closed["100"] = true
	delete(f.made, chat+" channel.chat.message 100")
	conn := f.sessions[chat]
	f.mu.Unlock()
	f.write(conn, map[string]any{
		"metadata": map[string]string{"message_type": "revocation", "message_id": "v1", "subscription_type": "channel.chat.message"},
		"payload": map[string]any{"subscription": map[string]any{"type": "channel.chat.message", "status": "moderator_removed",
			"condition": map[string]string{"broadcaster_user_id": "100", "user_id": "900"}}},
	})
	time.Sleep(60 * time.Millisecond)
	if n := strings.Count(f.subscriptions(), "channel.chat.message@"); n != 1 {
		t.Fatalf("subscribed to chat %d times; want just the first", n)
	}
	f.mu.Lock()
	f.closed = nil
	f.mu.Unlock()
	waitFor(t, "chat again", func() bool { return strings.Count(f.subscriptions(), "channel.chat.message@") == 2 })
	f.notify(chat, "c1", "channel.chat.message", chatFrom("streamer", "back"))
	waitFor(t, "a line", func() bool { l, _, _ := hub.snapshot(); return len(l) == 1 })
}
