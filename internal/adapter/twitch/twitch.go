// Package twitch is questwright's Twitch adapter. Chat comes in over EventSub
// (WebSocket, so no public endpoint is needed) and goes out through Helix as
// the bot account; subs, gifts, cheers, raids and follows reach the game as
// stream events; and the chatters list counts lurkers as present.
//
// Two kinds of grant, both made at /connect: the bot account's (it chats),
// and each streamer's for their channel (it reads the channel's events and
// chatters). A channel without a streamer grant still plays chat if the
// broadcaster has made the bot a moderator, or granted channel:bot.
package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/oauth2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/adapter/pace"
	"github.com/castwright/questwright/presence"
)

// Config is a `twitch` adapter's settings. Channels are bound per world by
// login (the name in the channel's URL). The URLs are for tests.
type Config struct {
	ChattersInterval Duration `yaml:"chatters_interval"` // how often to read the chatters list; default 1m, 0 keeps the default
	Rate             Rate     `yaml:"rate"`
	APIURL           string   `yaml:"api_url"`
	IDURL            string   `yaml:"id_url"`
	EventSubURL      string   `yaml:"eventsub_url"`
}

// Rate paces outbound chat.
type Rate struct {
	Burst     int     `yaml:"burst"`
	PerSecond float64 `yaml:"per_second"`
}

// Duration is a time.Duration written as "60s".
type Duration time.Duration

// UnmarshalYAML parses a Go duration.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: duration %q: want e.g. 60s", n.Line, n.Value)
	}
	*d = Duration(v)
	return nil
}

const (
	defaultAPIURL      = "https://api.twitch.tv/helix"
	defaultIDURL       = "https://id.twitch.tv"
	defaultEventSubURL = "wss://eventsub.wss.twitch.tv/ws"
	defaultChatters    = time.Minute
	maxLen             = 500 // Twitch's chat message limit
	outboxSize         = 256
	revalidateEvery    = time.Hour
	liveCheckEvery     = 5 * time.Minute
	liveSettle         = 3 * time.Minute // Get Streams lags the events by a few minutes
)

func (c *Config) defaults() error {
	if c.ChattersInterval < 0 || c.Rate.Burst < 0 || c.Rate.PerSecond < 0 {
		return errors.New("durations and rates must not be negative")
	}
	if c.ChattersInterval == 0 {
		c.ChattersInterval = Duration(defaultChatters)
	}
	// A plain account may send 20 messages per 30 seconds; stay under it.
	if c.Rate.Burst == 0 {
		c.Rate.Burst = 15
	}
	if c.Rate.PerSecond == 0 {
		c.Rate.PerSecond = 0.6
	}
	if c.APIURL == "" {
		c.APIURL = defaultAPIURL
	}
	if c.IDURL == "" {
		c.IDURL = defaultIDURL
	}
	if c.EventSubURL == "" {
		c.EventSubURL = defaultEventSubURL
	}
	return nil
}

// New returns the `twitch` adapter type.
func New() adapter.Factory {
	return func(name string, decode func(any) error, log *slog.Logger) (adapter.Adapter, error) {
		var cfg Config
		if err := decode(&cfg); err != nil {
			return nil, err
		}
		if err := cfg.defaults(); err != nil {
			return nil, fmt.Errorf("adapter %s (twitch): %w", name, err)
		}
		return &Adapter{name: name, cfg: cfg, log: log, http: &http.Client{Timeout: 20 * time.Second},
			out: make(chan outMsg, outboxSize)}, nil
	}
}

type outMsg struct{ channel, text string }

// Adapter is one Twitch bot account and the channels it plays in.
type Adapter struct {
	name string
	cfg  Config
	log  *slog.Logger
	http *http.Client
	out  chan outMsg

	mu      sync.Mutex
	chans   map[string]*channel          // login → channel
	present map[string]map[string]string // channel login → user ID → login, from the chatters list
}

type channel struct {
	login, id string

	mu      sync.Mutex
	liveSet time.Time // when an event last said whether it's live
}

var _ adapter.Adapter = (*Adapter)(nil)

// Say queues a chat line to a channel (by login).
func (a *Adapter) Say(_, target, text string) {
	select {
	case a.out <- outMsg{channel: strings.ToLower(target), text: text}:
	default:
		a.log.Warn("outbox full, dropping a line", "channel", target)
	}
}

// Action is IRC's /me; Twitch's chat API has none, so it's italics-free text.
func (a *Adapter) Action(network, target, text string) { a.Say(network, target, "* "+text) }

