// Package youtube is questwright's YouTube adapter. A world binds a YouTube
// channel by its channel ID; while that channel is live, the adapter reads the
// broadcast's live chat, hands Super Chats, Super Stickers and memberships to
// the game as stream events, and answers in the chat.
//
// It needs the streamer's channel grant (from /connect) to find their live
// broadcast and read its chat. Replies go out as the bot account if one is
// connected, else as the streamer. Every read and every reply spends the
// project's daily API quota, so chat is read in batches, and quota makes the
// day's units last. A page-only channel's chat isn't read at all: we only ask
// whether the broadcast's still on, and for its Super Chats.
package youtube

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/oauth2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/adapter/pace"
	"github.com/castwright/questwright/internal/connections"
)

// Config is a `youtube` adapter's settings.
type Config struct {
	// DiscoverInterval is how often an offline channel is checked for a live
	// broadcast on the off chance. Default 0: only once it's told; see GoingLive.
	DiscoverInterval Duration `yaml:"discover_interval"`
	// MinPollInterval is the shortest gap between chat polls, whatever YouTube
	// suggests. Default 30s. It gets longer as the quota runs down.
	MinPollInterval Duration `yaml:"min_poll_interval"`
	// DailyQuota is how many units a day the Google Cloud project has. Default
	// 10,000, which is what Google gives everyone.
	DailyQuota int64  `yaml:"daily_quota"`
	Rate       Rate   `yaml:"rate"`
	APIURL     string `yaml:"api_url"` // for tests
}

// Rate paces replies, which cost the most quota.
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
	defaultAPIURL = "https://www.googleapis.com/youtube/v3"
	maxLen        = 200 // YouTube's live chat message limit
	outboxSize    = 256
	errorBackoff  = 30 * time.Second
	maxNickLen    = 32
	microsPerCent = 10_000
)

// retryAfter is how long to wait before reading a channel's grant again when
// the store didn't answer. It doubles up to maxRetry. A var so tests don't wait
// for it.
var retryAfter = 5 * time.Second

const maxRetry = 5 * time.Minute

// Once we're told a channel is going live, look every lookEvery for lookFor. The
// broadcast can take a while to show up, and some streamers sit on a waiting
// screen first. Vars so tests don't wait for them.
var (
	lookEvery = 30 * time.Second
	lookFor   = 10 * time.Minute
)

// wakeGap is the least time between a look that failed and the next, however
// often we're told. A var so tests don't wait for it.
var wakeGap = 5 * time.Second

func (c *Config) defaults() error {
	if c.DiscoverInterval < 0 || c.MinPollInterval < 0 || c.DailyQuota < 0 || c.Rate.Burst < 0 || c.Rate.PerSecond < 0 {
		return errors.New("durations, rates and daily_quota must not be negative")
	}
	if c.MinPollInterval == 0 {
		c.MinPollInterval = Duration(30 * time.Second)
	}
	if c.DailyQuota == 0 {
		c.DailyQuota = defaultDailyQuota
	}
	if c.Rate.Burst == 0 {
		c.Rate.Burst = 3
	}
	if c.Rate.PerSecond == 0 {
		c.Rate.PerSecond = 0.2
	}
	if c.APIURL == "" {
		c.APIURL = defaultAPIURL
	}
	return nil
}

// New returns the `youtube` adapter type.
func New() adapter.Factory {
	return func(name string, decode func(any) error, log *slog.Logger) (adapter.Adapter, error) {
		var cfg Config
		if err := decode(&cfg); err != nil {
			return nil, err
		}
		if err := cfg.defaults(); err != nil {
			return nil, fmt.Errorf("adapter %s (youtube): %w", name, err)
		}
		return &Adapter{name: name, cfg: cfg, log: log, quota: newQuota(cfg.DailyQuota, log), http: &http.Client{Timeout: 20 * time.Second},
			out: make(chan outMsg, outboxSize), live: map[string]*liveChat{}, places: map[string]place{}, wakeups: map[string]*wakeup{}}, nil
	}
}

