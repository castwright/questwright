package twitch

import "testing"

// The stream's state is known at start, then follows EventSub — on the bot's
// session, so a channel with no streamer grant has it too.
func TestLiveStatus(t *testing.T) {
	f := newFakeTwitch(t)
	f.live = []string{"100"}
	hub := &fakeHub{channels: []string{"Streamer"}, botToken: "bot-token"}
	run(t, newTestAdapter(t, f), hub)
	waitFor(t, "live at start", func() bool { return hub.lastLive() == "streamer:true" })

	bot := f.sessionOf("bot-token")
	ev := map[string]any{"broadcaster_user_id": "100", "broadcaster_user_login": "streamer"}
	f.notify(bot, "l1", "stream.offline", ev)
	waitFor(t, "offline", func() bool { return hub.lastLive() == "streamer:false" })
	f.notify(bot, "l2", "stream.online", ev)
	waitFor(t, "online", func() bool { return hub.lastLive() == "streamer:true" })
}
