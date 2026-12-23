package server

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/presence"
)

// platformsWithStreams are the adapter types that report whether a channel is
// on air. A world bound to none of them has no stream, so it's always live.
var platformsWithStreams = map[string]bool{"twitch": true, "youtube": true, "kick": true}

// platformsWithSharedNicks are the adapter types whose names aren't unique: a
// Discord server nickname, a YouTube display name. Their messages always carry
// an account. IRC, Twitch and Kick names belong to one person at a time.
var platformsWithSharedNicks = map[string]bool{"discord": true, "youtube": true}

// worldChannel is one of a world's bindings, with its adapter's type.
type worldChannel struct{ network, channel, platform string }

// chatSource names chat activity among a world's presence sources.
const chatSource = "chat"

// chatSink is where a stream world's chat activity goes.
func (w *World) chatSink() presence.Sink { return w.present.From(chatSource) }

// listSink is where one channel's member or chatters list goes. In a stream
// world it shares the say with chat activity; in classic, being in the channel
// is all there is.
func (w *World) listSink(channelKey string) presence.Sink {
	if w.present == nil {
		return w.Game
	}
	return w.present.From("list:" + channelKey)
}

// watch is what a stream world knows about being watched: which of its
// channels are live, and in a strict world, who Twitch says is in chat.
type watch struct {
	always   bool // no stream to wait for
	strict   bool
	channels []worldChannel

	mu      sync.Mutex
	live    map[string]bool   // bindingKey → on air
	chatter map[string]string // bindingKey + login → Twitch user ID
	inChat  map[string]int    // Twitch user ID → how many of our channels they're in
}

func newWatch(wc WorldConfig, types map[string]string) *watch {
	w := &watch{always: true, strict: wc.Presence.Strict,
		live: map[string]bool{}, chatter: map[string]string{}, inChat: map[string]int{}}
	for _, b := range wc.Channels {
		typ := types[b.Network]
		w.channels = append(w.channels, worldChannel{network: b.Network, channel: b.Channel, platform: typ})
		if platformsWithStreams[typ] {
			w.always = false
		}
	}
	if wc.Live == liveAlways {
		w.always = true
	}
	return w
}

// setLive records a channel's state and reports whether it changed.
func (w *watch) setLive(key string, live bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	was := w.live[key]
	w.live[key] = live
	return was != live
}

// isLive reports whether any of the world's channels is on air.
func (w *watch) isLive() bool {
	if w.always {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, on := range w.live {
		if on {
			return true
		}
	}
	return false
}

// needsChatters reports whether network's chat presence is only half of what
// a strict world asks for.
func (w *watch) needsChatters(network string) bool {
	return w.strict && slices.ContainsFunc(w.channels, func(c worldChannel) bool {
		return c.network == network && c.platform == "twitch"
	})
}

func (w *watch) chatting(userID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inChat[userID] > 0
}

// chattersSink notes who's in one Twitch channel's chat for a strict world,
// then passes it on (the game keeps names current from it).
type chattersSink struct {
	presence.Sink
	w   *watch
	key string // the channel's bindingKey
}

func (s chattersSink) Present(network, nick, account, channel string) {
	s.w.mu.Lock()
	k := s.key + "\x00" + strings.ToLower(nick)
	if _, ok := s.w.chatter[k]; !ok {
		s.w.chatter[k] = account
		s.w.inChat[account]++
	}
	s.w.mu.Unlock()
	s.Sink.Present(network, nick, account, channel)
}

func (s chattersSink) Absent(network, nick, account string, reason presence.AbsentReason) {
	s.w.mu.Lock()
	k := s.key + "\x00" + strings.ToLower(nick)
	if id, ok := s.w.chatter[k]; ok {
		delete(s.w.chatter, k)
		if s.w.inChat[id]--; s.w.inChat[id] <= 0 {
			delete(s.w.inChat, id)
		}
	}
	s.w.mu.Unlock()
	s.Sink.Absent(network, nick, account, reason)
}

// gate says why an account's heartbeats don't count in this world right now.
func (w *World) gate(account string) string {
	if _, ok := w.Game.HeroLevel(account); !ok {
		return "no_hero"
	}
	if !w.watch.isLive() {
		return "offline"
	}
	if !w.watch.strict {
		return ""
	}
	// Strict only has something to check for viewers with a Twitch identity.
	hasTwitch := false
	for _, id := range w.accounts.Identities(context.Background(), account) {
		if user, ok := strings.CutPrefix(id, "twitch|"); ok {
			hasTwitch = true
			if w.watch.chatting(user) {
				return ""
			}
		}
	}
	if hasTwitch {
		return "not_in_chat"
	}
	return ""
}

// tabSink puts heroes online for the heartbeat. The nick it's given is the
// account, which is the hero's key.
type tabSink struct{ w *World }

func (t tabSink) Present(_, account, _, _ string) {
	c := t.w.announceIn(account)
	t.w.Game.PresentHero(account, c.network, c.channel)
}

func (t tabSink) Absent(_, account, _ string, _ presence.AbsentReason) { t.w.Game.AbsentHero(account) }

// enlist makes a hero for a viewer who signed in without ever playing in chat.
func (w *World) enlist(account string) {
	w.Game.Enlist(account, w.announceIn(account).network, w.accounts.Display(context.Background(), account))
}

// streamInfo tells the play client which rules apply and where to watch.
func (w *World) streamInfo() live.StreamInfo {
	info := live.StreamInfo{World: w.ID, Ruleset: w.Game.Ruleset().Name(), Channels: []live.Channel{}}
	if w.watch == nil {
		return info
	}
	info.Live = w.watch.isLive()
	for _, c := range w.watch.channels {
		if platformsWithStreams[c.platform] {
			info.Channels = append(info.Channels, live.Channel{Platform: c.platform, Channel: c.channel})
		}
	}
	return info
}

// platforms is where the world streams, for the play client's embedded player.
func (w *World) platforms() []string {
	var out []string
	for _, c := range w.streamInfo().Channels {
		out = append(out, c.Platform)
	}
	return out
}

// announceIn picks the channel news about a tab-only hero goes to: one on a
// platform they've linked if the world has one, else the world's first.
func (w *World) announceIn(account string) worldChannel {
	if len(w.watch.channels) == 0 {
		return worldChannel{}
	}
	for _, id := range w.accounts.Identities(context.Background(), account) {
		prefix, _, _ := strings.Cut(id, "|")
		for _, c := range w.watch.channels {
			if prefix == c.platform || prefix == c.network {
				return c
			}
		}
	}
	return w.watch.channels[0]
}