type outMsg struct{ channel, text string }

// liveChat is a channel's current broadcast chat.
type liveChat struct {
	id     string // liveChatId
	sender *api   // who replies: the bot if connected, else the streamer
	self   string // the sender's channel ID, to skip our own lines
}

// Adapter is one YouTube connection and the channels it watches.
type Adapter struct {
	adapter.Changes

	name  string
	cfg   Config
	log   *slog.Logger
	http  *http.Client
	out   chan outMsg
	quota *quota

	mu     sync.Mutex
	live   map[string]*liveChat // channel ID → its chat, while live
	places map[string]place     // channel ID → where we'd read to

	wakeups map[string]*wakeup // channel ID → when we were told it's going live
}

type wakeup struct {
	at time.Time
	ch chan struct{} // ends the wait for the next look
}

// wakeup is channel's; the caller holds a.mu.
func (a *Adapter) wakeup(channel string) *wakeup {
	w := a.wakeups[channel]
	if w == nil {
		w = &wakeup{ch: make(chan struct{}, 1)}
		a.wakeups[channel] = w
	}
	return w
}

// GoingLive has the channel looked at now, and again for a while.
func (a *Adapter) GoingLive(channel string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.wakeup(channel)
	w.at = time.Now()
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

// ended is a broadcast we were reading coming to its end. It may only have
// dropped, so its channel is looked at for a while, as if we'd been told.
func (a *Adapter) ended(channel string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wakeup(channel).at = time.Now()
}

// backoff waits d after a look that failed, or less if we're told the channel's
// going live, which it reports. ok is false once ctx ends.
func (a *Adapter) backoff(ctx context.Context, channel string, d time.Duration) (told, ok bool) {
	a.mu.Lock()
	w := a.wakeup(channel)
	a.mu.Unlock()
	if !sleep(ctx, wakeGap) {
		return false, false
	}
	t := time.NewTimer(d - wakeGap)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false, false
	case <-t.C:
		return false, true
	case <-w.ch:
		return true, true
	}
}

// idle waits until it's time to look for a broadcast again. Every look costs
// quota, so with no interval set that's only once somebody says there's one coming.
// It returns false once ctx ends.
func (a *Adapter) idle(ctx context.Context, channel string) bool {
	a.mu.Lock()
	w := a.wakeup(channel)
	told := !w.at.IsZero() && time.Since(w.at) < lookFor
	a.mu.Unlock()
	every := time.Duration(a.cfg.DiscoverInterval)
	if told && (every == 0 || every > lookEvery) {
		every = lookEvery
	}
	var next <-chan time.Time
	if every > 0 {
		t := time.NewTimer(every)
		defer t.Stop()
		next = t.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-next:
	case <-w.ch:
	}
	return true
}

// place is how far into a chat we've read. It outlives the reading, so that
// starting a channel over, or the whole adapter, carries on from there.
type place struct {
	chatID, page string
	at           time.Time // when it was read
	next         time.Time // YouTube doesn't want to be asked before this
}

// placeKept is how long a place is good for. Past it, what was said meanwhile
// is old news.
const placeKept = 2 * time.Minute

// place is where to carry on reading a chat; its page is empty when we haven't
// been here lately.
func (a *Adapter) place(channel, chatID string) place {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.places[channel]; p.chatID == chatID && time.Since(p.at) < placeKept {
		return p
	}
	return place{}
}

func (a *Adapter) keepPlace(channel string, p place) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.places[channel] = p
}

func (a *Adapter) forgetPlace(channel string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.places, channel)
}

var (
	_ adapter.Adapter    = (*Adapter)(nil)
	_ adapter.Rebinder   = (*Adapter)(nil)
	_ adapter.Waker      = (*Adapter)(nil)
	_ adapter.Rememberer = (*Adapter)(nil)
)

// Remember gives the quota count somewhere to outlive a restart.
func (a *Adapter) Remember(m adapter.Memory) { a.quota.mem = m }