// Run signs in as the bot, finds its channels, and runs chat, events and
// chatters until ctx ends. Any piece failing restarts the whole adapter (the
// server backs off between tries).
func (a *Adapter) Run(ctx context.Context, hub adapter.Hub) error {
	botTS, err := hub.BotGrant(ctx)
	if err != nil {
		return fmt.Errorf("bot account: %w", err)
	}
	bot, err := validate(ctx, a.http, a.cfg.IDURL, botTS)
	if err != nil {
		return fmt.Errorf("bot account: %w", err)
	}
	botAPI := &helix{http: a.http, apiURL: a.cfg.APIURL, idURL: a.cfg.IDURL, clientID: bot.ClientID, tokens: botTS}

	var logins []string
	for _, c := range hub.Channels() {
		logins = append(logins, strings.ToLower(strings.TrimPrefix(c, "#")))
	}
	found, err := botAPI.users(ctx, logins)
	if err != nil {
		return fmt.Errorf("looking up channels: %w", err)
	}
	chans := map[string]*channel{}
	for _, l := range logins {
		u, ok := found[l]
		if !ok {
			a.log.Warn("no Twitch channel by that name; skipping it", "channel", l)
			continue
		}
		chans[l] = &channel{login: l, id: u.ID}
	}
	a.mu.Lock()
	a.chans = chans
	a.mu.Unlock()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	fail := func(err error) {
		if err != nil && ctx.Err() == nil {
			cancel(err)
		}
	}

	// The bot's session reads chat in every channel.
	chatSess := &session{
		url: a.cfg.EventSubURL, log: a.log.With("session", "chat"), seen: newRecent(1024),
		subscribe: func(ctx context.Context, id string) error {
			for _, c := range chans {
				cond := map[string]string{"broadcaster_user_id": c.id, "user_id": bot.UserID}
				if err := botAPI.subscribe(ctx, "channel.chat.message", "1", cond, id); err != nil {
					a.log.Warn("can't read this channel's chat: grant the channel at /connect, or make the bot a moderator",
						"channel", c.login, "err", err)
				}
				// Public events: no streamer grant needed.
				for _, typ := range []string{"stream.online", "stream.offline"} {
					if err := botAPI.subscribe(ctx, typ, "1", map[string]string{"broadcaster_user_id": c.id}, id); err != nil {
						a.log.Warn("can't subscribe; live status will lag by up to 5 minutes", "channel", c.login, "event", typ, "err", err)
					}
				}
			}
			return nil
		},
		notify: func(typ string, ev json.RawMessage) {
			switch typ {
			case "channel.chat.message":
				a.onChat(hub, bot, ev)
			case "stream.online", "stream.offline":
				a.onLive(hub, chans, typ == "stream.online", ev)
			}
		},
	}
	wg.Go(func() { fail(chatSess.run(ctx)) })
	wg.Go(func() { a.sendLoop(ctx, botAPI, bot.UserID) })
	wg.Go(func() { a.checkLive(ctx, botAPI, hub, chans) })
	wg.Go(func() { fail(a.revalidate(ctx, botTS)) })

	// Each streamer's grant reads their channel's events and chatters.
	for _, c := range chans {
		ts, err := hub.ChannelGrant(ctx, c.login)
		if err != nil {
			a.log.Info("no streamer grant for this channel: chat only, no subs/raids/chatters", "channel", c.login, "err", err)
			continue
		}
		owner, err := validate(ctx, a.http, a.cfg.IDURL, ts)
		if err != nil {
			a.log.Warn("streamer grant doesn't validate; reconnect it at /connect", "channel", c.login, "err", err)
			continue
		}
		if owner.UserID != c.id {
			a.log.Warn("the channel was connected with another account; reconnect it as the broadcaster",
				"channel", c.login, "connected_as", owner.Login)
			continue
		}
		api := &helix{http: a.http, apiURL: a.cfg.APIURL, idURL: a.cfg.IDURL, clientID: owner.ClientID, tokens: ts}
		sess := &session{
			url: a.cfg.EventSubURL, log: a.log.With("session", "events", "channel", c.login), seen: newRecent(1024),
			subscribe: func(ctx context.Context, id string) error { return a.subscribeEvents(ctx, api, c, id) },
			notify:    func(typ string, ev json.RawMessage) { a.onEvent(hub, c, typ, ev) },
		}
		wg.Go(func() { fail(sess.run(ctx)) })
		wg.Go(func() { a.pollChatters(ctx, api, hub, c, bot.UserID) })
		wg.Go(func() { fail(a.revalidate(ctx, ts)) })
	}

	<-ctx.Done()
	wg.Wait()
	a.dropAll(hub)
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// subscribeEvents asks for one channel's stream events on a session.
func (a *Adapter) subscribeEvents(ctx context.Context, api *helix, c *channel, sessionID string) error {
	subs := []struct {
		typ, version string
		cond         map[string]string
	}{
		{"channel.subscribe", "1", map[string]string{"broadcaster_user_id": c.id}},
		{"channel.subscription.message", "1", map[string]string{"broadcaster_user_id": c.id}},
		{"channel.subscription.gift", "1", map[string]string{"broadcaster_user_id": c.id}},
		{"channel.cheer", "1", map[string]string{"broadcaster_user_id": c.id}},
		{"channel.raid", "1", map[string]string{"to_broadcaster_user_id": c.id}},
		{"channel.follow", "2", map[string]string{"broadcaster_user_id": c.id, "moderator_user_id": c.id}},
	}
	for _, s := range subs {
		if err := api.subscribe(ctx, s.typ, s.version, s.cond, sessionID); err != nil {
			// A missing scope (or an affiliate-only event) costs that event only.
			a.log.Warn("can't subscribe; reconnect the channel to grant it", "channel", c.login, "event", s.typ, "err", err)
		}
	}
	return nil
}

// revalidate checks the grant hourly, as Twitch requires. A grant that stops
// validating restarts the adapter, which then logs what needs reconnecting.
func (a *Adapter) revalidate(ctx context.Context, ts oauth2.TokenSource) error {
	t := time.NewTicker(revalidateEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, err := validate(ctx, a.http, a.cfg.IDURL, ts); err != nil && ctx.Err() == nil {
				return fmt.Errorf("revalidating a grant: %w", err)
			}
		}
	}
}

