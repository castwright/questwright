package server

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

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
type worldChannel struct {
	key                        string // bindingKey(network, channel)
	network, channel, platform string
	b                          *binding // nil in a config world's own list
}

// stream is whose stream it is; see binding.stream. It can change while we
// watch, when accounts are linked or unlinked.
func (c worldChannel) stream() string {
	if c.b == nil {
		return ""
	}
	return c.b.stream()
}

// title is what people call the channel, or "" if nobody said.
func (c worldChannel) title() string {
	if c.b == nil {
		return ""
	}
	return c.b.title
}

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

// listedIn is which chats people are in on the networks these channels are on, by
// presence.SharedNicks.Key. The game only knows the last one it saw them in, and
// for someone in two that's whichever list came last.
func (w *World) listedIn(cs []worldChannel) map[string][]string {
	out := map[string][]string{}
	if w.present == nil {
		return out
	}
	var done []string
	for _, c := range cs {
		if !slices.Contains(done, c.network) {
			done = append(done, c.network)
			maps.Copy(out, w.present.In(c.network))
		}
	}
	return out
}

// leavingSink tells chat activity when a list says someone left, so having
// spoken in a channel doesn't keep them in it. It's for worlds whose channels
// can change: in the config's, leaving any channel is leaving the world.
type leavingSink struct {
	presence.Sink
	a       *presence.Activity
	channel string
}

func (s leavingSink) Absent(network, nick, account string, reason presence.AbsentReason) {
	switch reason {
	case presence.Part, presence.Kick:
		s.a.Left(network, nick, account, s.channel)
	case presence.Quit:
		s.a.Left(network, nick, account, "")
	}
	s.Sink.Absent(network, nick, account, reason)
}

// recount goes by which streams are live now: being in the chat of one that isn't
// keeps nobody online, and whoever's in the chat of one that is, is.
func (w *World) recount() {
	if w.watch == nil {
		return
	}
	w.present.Recheck()
	w.Game.DropChat()
}

// leaveChannel forgets whatever w knew from b, which is no longer bound.
// Whoever was only here through it goes offline. Anyone another of its channels
// still has, in chat or on its list, stays.
func (w *World) leaveChannel(b *binding) {
	if w.watch != nil {
		w.watch.forget(b.key)
	}
	if w.activity != nil {
		w.activity.Forget(b.network, b.channel)
	}
	w.present.Release("list:" + b.key)
	// The game only knows the last channel it saw someone in, so say who's still
	// in another. That leaves the ones who got in by a command, not a source.
	w.Game.LeaveChannel(b.network, b.channel, w.present.Where(b.network))
}

// watch is what a stream world knows about being watched: which of its
// channels are live, and in a strict world, who Twitch says is in chat.
type watch struct {
	always   atomic.Bool // live: always
	strict   atomic.Bool
	shared   bool // its channels can change, and belong to several streamers
	channels func() []worldChannel

	mu      sync.Mutex
	live    map[string]bool           // bindingKey → on air
	chatter map[string]string         // bindingKey + login → Twitch user ID
	inChat  map[string]map[string]int // Twitch user ID → bindingKey → how many logins they're there under
}

// newWatch watches wc's own channels. A world whose channels can change swaps
// in its own list.
func newWatch(wc WorldConfig, types map[string]string) *watch {
	var fixed []worldChannel
	for _, b := range wc.Channels {
		fixed = append(fixed, worldChannel{network: b.Network, channel: b.Channel, platform: types[b.Network]})
	}
	w := &watch{
		channels: func() []worldChannel { return fixed },
		live:     map[string]bool{}, chatter: map[string]string{}, inChat: map[string]map[string]int{},
	}
	w.always.Store(wc.Live == liveAlways)
	w.strict.Store(wc.Presence.Strict)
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

// forget drops what's known about a channel that's been unbound.
func (w *watch) forget(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.live, key)
	for k, id := range w.chatter {
		if strings.HasPrefix(k, key+"\x00") {
			w.left(k, key, id)
		}
	}
}

// forgetChatters empties every channel's list.
func (w *watch) forgetChatters() {
	w.mu.Lock()
	defer w.mu.Unlock()
	clear(w.chatter)
	clear(w.inChat)
}

// left takes one login off a channel's chatters. Caller holds w.mu.
func (w *watch) left(k, key, id string) {
	delete(w.chatter, k)
	if w.inChat[id][key]--; w.inChat[id][key] <= 0 {
		delete(w.inChat[id], key)
	}
	if len(w.inChat[id]) == 0 {
		delete(w.inChat, id)
	}
}

// waits reports whether there's a stream to wait for. A world with nowhere to
// stream is always live, unless it just hasn't been given a channel yet.
func (w *watch) waits() bool {
	if w.always.Load() {
		return false
	}
	cs := w.channels()
	return w.shared && len(cs) == 0 ||
		slices.ContainsFunc(cs, func(c worldChannel) bool { return platformsWithStreams[c.platform] })
}