// Say queues a line for a channel's live chat.
func (a *Adapter) Say(_, target, text string) {
	select {
	case a.out <- outMsg{channel: target, text: text}:
	default:
		a.log.Warn("outbox full, dropping a line", "channel", target)
	}
}

// Action is IRC's /me; YouTube has none.
func (a *Adapter) Action(network, target, text string) { a.Say(network, target, "* "+text) }

// Run settles who replies, then watches every bound channel until ctx ends, each
// on its own, so they come and go without touching the others. A channel without a grant is skipped with
// a log line; one whose grant can't be read right now is tried again.
func (a *Adapter) Run(ctx context.Context, hub adapter.Hub) error {
	var bot *api
	var botID string
	ts, err := hub.BotGrant(ctx)
	if err == nil {
		bot = a.newAPI(ts)
		botID, err = bot.myChannel(ctx)
		for errors.Is(err, errQuota) {
			if !a.quota.wait(ctx) {
				return nil
			}
			botID, err = bot.myChannel(ctx)
		}
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return nil
	case !noGood(err):
		return fmt.Errorf("bot account: %w", err) // the server runs us again soon
	case ts == nil:
		a.log.Info("no bot account connected; replying as each streamer", "err", err)
	default:
		a.log.Warn("bot account grant doesn't work; replying as each streamer instead", "err", err)
		bot = nil
	}

	a.Take()                        // about to read the whole list
	watching := map[string]func(){} // lower-cased channel → stops watching it
	watch := func(ch string) {
		wctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if ts := a.grant(wctx, hub, ch); ts != nil {
				a.watch(wctx, hub, ch, a.newAPI(ts), bot, botID)
			}
		}()
		watching[strings.ToLower(ch)] = func() { cancel(); <-done }
	}
	for _, ch := range hub.Channels() {
		watch(ch)
	}
	if len(watching) == 0 {
		a.log.Warn("no YouTube channel is bound yet; nothing to watch")
	}
	var wg sync.WaitGroup
	wg.Go(func() { a.sendLoop(ctx) })
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-a.Pending():
			changed := a.Take()
			for _, key := range changed {
				if stop := watching[key]; stop != nil {
					stop()
					delete(watching, key)
				}
			}
			bound := hub.Channels()
			a.mu.Lock()
			maps.DeleteFunc(a.places, func(ch string, _ place) bool { return !slices.Contains(bound, ch) })
			maps.DeleteFunc(a.wakeups, func(ch string, _ *wakeup) bool { return !slices.Contains(bound, ch) })
			a.mu.Unlock()
			for _, ch := range bound {
				if slices.Contains(changed, strings.ToLower(ch)) {
					watch(ch)
				}
			}
		}
	}
	for _, stop := range watching {
		stop()
	}
	wg.Wait()
	return nil
}

// noGood reports whether err is about the grant itself, so that trying again
// would get the same answer. A 403 can also be the quota running out.
func noGood(err error) bool {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status == http.StatusUnauthorized || ae.Reason == "insufficientPermissions"
	}
	return errors.Is(err, connections.ErrReconnect) || errors.Is(err, errNoChannel)
}

func (a *Adapter) newAPI(ts oauth2.TokenSource) *api {
	return &api{http: a.http, base: a.cfg.APIURL, tokens: ts, quota: a.quota}
}

// grant reads a channel's grant, trying again for as long as the store doesn't
// answer. It returns nil when there's no point: ctx ended, or only a new
// sign-in will help.
func (a *Adapter) grant(ctx context.Context, hub adapter.Hub, channel string) oauth2.TokenSource {
	wait := retryAfter
	for {
		ts, err := hub.ChannelGrant(ctx, channel)
		if err == nil {
			return ts
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, connections.ErrReconnect) {
			a.log.Warn("no channel grant: connect it at /connect to play this channel", "channel", channel, "err", err)
			return nil
		}
		a.log.Warn("reading the channel's grant failed; trying again soon", "channel", channel, "err", err, "in", wait)
		if !sleep(ctx, wait) {
			return nil
		}
		wait = min(wait*2, maxRetry)
	}
}

