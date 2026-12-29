package game

import (
	"context"
	"encoding/json"
)

// The activity feed is a capped, newest-first log of the realm's dramatic
// moments — level-ups, monster and boss kills, deaths, duels, feats, godsends.
// The bots write it as those events fire; the play page reads it to show a
// live "what's happening" panel, giving the game a memory beyond ephemeral chat.

const (
	feedKey = "rpg:feed"
	feedCap = 600 // most recent events retained: ten minutes or so with 20 heroes
)

// FeedEvent is one entry in the activity log.
type FeedEvent struct {
	Ts   int64    `json:"ts"`            // unix seconds when it happened
	Text string   `json:"text"`          // the announcement, with heroes under their public names
	Who  []string `json:"who,omitempty"` // the HeroIDs of whoever it's about; none if it's everyone's business
}

// record appends an event to the capped feed. Best-effort — a feed hiccup must
// never disrupt the game. about is whose own story it is, if anyone's.
func (m *Manager) record(text string, about ...player) {
	var who []string
	for _, p := range about {
		who = append(who, HeroID(context.Background(), m.store, p.key))
	}
	blob, err := json.Marshal(FeedEvent{Ts: m.now().Unix(), Text: text, Who: who})
	if err != nil {
		return
	}
	_ = m.store.ListPush(context.Background(), feedKey, string(blob), feedCap)
	m.publish(Event{Kind: EventFeed, Text: text, Who: who})
}
