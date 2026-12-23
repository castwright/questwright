package game

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// The activity feed is a capped, newest-first log of the realm's dramatic
// moments — level-ups, monster and boss kills, deaths, duels, feats, godsends.
// The bots write it as those events fire; the web dashboard reads it to show a
// live "what's happening" panel, giving the game a memory beyond ephemeral chat.

const (
	feedKey = "rpg:feed"
	feedCap = 150 // most recent events retained
)

// FeedEvent is one entry in the activity log.
type FeedEvent struct {
	Ts   int64  `json:"ts"`   // unix seconds when it happened
	Text string `json:"text"` // the announcement, with heroes under their public names
}

// record appends an event to the capped feed. Best-effort — a feed hiccup must
// never disrupt the game.
func (m *Manager) record(text string) {
	blob, err := json.Marshal(FeedEvent{Ts: m.now().Unix(), Text: text})
	if err != nil {
		return
	}
	_ = m.store.ListPush(context.Background(), feedKey, string(blob), feedCap)
	m.publish(Event{Kind: EventFeed, Text: text})
}

// drama announces a dramatic event in-channel AND records it to the activity
// feed. Use it in place of out.Say for highlight-reel moments; keep plain Say for
// command replies and routine chatter that shouldn't clutter the feed.
//
// Pass heroes as players, not nicks: chat hears the nick they go by there, and
// the feed, which anyone can read, gets their public name.
func (m *Manager) drama(network, channel, format string, args ...any) {
	m.out.Say(network, channel, fmt.Sprintf(format, args...))
	public := slices.Clone(args)
	for i, a := range public {
		if p, ok := a.(player); ok {
			public[i] = m.publicName(p)
		}
	}
	m.record(fmt.Sprintf(format, public...))
}