// chatEvent is channel.chat.message.
type chatEvent struct {
	BroadcasterLogin string `json:"broadcaster_user_login"`
	ChatterID        string `json:"chatter_user_id"`
	ChatterLogin     string `json:"chatter_user_login"`
	Message          struct {
		Text string `json:"text"`
	} `json:"message"`
}

func (a *Adapter) onChat(hub adapter.Hub, bot identity, raw json.RawMessage) {
	var ev chatEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		a.log.Warn("bad chat event", "err", err)
		return
	}
	if ev.ChatterID == bot.UserID {
		return // our own line
	}
	hub.Deliver(chat.Message{
		Channel: ev.BroadcasterLogin,
		Nick:    ev.ChatterLogin,
		Text:    ev.Message.Text,
		Self:    bot.Login,
		Account: ev.ChatterID,
	})
}

// streamEvent covers the fields the stream events share.
type streamEvent struct {
	UserID      string `json:"user_id"`
	UserLogin   string `json:"user_login"`
	IsAnonymous bool   `json:"is_anonymous"`
	IsGift      bool   `json:"is_gift"`
	Total       int    `json:"total"`
	Bits        int    `json:"bits"`
	FromLogin   string `json:"from_broadcaster_user_login"`
	FromID      string `json:"from_broadcaster_user_id"`
	Viewers     int    `json:"viewers"`
}

// toStreamEvent maps a Twitch event to the game's. ok is false for one the
// game doesn't use (a gifted sub's own channel.subscribe: the gift event
// already counted it).
func toStreamEvent(channel, typ string, raw json.RawMessage) (game.StreamEvent, bool) {
	var e streamEvent
	if err := json.Unmarshal(raw, &e); err != nil {
		return game.StreamEvent{}, false
	}
	ev := game.StreamEvent{Channel: channel, Actor: e.UserLogin, Account: e.UserID, Count: 1}
	switch typ {
	case "channel.subscribe":
		if e.IsGift {
			return ev, false
		}
		ev.Kind = game.Sub
	case "channel.subscription.message":
		ev.Kind = game.Resub
	case "channel.subscription.gift":
		ev.Kind = game.Gift
		ev.Count = int64(max(e.Total, 1))
		if e.IsAnonymous {
			ev.Actor, ev.Account = "", ""
		}
	case "channel.cheer":
		ev.Kind = game.Cheer
		ev.Amount = int64(e.Bits) // bits count as cents, 1:1
		if e.IsAnonymous {
			ev.Actor, ev.Account = "", ""
		}
	case "channel.raid":
		ev.Kind = game.Raid
		ev.Actor, ev.Account, ev.Count = e.FromLogin, e.FromID, int64(e.Viewers)
	case "channel.follow":
		ev.Kind = game.Follow
	default:
		return ev, false
	}
	return ev, true
}