// isLive reports whether any of the world's channels is on air. In a world
// several streamers share, one going offline changes nothing for the rest.
func (w *watch) isLive() bool {
	if !w.waits() {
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

// onAir reports whether one channel is.
func (w *watch) onAir(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.live[key]
}

// liveStreams is whose streams are on air: any of a streamer's channels will do.
func (w *watch) liveStreams() map[string]bool {
	cs := w.channels()
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]bool{}
	for _, c := range cs {
		if w.live[c.key] {
			out[c.stream()] = true
		}
	}
	return out
}

// counts reports whether being in a channel's chat is watching: its streamer has to
// be live, on that channel or another of theirs. Where there's no stream to wait for,
// it always is.
func (w *watch) counts(network, channel string) bool {
	if !w.waits() {
		return true
	}
	key := bindingKey(network, channel)
	cs := w.channels()
	i := slices.IndexFunc(cs, func(c worldChannel) bool { return bindingKey(c.network, c.channel) == key })
	return i >= 0 && w.liveStreams()[cs[i].stream()]
}

// needsChatters reports whether network's chat presence is only half of what
// a strict world asks for.
func (w *watch) needsChatters(network string) bool {
	return w.strict.Load() && slices.ContainsFunc(w.channels(), func(c worldChannel) bool {
		return c.network == network && c.platform == "twitch"
	})
}

// checksChat reports whether strict has anything to check: without a Twitch
// channel, nobody could ever be in chat.
func (w *watch) checksChat() bool {
	return w.strict.Load() && slices.ContainsFunc(w.channels(), func(c worldChannel) bool { return c.platform == "twitch" })
}

// chattingIn is which of the world's Twitch chats a user is in.
func (w *watch) chattingIn(userID string) []worldChannel {
	cs := w.channels()
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(cs), func(c worldChannel) bool { return w.inChat[userID][c.key] == 0 })
}

// chatting reports whether a user is in a chat that counts. In a shared world
// that's the chat of someone who's live: idling in an offline channel while
// another streamer works isn't watching.
func (w *watch) chatting(userID string) bool {
	in := w.chattingIn(userID)
	if !w.shared || !w.waits() {
		return len(in) > 0
	}
	live := w.liveStreams()
	return slices.ContainsFunc(in, func(c worldChannel) bool { return live[c.stream()] })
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
		if s.w.inChat[account] == nil {
			s.w.inChat[account] = map[string]int{}
		}
		s.w.inChat[account][s.key]++
	}
	s.w.mu.Unlock()
	s.Sink.Present(network, nick, account, channel)
}

func (s chattersSink) Absent(network, nick, account string, reason presence.AbsentReason) {
	s.w.mu.Lock()
	k := s.key + "\x00" + strings.ToLower(nick)
	if id, ok := s.w.chatter[k]; ok {
		s.w.left(k, s.key, id)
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
	if !w.watch.checksChat() {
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
	in := w.announceIn(account)
	if cs := w.channels(); in.network == "" && len(cs) > 0 {
		in = cs[0] // the name still has to come from somewhere
	}
	w.Game.Enlist(account, in.network, w.accounts.Display(context.Background(), account))
}

// streamInfo tells the play client which rules apply and where to watch.
func (w *World) streamInfo() live.StreamInfo {
	info := live.StreamInfo{World: w.ID, Ruleset: w.Game.Ruleset().Name(), Channels: []live.Channel{}}
	if w.watch == nil {
		return info
	}
	info.Live = w.watch.isLive()
	for _, c := range w.watch.channels() {
		if platformsWithStreams[c.platform] {
			info.Channels = append(info.Channels, live.Channel{Platform: c.platform, Channel: c.channel, Title: c.title(), Live: w.watch.onAir(c.key), PageOnly: c.b != nil && c.b.pageOnly.Load()})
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
// platform they've linked if the world has one, else the world's first. When
// several streamers share the world, only the one they're watching will do. If
// we can't tell who that is, it's nowhere: the feed still has the news.
func (w *World) announceIn(account string) worldChannel {
	ids := w.accounts.Identities(context.Background(), account)
	cs := w.watching(ids)
	if len(cs) == 0 {
		return worldChannel{}
	}
	for _, id := range ids {
		prefix, _, _ := strings.Cut(id, "|")
		for _, c := range cs {
			if prefix == c.platform || prefix == c.network {
				return c
			}
		}
	}
	return cs[0]
}

// watching is the channels of the one streamer a viewer with these identities
// must be watching, or none if it could be more than one.
func (w *World) watching(ids []string) []worldChannel {
	cs := w.watch.channels()
	only := func(from []worldChannel) string {
		who := ""
		for _, c := range from {
			if who != "" && c.stream() != who {
				return ""
			}
			who = c.stream()
		}
		return who
	}
	if !w.watch.shared || len(cs) == 0 || only(cs) != "" {
		return cs
	}
	var in []worldChannel
	for _, id := range ids {
		if user, ok := strings.CutPrefix(id, "twitch|"); ok {
			in = append(in, w.watch.chattingIn(user)...)
		}
	}
	live := w.watch.liveStreams()
	notLive := func(c worldChannel) bool { return !live[c.stream()] }
	who := only(slices.DeleteFunc(in, notLive))
	if who == "" && len(in) == 0 {
		who = only(slices.DeleteFunc(slices.Clone(cs), notLive))
	}
	return slices.DeleteFunc(slices.Clone(cs), func(c worldChannel) bool { return c.stream() != who })
}