// watch waits for the channel to go live, reads its chat until the broadcast
// ends, and repeats. It looks once to begin with: we may have been restarted in
// the middle of a stream.
func (a *Adapter) watch(ctx context.Context, hub adapter.Hub, channel string, owner, bot *api, botID string) {
	log := a.log.With("channel", channel)
	ownerID, err := owner.myChannel(ctx)
	for err != nil {
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, connections.ErrReconnect) {
			log.Warn("channel grant doesn't work; reconnect it at /connect", "err", err)
			return
		}
		if errors.Is(err, errQuota) {
			if !a.quota.wait(ctx) {
				return
			}
		} else {
			log.Warn("checking the channel grant failed; trying again soon", "err", err)
			if !sleep(ctx, errorBackoff) {
				return
			}
		}
		ownerID, err = owner.myChannel(ctx)
	}
	if ownerID != channel {
		log.Warn("the channel was connected with another YouTube account; reconnect it as the channel owner", "connected_as", ownerID)
		return
	}
	sender, self := owner, ownerID
	if bot != nil {
		sender, self = bot, botID
	}
	retry := errorBackoff
	for ctx.Err() == nil {
		chatID, err := owner.activeChat(ctx)
		switch {
		case errors.Is(err, errQuota):
			hub.Live(channel, false) // we can't tell until there's quota again
			log.Warn("the day's YouTube quota is used up; looking for a broadcast again when it resets", "in", untilReset(time.Now()).Round(time.Minute))
			if !a.quota.wait(ctx) {
				return
			}
			continue
		case err != nil:
			if grantGone(err) {
				hub.Live(channel, false) // tabs only count on air, and we can't tell
			}
			log.Warn("looking for a live broadcast failed", "err", err, "hint", hint(err))
			told, ok := a.backoff(ctx, channel, retry)
			if !ok {
				return
			}
			retry = min(retry*2, maxRetry)
			if told {
				retry = errorBackoff
			}
			continue
		case chatID == "":
			retry = errorBackoff
			hub.Live(channel, false)
			if !a.idle(ctx, channel) {
				return
			}
			continue
		}
		retry = errorBackoff
		if hub.PageOnly(channel) {
			log.Info("found a broadcast: the channel's page-only, so not reading its chat")
			hub.Live(channel, true)
			_, ended := a.follow(ctx, hub, channel, chatID, owner, ownerID, a.place(channel, chatID).at, log, func() bool { return false })
			if ctx.Err() != nil {
				return // stopping, not over
			}
			hub.Live(channel, false)
			log.Info("stopped following the broadcast")
			if !ended {
				if !sleep(ctx, errorBackoff) {
					return
				}
				continue
			}
			a.ended(channel)
			if !a.idle(ctx, channel) {
				return
			}
			continue
		}
		log.Info("found a broadcast: reading chat", "live_chat", chatID)
		a.mu.Lock()
		a.live[channel] = &liveChat{id: chatID, sender: sender, self: self}
		a.mu.Unlock()
		// Not on air until the chat answers: YouTube can still list a broadcast
		// whose chat has ended.
		onAir := false
		ended := a.read(ctx, hub, channel, chatID, owner, self, log, func() {
			onAir = true
			hub.Live(channel, true)
		})
		a.mu.Lock()
		delete(a.live, channel)
		a.mu.Unlock()
		if ctx.Err() != nil {
			return // stopping, not over
		}
		hub.Live(channel, false)
		log.Info("stopped reading chat")
		if !ended {
			// Our access stopped working, not the stream. Keep trying.
			if !sleep(ctx, cmp.Or(time.Duration(a.cfg.DiscoverInterval), errorBackoff)) {
				return
			}
			continue
		}
		if onAir {
			a.ended(channel)
		}
		// Asking again straight away would burn through the day's quota, if it's
		// still listed.
		if !a.idle(ctx, channel) {
			return
		}
	}
}