func (a *Adapter) onEvent(hub adapter.Hub, c *channel, typ string, raw json.RawMessage) {
	if ev, ok := toStreamEvent(c.login, typ, raw); ok {
		hub.StreamEvent(ev)
	}
}

// onLive passes on stream.online and stream.offline.
func (a *Adapter) onLive(hub adapter.Hub, chans map[string]*channel, live bool, raw json.RawMessage) {
	var ev struct {
		BroadcasterLogin string `json:"broadcaster_user_login"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		a.log.Warn("bad stream status event", "err", err)
		return
	}
	c := chans[strings.ToLower(ev.BroadcasterLogin)]
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.liveSet = time.Now()
	hub.Live(c.login, live)
}

// checkLive asks who's on air at start, then every few minutes in case an
// event was missed. An event from the last few minutes outranks it.
func (a *Adapter) checkLive(ctx context.Context, api *helix, hub adapter.Hub, chans map[string]*channel) {
	var ids []string
	for _, c := range chans {
		ids = append(ids, c.id)
	}
	if len(ids) == 0 {
		return
	}
	t := time.NewTicker(liveCheckEvery)
	defer t.Stop()
	for {
		on, err := api.streams(ctx, ids)
		if err != nil && ctx.Err() == nil {
			a.log.Warn("checking who's live failed", "err", err)
		}
		if err == nil {
			for _, c := range chans {
				c.mu.Lock()
				if time.Since(c.liveSet) >= liveSettle {
					hub.Live(c.login, on[c.id])
				}
				c.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pollChatters reads the channel's chatters list on a timer and tells the
// world who arrived and who left. Lurkers who never type still count.
func (a *Adapter) pollChatters(ctx context.Context, api *helix, hub adapter.Hub, c *channel, botID string) {
	sink := hub.Presence(c.login)
	present := map[string]string{} // user ID → login
	poll := func() {
		list, err := api.chatters(ctx, c.id, c.id)
		if err != nil {
			if ctx.Err() == nil {
				a.log.Warn("reading chatters failed", "channel", c.login, "err", err)
			}
			return
		}
		now := map[string]string{}
		for _, ch := range list {
			if ch.UserID == botID {
				continue
			}
			now[ch.UserID] = ch.UserLogin
			if _, ok := present[ch.UserID]; !ok {
				sink.Present("", ch.UserLogin, ch.UserID, c.login)
			}
		}
		for id, login := range present {
			if _, ok := now[id]; !ok {
				sink.Absent("", login, "", presence.Timeout)
			}
		}
		present = now
		a.mu.Lock()
		if a.present == nil {
			a.present = map[string]map[string]string{}
		}
		a.present[c.login] = now
		a.mu.Unlock()
	}
	poll()
	t := time.NewTicker(time.Duration(a.cfg.ChattersInterval))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			poll()
		}
	}
}

// dropAll takes everyone the chatters lists put online offline, without a
// penalty: we stopped looking, they didn't leave.
func (a *Adapter) dropAll(hub adapter.Hub) {
	a.mu.Lock()
	present := a.present
	a.present = nil
	a.mu.Unlock()
	for login, users := range present {
		sink := hub.Presence(login)
		for _, name := range users {
			sink.Absent("", name, "", presence.Timeout)
		}
	}
}

// sendLoop sends queued lines as the bot, paced under Twitch's chat limit.
func (a *Adapter) sendLoop(ctx context.Context, api *helix, botID string) {
	lim := pace.New(a.cfg.Rate.Burst, a.cfg.Rate.PerSecond, time.Now)
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-a.out:
			a.mu.Lock()
			c := a.chans[m.channel]
			a.mu.Unlock()
			if c == nil {
				a.log.Warn("send to a channel this adapter isn't in", "channel", m.channel)
				continue
			}
			if !lim.Wait(ctx) {
				return
			}
			if err := api.send(ctx, c.id, botID, clip(m.text)); err != nil && ctx.Err() == nil {
				a.log.Warn("send failed", "channel", m.channel, "err", err)
			}
		}
	}
}

// clip keeps a line within Twitch's limit.
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}
