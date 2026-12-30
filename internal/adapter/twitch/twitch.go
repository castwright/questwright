// Package twitch is questwright's Twitch adapter. Chat comes in over EventSub
// (WebSocket, so no public endpoint is needed) and goes out through Helix as
// the bot account, with the app's own token where the channel allows it, for the
// Chat Bot badge; subs, gifts, cheers, raids and follows reach the game as
// stream events; and the chatters list counts lurkers as present.
//
// Two kinds of grant, both made at /connect: the bot account's (it chats),
// and each streamer's for their channel (it reads the channel's events and
// chatters). A channel without a streamer grant still plays chat if the
// broadcaster has made the bot a moderator, or granted channel:bot.
//
// With `conduit: true` chat is read with the app's own token instead of the bot
// account's, which is what gets the bot listed under Chat Bots.
package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/oauth2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/presence"
)

// Config is a `twitch` adapter's settings. Channels are bound per world by
// login (the name in the channel's URL). The URLs are for tests.
type Config struct {
	ChattersInterval Duration `yaml:"chatters_interval"` // how often to read the chatters list; default 1m, 0 keeps the default
	Rate             Rate     `yaml:"rate"`
	Conduit          bool     `yaml:"conduit"` // read chat with the app's token, so the bot is listed under Chat Bots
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
	revalidateRetry    = time.Minute // when Twitch didn't say either way
	liveCheckEvery     = 5 * time.Minute
	liveSettle         = 3 * time.Minute // Get Streams lags the events by a few minutes
)

// retryAfter is how long to wait before trying a failed lookup, a chat we couldn't
// subscribe to, or one channel's event connection again. It doubles up to maxRetry
// for the last two. A var so tests can shorten it.
var retryAfter = 5 * time.Second

const maxRetry = 5 * time.Minute

// subscribeRetry is how long to wait before asking again for one of a channel's
// events, and it doubles. Short, because a new session has to subscribe to
// something within 10 seconds. A var so tests can shorten it.
var subscribeRetry = 250 * time.Millisecond

const subscribeTries = 4

