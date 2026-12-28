package twitch

import (
	"strings"
	"testing"
)

// Everyone in a shared chat gets a copy of each line. It counts once, and where it
// was typed if we're there.
func TestSharedChatLineCountsOnce(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	hub.setChannels("Streamer", "second")
	run(t, newTestAdapter(t, f), hub)
	waitFor(t, "both chats", func() bool { return strings.Count(f.subscriptions(), "channel.chat.message@") == 2 })
	bot := f.sessionOf("bot-token")
	n := 0
	say := func(channel, from, id string) { // from is "" on the original
		n++
		ev := chatFrom(channel, id)
		ev["message_id"] = id
		if from != "" {
			ev["message_id"], ev["source_message_id"], ev["source_broadcaster_user_login"] = id+"-in-"+channel, id, from
		}
		f.notify(bot, "n"+string(rune('a'+n)), "channel.chat.message", ev)
	}
	say("streamer", "", "a") // the original first
	say("second", "streamer", "a")
	say("streamer", "second", "b") // a copy first
	say("second", "", "b")
	say("elsewhere", "stranger", "c") // a channel we have left, and Twitch hasn't noticed
	say("streamer", "stranger", "c")  // typed where we aren't
	say("second", "stranger", "c")
	say("streamer", "", "end")
	waitFor(t, "the last line", func() bool { return strings.Contains(hub.heard(), "end") })
	if got, want := hub.heard(), "streamer: a, second: b, streamer: c, streamer: end"; got != want {
		t.Errorf("heard %s; want %s", got, want)
	}
}