// grantGone reports whether YouTube, or our own store of grants, says the
// channel's sign-in no longer works.
func grantGone(err error) bool {
	var ae *apiError
	return errors.Is(err, connections.ErrReconnect) || errors.As(err, &ae) && ae.Status == http.StatusUnauthorized
}

func hint(err error) string {
	if grantGone(err) {
		return "reconnect the channel at /connect"
	}
	return "trying again soon"
}

// read polls one live chat until it ends, the channel's grant stops working, or
// ctx ends, and reports whether the chat is over. Each time the chat answers it
// calls live. It carries on from where
// we last were in it. Without that, the first page is the backlog from before we
// arrived, and is skipped.
func (a *Adapter) read(ctx context.Context, hub adapter.Hub, channel, chatID string, owner *api, self string, log *slog.Logger, live func()) (ended bool) {
	a.quota.readingOne(1)
	defer a.quota.readingOne(-1)
	from := a.place(channel, chatID)
	page, last := from.page, from.at
	if !sleep(ctx, time.Until(from.next)) {
		return false
	}
	for {
		resp, err := owner.messages(ctx, chatID, page)
		if ctx.Err() != nil {
			return false
		}
		if errors.Is(err, errQuota) {
			log.Warn("not enough YouTube quota left to read chat; only following the stream and its Super Chats until it resets", "in", untilReset(time.Now()).Round(time.Minute))
			if on, ok := a.follow(ctx, hub, channel, chatID, owner, self, last, log, a.quota.canRead); !ok || !on {
				return ok
			}
			page = "" // what was said meanwhile is old news
			continue
		}
		if errors.Is(err, errChatEnded) {
			a.forgetPlace(channel)
			return true
		}
		var ae *apiError
		if page != "" && errors.As(err, &ae) && ae.Status == http.StatusBadRequest {
			log.Warn("lost our place in the chat; carrying on from now", "err", err)
			page = ""
			if !sleep(ctx, time.Duration(a.cfg.MinPollInterval)) {
				return false
			}
			continue
		}
		if grantGone(err) {
			log.Warn("the channel's grant stopped working", "err", err, "hint", hint(err))
			return false
		}
		if err != nil {
			log.Warn("reading chat failed", "err", err)
			if !sleep(ctx, errorBackoff) {
				return false
			}
			continue
		}
		if resp.OfflineAt == "" {
			live()
		}
		if page != "" {
			for _, it := range resp.Items {
				a.handle(hub, channel, self, it)
			}
		}
		page = resp.NextPageToken
		if resp.OfflineAt != "" {
			a.forgetPlace(channel)
			return true
		}
		wait := max(time.Duration(resp.PollingIntervalMillis)*time.Millisecond, time.Duration(a.cfg.MinPollInterval), a.quota.readGap())
		now := time.Now()
		last = now
		a.keepPlace(channel, place{chatID: chatID, page: page, at: now, next: now.Add(wait)})
		if !sleep(ctx, wait) {
			return false
		}
	}
}

// checkEvery is how often a broadcast whose chat we don't read is checked on. It
// gets longer as the quota runs down. A var so tests don't wait for it.
var checkEvery = time.Minute