func (c *Config) defaults() error {
	if c.ChattersInterval < 0 || c.Rate.Burst < 0 || c.Rate.PerSecond < 0 {
		return errors.New("durations and rates must not be negative")
	}
	if c.ChattersInterval == 0 {
		c.ChattersInterval = Duration(defaultChatters)
	}
	// A plain account that sends more than 20 messages in 30 seconds is ignored for
	// an hour. The most this lets through in 30 is the burst and what refills: 18.5.
	if c.Rate.Burst == 0 {
		c.Rate.Burst = 5
	}
	if c.Rate.PerSecond == 0 {
		c.Rate.PerSecond = 0.45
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
	adapter.Changes

	name string
	cfg  Config
	log  *slog.Logger
	http *http.Client
	out  chan outMsg

	mu    sync.Mutex
	chans map[string]*channel // login → channel; only the run's own loop changes it
}

type channel struct {
	login, id string

	stop    context.CancelFunc // ends events
	events  sync.WaitGroup     // reading its events and chatters
	inChat  map[string]bool    // event types subscribed to on the chat session
	refused bool               // we've said its chat can't be read
	chatSub map[string]string  // event type → that subscription's ID

	mu         sync.Mutex
	liveSet    time.Time // when an event last said whether it's live
	asBotUntil time.Time // Twitch wouldn't take the app's token here; use the bot's till then

	free time.Time // when the next line may go; only sendLoop uses it
}

var (
	_ adapter.Adapter  = (*Adapter)(nil)
	_ adapter.Rebinder = (*Adapter)(nil)
)

// channel is the one with this login, or nil if we aren't in it.
func (a *Adapter) channel(login string) *channel {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chans[strings.ToLower(login)]
}

func (a *Adapter) channels() []*channel {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Collect(maps.Values(a.chans))
}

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

// connection is what one Run holds. Its loop alone starts and stops
// channels and makes chat subscriptions, so those never race.
type connection struct {
	a      *Adapter
	hub    adapter.Hub
	bot    identity
	botAPI *helix
	fail   func(error) // ends the run

	chat     atomic.Pointer[route] // where chat subscriptions go; nil until the chat session is up
	chatUp   chan struct{}         // the chat session is ready for subscriptions
	lost     chan lostSub          // Twitch took one of the chat session's back
	stopChat func()                // nil while there's no chat session
	lookLive chan struct{}         // asks for a check of who's on air now
}

// Run signs in as the bot, finds its channels, and runs chat, events and
// chatters until ctx ends. Losing the bot's sign-in or the chat connection
// restarts the whole adapter (the server backs off between tries). Trouble
// with one channel's events is retried on its own, and channels come and go
// without touching the others.
func (a *Adapter) Run(ctx context.Context, hub adapter.Hub) error {
	botTS, err := hub.BotGrant(ctx)
	if err != nil {
		return fmt.Errorf("bot account: %w", err)
	}
	bot, err := validate(ctx, a.http, a.cfg.IDURL, botTS)
	if err != nil {
		return fmt.Errorf("bot account: %w", err)
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r := &connection{
		a: a, hub: hub, bot: bot,
		botAPI: &helix{http: a.http, apiURL: a.cfg.APIURL, idURL: a.cfg.IDURL, clientID: bot.ClientID, tokens: botTS},
		fail: func(err error) {
			if err != nil && ctx.Err() == nil {
				cancel(err)
			}
		},
		chatUp: make(chan struct{}, 1), lookLive: make(chan struct{}, 1), lost: make(chan lostSub),
	}
	a.mu.Lock()
	a.chans = map[string]*channel{}
	a.mu.Unlock()

	a.Take() // about to read the whole list
	if err := r.join(ctx, logins(hub.Channels())); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		api, ts := r.appAPI(ctx)
		var app atomic.Pointer[helix]
		app.Store(api)
		wg.Go(func() { r.keepApp(ctx, &app, ts) })
		a.sendLoop(ctx, hub, &app, r.botAPI, bot.UserID)
	})
	wg.Go(func() { r.checkLive(ctx) })
	wg.Go(func() { r.fail(a.revalidate(ctx, botTS)) })

	r.loop(ctx)

	for _, c := range a.channels() {
		c.stop()
		c.events.Wait()
	}
	if r.stopChat != nil {
		r.stopChat()
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// logins is channels as Twitch spells them, once each.
func logins(channels []string) []string {
	var out []string
	for _, c := range channels {
		if l := strings.ToLower(strings.TrimPrefix(c, "#")); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// loop follows the adapter's channels until ctx ends.
func (r *connection) loop(ctx context.Context) {
	var todo []string // changed, and not dealt with yet
	retry := time.NewTimer(0)
	retry.Stop()
	defer retry.Stop()
	// Chat subscriptions that failed, or that Twitch took back.
	rejoin, wait, waiting := time.NewTimer(0), retryAfter, false
	rejoin.Stop()
	defer rejoin.Stop()
	for {
		switch missing := r.missingChat(); {
		case !missing:
			wait = retryAfter
		case !waiting:
			rejoin.Reset(wait)
			wait, waiting = min(wait*2, maxRetry), true
		}
		select {
		case <-ctx.Done():
			return
		case <-r.chatUp:
			for _, c := range r.a.channels() {
				r.joinChat(ctx, c)
			}
			continue
		case sub := <-r.lost:
			for _, c := range r.a.channels() {
				if c.id == sub.channel {
					delete(c.inChat, sub.typ)
					delete(c.chatSub, sub.typ)
				}
			}
			continue
		case <-rejoin.C:
			waiting = false
			if r.chat.Load() != nil {
				for _, c := range r.a.channels() {
					r.joinChat(ctx, c)
				}
			}
			continue
		case <-r.a.Pending():
			todo = append(todo, logins(r.a.Take())...)
		case <-retry.C:
		}
		bound := logins(r.hub.Channels())
		var in []string
		for _, l := range todo {
			if !slices.Contains(bound, l) {
				r.leave(ctx, r.a.channel(l))
			} else if !slices.Contains(in, l) {
				in = append(in, l)
			}
		}
		if err := r.join(ctx, in); err != nil {
			if ctx.Err() == nil {
				r.a.log.Warn("can't join yet; trying again soon", "channels", in, "err", err)
			}
			todo = in
			retry.Reset(retryAfter)
			continue
		}
		todo = nil
	}
}

// join starts the channels with these logins, or starts them over if we're in
// them already. If it fails, nothing changed.
func (r *connection) join(ctx context.Context, logins []string) error {
	found, bad, err := r.botAPI.knownUsers(ctx, logins)
	if err != nil {
		return fmt.Errorf("looking up channels: %w", err)
	}
	for _, l := range logins {
		old := r.a.channel(l)
		if old != nil && found[l].ID == old.id {
			r.startOver(ctx, old)
			continue
		}
		r.leave(ctx, old) // someone else has the name now, or nobody
		if slices.Contains(bad, l) {
			r.a.log.Warn("Twitch says that can't be a channel's name; skipping it", "channel", l)
			continue
		}
		u, ok := found[l]
		if !ok {
			r.a.log.Warn("no Twitch channel by that name; skipping it", "channel", l)
			continue
		}
		c := &channel{login: l, id: u.ID, inChat: map[string]bool{}, chatSub: map[string]string{}}
		r.a.mu.Lock()
		r.a.chans[l] = c
		r.a.mu.Unlock()
		if r.stopChat == nil {
			r.startChat(ctx)
		} else if r.chat.Load() != nil {
			r.joinChat(ctx, c)
		}
		r.startEvents(ctx, c)
	}
	select {
	case r.lookLive <- struct{}{}:
	default:
	}
	return nil
}

// chatEvents is what the chat session subscribes to in each channel: its chat,
// and whether it's live.
var chatEvents = []string{chatMessage, "stream.online", "stream.offline"}

const chatMessage = "channel.chat.message"

// wants is what the chat session should have in c. A page-only channel keeps the rest:
// who's live is public, and has nothing to do with chat.
func (r *connection) wants(c *channel) []string {
	if r.hub.PageOnly(c.login) {
		return chatEvents[1:]
	}
	return chatEvents
}

func (r *connection) startEvents(ctx context.Context, c *channel) {
	ctx, c.stop = context.WithCancel(ctx)
	c.events.Go(func() { r.followEvents(ctx, c) })
}

// startOver puts a channel we're in on its current grant. Chat is read on the
// bot's sign-in, so what's coming in keeps coming in, and only what we couldn't
// subscribe to before is new.
func (r *connection) startOver(ctx context.Context, c *channel) {
	c.stop()
	c.events.Wait()
	c.mu.Lock()
	c.asBotUntil = time.Time{} // the new grant may let the app in
	c.mu.Unlock()
	if r.chat.Load() != nil {
		c.inChat, c.refused = map[string]bool{}, false
		r.joinChat(ctx, c)
	}
	r.startEvents(ctx, c)
}

// leave stops one channel, and the chat session with the last one: Twitch
// hangs up on a session with nothing to say. nil is a channel we aren't in.
func (r *connection) leave(ctx context.Context, c *channel) {
	if c == nil {
		return
	}
	r.a.mu.Lock()
	delete(r.a.chans, c.login)
	last := len(r.a.chans) == 0
	r.a.mu.Unlock()
	c.stop()
	c.events.Wait()
	for _, typ := range chatEvents {
		id := c.chatSub[typ]
		if id == "" {
			continue
		}
		if err := r.chatAPI().unsubscribe(ctx, id); err != nil && ctx.Err() == nil {
			r.a.log.Warn("can't unsubscribe; lines from this channel are ignored", "channel", c.login, "err", err)
		}
	}
	if last && r.stopChat != nil {
		r.stopChat()
		r.stopChat = nil
	}
}

// startChat opens the bot's session, which reads chat in every channel.
func (r *connection) startChat(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	r.chat.Store(nil)
	select {
	case <-r.chatUp: // from the session before
	default:
	}
	heard := newRecent(1024)
	var pipe *conduit // nil when the session's subscriptions are its own
	var at string     // the session the conduit sends to
	var cleanup sync.WaitGroup
	sess := &session{
		url: r.a.cfg.EventSubURL, log: r.a.log.With("session", "chat"), seen: newRecent(1024),
		subscribe: func(ctx context.Context, id string) error {
			to := &route{api: r.botAPI, to: toSession(id)}
			if pipe != nil {
				if err := pipe.attach(ctx, id); err != nil {
					r.withoutConduit(ctx, err)
					unused := pipe
					cleanup.Go(func() { r.closeConduit(ctx, unused) }) // chat has 10 seconds to subscribe
					pipe = nil
				} else {
					at, to = id, &route{api: pipe.api, to: toConduit(pipe.id), conduit: true}
				}
			}
			r.chat.Store(to)       // only now: whoever sees it subscribes with it
			r.chatUp <- struct{}{} // room for one, and this is the only one
			return nil
		},
		moving: func(ctx context.Context, id string) error {
			if pipe == nil || id == at {
				return nil
			}
			at = id
			return pipe.follow(ctx, id)
		},
		moved: func(id string) {
			if pipe == nil {
				r.chat.Store(&route{api: r.botAPI, to: toSession(id)})
			}
		},
		revoked: func(typ, channel string) {
			select {
			case r.lost <- lostSub{typ, channel}:
			case <-ctx.Done():
			}
		},
		notify: func(typ string, ev json.RawMessage) {
			switch typ {
			case "channel.chat.message":
				r.a.onChat(r.hub, r.bot, heard, ev)
			case "stream.online", "stream.offline":
				r.a.onLive(r.hub, typ == "stream.online", ev)
			}
		},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		pipe = r.openConduit(ctx)
		if pipe != nil {
			tokens := pipe.tokens
			cleanup.Go(func() { r.fail(r.a.revalidate(ctx, tokens)) })
		}
		err := sess.run(ctx)
		if ctx.Err() == nil {
			r.fail(err)
		}
		cancel()
		cleanup.Wait()
		if pipe != nil {
			r.closeConduit(ctx, pipe)
		}
	}()
	r.stopChat = func() { cancel(); <-done }
}

func (r *connection) closeConduit(ctx context.Context, c *conduit) {
	if err := c.close(ctx); err != nil {
		r.a.log.Warn("can't delete the conduit; Twitch will, in 72 hours", "err", err)
	}
}

// conduitLost reports whether err means the conduit, or the app's token, is no good
// for any channel, not only for the one we asked about.
func (r *connection) conduitLost(ctx context.Context, app *helix, err error) bool {
	var ae *apiError
	if notFound(err) {
		return true
	}
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
		return false
	}
	_, err = validate(ctx, r.a.http, r.a.cfg.IDURL, app.tokens)
	return errors.Is(err, errInvalid)
}

// chatAPI is whoever makes the chat session's subscriptions. Only they can end them.
func (r *connection) chatAPI() *helix {
	if to := r.chat.Load(); to != nil {
		return to.api
	}
	return r.botAPI
}

// lostSub is a chat session subscription Twitch revoked, by broadcaster ID.
type lostSub struct{ typ, channel string }

// missingChat reports whether the chat session is up without everything it needs, or
// with a chat it shouldn't have any more.
func (r *connection) missingChat() bool {
	return r.chat.Load() != nil && slices.ContainsFunc(r.a.channels(), func(c *channel) bool {
		return slices.ContainsFunc(r.wants(c), func(typ string) bool { return !c.inChat[typ] }) ||
			c.chatSub[chatMessage] != "" && r.hub.PageOnly(c.login)
	})
}

// joinChat subscribes the chat session to what it doesn't have yet in one channel.
// What it's subscribed to already stays as it is: Twitch won't make a second one on
// the same session. What fails is tried again by loop.
func (r *connection) joinChat(ctx context.Context, c *channel) {
	sub := func(typ string, cond map[string]string) error {
		if c.inChat[typ] {
			return nil
		}
		to := r.chat.Load()
		id, err := to.api.subscribe(ctx, typ, "1", cond, to.to)
		if now := r.chat.Load(); err != nil && now != to { // it moved under us
			to = now
			id, err = to.api.subscribe(ctx, typ, "1", cond, to.to)
		}
		if to.conduit && r.conduitLost(ctx, to.api, err) {
			r.fail(fmt.Errorf("the conduit can't be used any more: %w", err)) // starting over makes another
		}
		if id != "" {
			c.chatSub[typ] = id
		}
		c.inChat[typ] = err == nil
		return err
	}
	// Said once, not on every try.
	warn := r.a.log.Warn
	if c.refused {
		warn = r.a.log.Debug
	}
	had := c.inChat[chatMessage]
	c.refused = false
	if r.hub.PageOnly(c.login) {
		r.stopReading(ctx, c)
	} else if err := sub(chatMessage, map[string]string{"broadcaster_user_id": c.id, "user_id": r.bot.UserID}); err != nil {
		c.refused = true
		warn("can't read this channel's chat; still trying. grant the channel at /connect, or make the bot a moderator",
			"channel", c.login, "err", err)
	} else if !had {
		to := r.chat.Load()
		r.a.log.Info("reading chat", "channel", c.login, "conduit", to != nil && to.conduit)
	}
	// Public events: no streamer grant needed.
	for _, typ := range chatEvents[1:] {
		if err := sub(typ, map[string]string{"broadcaster_user_id": c.id}); err != nil {
			c.refused = true
			warn("can't subscribe; still trying. live status will lag by up to 5 minutes", "channel", c.login, "event", typ, "err", err)
		}
	}
}

// stopReading takes back the subscription to a channel's chat, if there is one.
func (r *connection) stopReading(ctx context.Context, c *channel) {
	id := c.chatSub[chatMessage]
	if id == "" {
		return
	}
	if err := r.chatAPI().unsubscribe(ctx, id); err != nil {
		if ctx.Err() == nil {
			r.a.log.Warn("can't unsubscribe yet; this channel's chat is ignored", "channel", c.login, "err", err)
		}
		return
	}
	delete(c.chatSub, chatMessage)
	delete(c.inChat, chatMessage)
	r.a.log.Info("not reading chat: the channel's page-only", "channel", c.login)
}

// followEvents reads a channel's events and chatters on the streamer's grant,
// for as long as the grant is good.
func (r *connection) followEvents(ctx context.Context, c *channel) {
	wait := retryAfter
	for {
		start := time.Now()
		err := r.readEvents(ctx, c)
		if err == nil || ctx.Err() != nil {
			return
		}
		if time.Since(start) >= maxRetry {
			wait = retryAfter
		}
		r.a.log.Warn("lost this channel's events; reconnecting", "channel", c.login, "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, maxRetry)
	}
}

// readEvents is one try at followEvents. It returns nil when there's no point
// in another: ctx ended, or the grant is missing, dead or someone else's.
func (r *connection) readEvents(ctx context.Context, c *channel) error {
	a := r.a
	ts, err := r.hub.ChannelGrant(ctx, c.login)
	if err != nil && !errors.Is(err, connections.ErrReconnect) {
		return fmt.Errorf("reading the streamer's grant: %w", err) // the store may be back in a moment
	}
	if err != nil {
		a.log.Info("no streamer grant for this channel: chat only, no subs/raids/chatters", "channel", c.login, "err", err)
		return nil
	}
	owner, err := validate(ctx, a.http, a.cfg.IDURL, ts)
	if errors.Is(err, errInvalid) || errors.Is(err, connections.ErrReconnect) {
		a.log.Warn("streamer grant doesn't validate; reconnect it at /connect", "channel", c.login, "err", err)
		return nil
	}
	if err != nil {
		return err
	}
	if owner.UserID != c.id {
		a.log.Warn("the channel was connected with another account; reconnect it as the broadcaster",
			"channel", c.login, "connected_as", owner.Login)
		return nil
	}
	api := &helix{http: a.http, apiURL: a.cfg.APIURL, idURL: a.cfg.IDURL, clientID: owner.ClientID, tokens: ts}
	sess := &session{
		url: a.cfg.EventSubURL, log: a.log.With("session", "events", "channel", c.login), seen: newRecent(1024),
		subscribe: func(ctx context.Context, id string) error { return a.subscribeEvents(ctx, api, c, id) },
		notify:    func(typ string, ev json.RawMessage) { a.onEvent(r.hub, c, typ, ev) },
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	wg.Go(func() { cancel(sess.run(ctx)) })
	wg.Go(func() { a.pollChatters(ctx, api, r.hub, c, r.bot.UserID) })
	wg.Go(func() { cancel(a.revalidate(ctx, ts)) })
	wg.Wait()
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) {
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
		wait := subscribeRetry
		var err error
		for try := range subscribeTries {
			if try > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(wait):
				}
				wait *= 2
			}
			if _, err = api.subscribe(ctx, s.typ, s.version, s.cond, toSession(sessionID)); err == nil || refused(err) {
				break
			}
		}
		switch {
		case err == nil:
		case !refused(err):
			return err // Twitch is having trouble; start over in a while
		default:
			// A missing scope (or an affiliate-only event) costs that event only.
			a.log.Warn("can't subscribe; reconnect the channel to grant it", "channel", c.login, "event", s.typ, "err", err)
		}
	}
	return nil
}

// refused reports whether Twitch said no, rather than failing to answer. Asking
// again would get the same.
func refused(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status/100 == 4 && ae.Status != http.StatusTooManyRequests && ae.Status != http.StatusRequestTimeout
}

// revalidate checks the grant hourly, as Twitch requires. One that stops
// validating ends whatever was using it: the adapter for the bot's, a channel's
// events for a streamer's. Trying again logs what needs reconnecting. Twitch
// failing to answer says nothing about the grant, so that's only asked again.
func (a *Adapter) revalidate(ctx context.Context, ts oauth2.TokenSource) error {
	wait, unsure := revalidateEvery, false
	for sleep(ctx, wait) {
		_, err := validate(ctx, a.http, a.cfg.IDURL, ts)
		switch {
		case err == nil:
			wait, unsure = revalidateEvery, false
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, errInvalid) || errors.Is(err, connections.ErrReconnect):
			return fmt.Errorf("revalidating a grant: %w", err)
		default:
			if !unsure { // said once, not on every try
				a.log.Warn("can't check a grant with Twitch; still using it, and trying again every minute", "err", err)
			}
			wait, unsure = revalidateRetry, true
		}
	}
	return nil
}

// chatEvent is channel.chat.message.
type chatEvent struct {
	BroadcasterLogin string `json:"broadcaster_user_login"`
	MessageID        string `json:"message_id"`
	// Where it was typed, on the copy a shared chat puts in every other channel.
	SourceLogin     string `json:"source_broadcaster_user_login"`
	SourceMessageID string `json:"source_message_id"`
	ChatterID       string `json:"chatter_user_id"`
	ChatterLogin    string `json:"chatter_user_login"`
	Message         struct {
		Text string `json:"text"`
	} `json:"message"`
}

// onChat passes on a chat line. In a shared chat every channel gets a copy, so we
// hear it once for each of them we're in. heard is the lines passed on already.
func (a *Adapter) onChat(hub adapter.Hub, bot identity, heard *recent, raw json.RawMessage) {
	var ev chatEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		a.log.Warn("bad chat event", "err", err)
		return
	}
	if ev.ChatterID == bot.UserID {
		return // our own line
	}
	if a.channel(ev.BroadcasterLogin) == nil || hub.PageOnly(ev.BroadcasterLogin) {
		return // we've left, or we don't read it: this copy mustn't stand in for one that counts
	}
	id, channel := ev.MessageID, ev.BroadcasterLogin
	if ev.SourceMessageID != "" {
		id = ev.SourceMessageID
	}
	if !heard.add(id) {
		return
	}
	// Whichever copy came first, it's answered where it was typed if we're there.
	if c := a.channel(ev.SourceLogin); c != nil {
		channel = c.login
	}
	hub.Deliver(chat.Message{
		Channel: channel,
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
func (a *Adapter) onLive(hub adapter.Hub, live bool, raw json.RawMessage) {
	var ev struct {
		BroadcasterLogin string `json:"broadcaster_user_login"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		a.log.Warn("bad stream status event", "err", err)
		return
	}
	c := a.channel(ev.BroadcasterLogin)
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.liveSet = time.Now()
	hub.Live(c.login, live)
}

// checkLive asks who's on air whenever channels join, then every few minutes in
// case an event was missed. An event from the last few minutes outranks it.
func (r *connection) checkLive(ctx context.Context) {
	t := time.NewTicker(liveCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.lookLive:
		case <-t.C:
		}
		chans := r.a.channels()
		ids := make([]string, len(chans))
		for i, c := range chans {
			ids[i] = c.id
		}
		on, err := r.botAPI.streams(ctx, ids)
		if err != nil {
			if ctx.Err() == nil {
				r.a.log.Warn("checking who's live failed", "err", err)
			}
			continue
		}
		for _, c := range chans {
			c.mu.Lock()
			if time.Since(c.liveSet) >= liveSettle {
				r.hub.Live(c.login, on[c.id])
			}
			c.mu.Unlock()
		}
	}
}

// retellEvery is how many polls apart the world hears about everyone on the
// chatters list again, in case it missed them or they've made a hero since.
const retellEvery = 5

// pollChatters reads the channel's chatters list on a timer and tells the
// world who arrived and who left. Lurkers who never type still count. When it
// stops, everyone it had goes offline without a penalty: we stopped looking,
// they didn't leave.
func (a *Adapter) pollChatters(ctx context.Context, api *helix, hub adapter.Hub, c *channel, botID string) {
	sink := hub.Presence(c.login)
	present := map[string]string{} // user ID → login
	defer func() {
		for _, login := range present {
			sink.Absent("", login, "", presence.Timeout)
		}
	}()
	polls := 0
	poll := func() {
		list, err := api.chatters(ctx, c.id, c.id)
		if err != nil {
			if ctx.Err() == nil {
				a.log.Warn("reading chatters failed", "channel", c.login, "err", err)
			}
			return
		}
		polls++
		now := map[string]string{}
		for _, ch := range list {
			if ch.UserID == botID {
				continue
			}
			now[ch.UserID] = ch.UserLogin
			if _, ok := present[ch.UserID]; !ok || polls%retellEvery == 0 {
				sink.Present("", ch.UserLogin, ch.UserID, c.login)
			}
		}
		for id, login := range present {
			if _, ok := now[id]; !ok {
				sink.Absent("", login, "", presence.Timeout)
			}
		}
		present = now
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

// clip keeps a line within Twitch's limit.
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}