// follow keeps up with a broadcast without reading its chat: whether it's still on, and
// its Super Chats, those since then included if it's set. It goes on until the broadcast ends,
// which makes on false, or enough says to stop. ok is false when we can't tell any
// more, or ctx ended.
func (a *Adapter) follow(ctx context.Context, hub adapter.Hub, channel, chatID string, owner *api, self string, since time.Time, log *slog.Logger, enough func() bool) (on, ok bool) {
	a.quota.followingOne(1)
	defer a.quota.followingOne(-1)
	seen := map[string]bool{}
	first, failing := true, false
	for {
		paid, err := owner.superChats(ctx)
		switch {
		case ctx.Err() != nil, errors.Is(err, errQuota):
			return false, false
		case err != nil:
			if !failing {
				log.Warn("looking for Super Chats failed; trying again", "err", err)
			}
			failing = true
		default:
			failing = false
			if first && since.IsZero() {
				// What's there already is from before we came.
				for _, p := range paid {
					seen[p.ID] = true
					if p.Snippet.CreatedAt.After(since) {
						since = p.Snippet.CreatedAt
					}
				}
			}
			first = false
			for _, p := range slices.Backward(paid) { // they come newest first
				if seen[p.ID] || p.Snippet.CreatedAt.Before(since) {
					continue
				}
				seen[p.ID] = true
				by := p.Snippet.SupporterDetails
				if by.ChannelID == self {
					continue
				}
				hub.StreamEvent(game.StreamEvent{Kind: game.SuperChat, Channel: channel, Actor: nickOf(by.DisplayName), Account: by.ChannelID, Count: 1, Amount: p.cents()})
			}
			a.keepPlace(channel, place{chatID: chatID, at: time.Now()})
		}
		if !sleep(ctx, max(checkEvery, a.quota.followGap())) {
			return false, false
		}
		if enough() {
			return true, true
		}
		switch id, err := owner.activeChat(ctx); {
		case errors.Is(err, errQuota), grantGone(err):
			return false, false
		case err == nil && id != chatID:
			a.forgetPlace(channel)
			return false, true
		}
	}
}

// handle turns one chat item into a chat line or a stream event.
func (a *Adapter) handle(hub adapter.Hub, channel, self string, it message) {
	author := it.AuthorDetails
	if author.ChannelID == self {
		return // our own line
	}
	nick := nickOf(author.DisplayName)
	sn := it.Snippet
	ev := game.StreamEvent{Channel: channel, Actor: nick, Account: author.ChannelID, Count: 1}
	switch sn.Type {
	case "textMessageEvent":
		hub.Deliver(chat.Message{Channel: channel, Nick: nick, Text: sn.DisplayMessage, Account: author.ChannelID})
		return
	case "superChatEvent":
		ev.Kind, ev.Amount = game.SuperChat, sn.SuperChatDetails.cents()
	case "superStickerEvent":
		ev.Kind, ev.Amount = game.SuperChat, sn.SuperStickerDetails.cents()
	case "newSponsorEvent", "memberMilestoneChatEvent":
		ev.Kind = game.Member
	case "membershipGiftingEvent":
		ev.Kind, ev.Count = game.Gift, max(sn.MembershipGiftingDetails.GiftMembershipsCount, 1)
	default:
		return
	}
	hub.StreamEvent(ev)
}

// nickOf makes a display name ("@Some Handle") usable as a game nick.
func nickOf(display string) string {
	n := strings.Join(strings.Fields(strings.TrimPrefix(display, "@")), "_")
	if r := []rune(n); len(r) > maxNickLen {
		n = string(r[:maxNickLen])
	}
	return n
}

// sendLoop posts queued replies, paced to spare quota.
func (a *Adapter) sendLoop(ctx context.Context) {
	lim := pace.New(a.cfg.Rate.Burst, a.cfg.Rate.PerSecond, time.Now)
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-a.out:
			a.mu.Lock()
			lc := a.live[m.channel]
			a.mu.Unlock()
			if lc == nil {
				a.log.Debug("reply to a channel that isn't live dropped", "channel", m.channel)
				continue
			}
			if !lim.Wait(ctx) {
				return
			}
			if err := lc.sender.insert(ctx, lc.id, clip(m.text)); err != nil && ctx.Err() == nil {
				if errors.Is(err, errQuota) {
					if a.quota.firstTold() {
						a.log.Warn("no more YouTube replies today: the rest of the quota is for reading chat")
					}
					continue
				}
				why := "reply failed"
				if noGood(err) {
					why = "reply failed: the account that replies there has lost its access; connect it again at /connect"
				}
				a.log.Warn(why, "channel", m.channel, "err", err)
			}
		}
	}
}

func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
