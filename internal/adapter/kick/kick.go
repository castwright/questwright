// Package kick is questwright's Kick adapter. Kick delivers chat and channel
// events only by webhook, so the server must be reachable at a public HTTPS
// address (http.public_url): Kick posts to <public_url>/hooks/<adapter name>,
// which you set as the webhook URL in the Kick app's settings. Self-hosters
// need a tunnel or a reverse proxy for that.
//
// Every webhook is checked against Kick's signature, rejected when stale, and
// delivered once even if Kick retries it. Replies go out through Kick's chat
// API as the bot account if one is connected, else as the streamer.
package kick

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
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

// Config is a `kick` adapter's settings.
type Config struct {
	// PublicKey is Kick's webhook signing key (PEM). Empty fetches it from
	// Kick at start; set it to pin the key.
	PublicKey string `yaml:"public_key"`
	// MaxAge is how old a webhook may be. Default 10m.
	MaxAge Duration `yaml:"max_age"`
	Rate   Rate     `yaml:"rate"`
	APIURL string   `yaml:"api_url"` // for tests
}

// Duration is a time.Duration written as "10m".
type Duration time.Duration

// UnmarshalYAML parses a Go duration.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: duration %q: want e.g. 10m", n.Line, n.Value)
	}
	*d = Duration(v)
	return nil
}

// Rate paces replies.
type Rate struct {
	Burst     int     `yaml:"burst"`
	PerSecond float64 `yaml:"per_second"`
}

const (
	defaultAPIURL = "https://api.kick.com/public/v1"
	maxLen        = 500
	outboxSize    = 256
	maxBody       = 1 << 20
	seenSize      = 4096
)

// Events this adapter subscribes each connected channel to.
var subscribedEvents = []string{
	"chat.message.sent", "channel.followed",
	"channel.subscription.new", "channel.subscription.renewal", "channel.subscription.gifts",
	"kicks.gifted", "livestream.status.updated",
}

func (c *Config) defaults() error {
	if c.MaxAge < 0 || c.Rate.Burst < 0 || c.Rate.PerSecond < 0 {
		return errors.New("durations and rates must not be negative")
	}
	if c.MaxAge == 0 {
		c.MaxAge = Duration(10 * time.Minute)
	}
	if c.Rate.Burst == 0 {
		c.Rate.Burst = 10
	}
	if c.Rate.PerSecond == 0 {
		c.Rate.PerSecond = 1
	}
	if c.APIURL == "" {
		c.APIURL = defaultAPIURL
	}
	return nil
}

// New returns the `kick` adapter type.
func New() adapter.Factory {
	return func(name string, decode func(any) error, log *slog.Logger) (adapter.Adapter, error) {
		var cfg Config
		if err := decode(&cfg); err != nil {
			return nil, err
		}
		if err := cfg.defaults(); err != nil {
			return nil, fmt.Errorf("adapter %s (kick): %w", name, err)
		}
		a := &Adapter{name: name, cfg: cfg, log: log, http: &http.Client{Timeout: 20 * time.Second},
			out: make(chan outMsg, outboxSize), seen: newRecent(seenSize), now: time.Now}
		if cfg.PublicKey != "" {
			key, err := parseKey(cfg.PublicKey)
			if err != nil {
				return nil, fmt.Errorf("adapter %s (kick): public_key: %w", name, err)
			}
			a.key = key
		}
		return a, nil
	}
}

type outMsg struct{ channel, text string }

// channel is a bound Kick channel, by slug.
type channel struct {
	slug   string
	id     int64
	owner  *api // the streamer's grant
	sender *api // who replies there

	mu      sync.Mutex
	liveSet time.Time // when a webhook last said whether it's live
}

// Adapter is one Kick app.
type Adapter struct {
	adapter.Changes

	name string
	cfg  Config
	log  *slog.Logger
	http *http.Client
	out  chan outMsg
	now  func() time.Time

	mu    sync.Mutex
	key   *rsa.PublicKey
	hub   adapter.Hub         // set while running; webhooks before that get 503
	chans map[string]*channel // slug → channel; only Run's own loop changes it
	byID  map[int64]*channel  // the same ones
	botID int64               // who we reply as; 0 when it's each streamer
	seen  *recent

	keyMu    sync.Mutex // held while asking for a new key
	keyAsked time.Time  // when we last did. Needs keyMu
}

// keyEvery is how often a bad signature can make us ask for Kick's key again.
// Anyone can send one.
const keyEvery = time.Minute

var (
	_ adapter.Adapter  = (*Adapter)(nil)
	_ adapter.Rebinder = (*Adapter)(nil)
	_ adapter.Webhooks = (*Adapter)(nil)
)

// retryAfter is how long to wait before trying a channel again when Kick, or
// the store with its grant, didn't answer. It doubles up to maxRetry. A var so
// tests can shorten it.
var retryAfter = 5 * time.Second

const maxRetry = 5 * time.Minute

// liveCheckEvery is how often to ask Kick who's on air, in case a webhook never
// came. A webhook from the last liveSettle outranks the answer, which may be older.
// Vars so tests can shorten them.
var (
	liveCheckEvery = 5 * time.Minute
	liveSettle     = 3 * time.Minute
)

// subscribedCheckEvery is how often to see that we're still subscribed. Kick drops
// an event whose webhooks have failed for a day. A var so tests can shorten it.
var subscribedCheckEvery = time.Hour

// Say queues a line for a channel (by slug).
func (a *Adapter) Say(_, target, text string) {
	select {
	case a.out <- outMsg{channel: strings.ToLower(target), text: text}:
	default:
		a.log.Warn("outbox full, dropping a line", "channel", target)
	}
}

// Action is IRC's /me; Kick has none.
func (a *Adapter) Action(network, target, text string) { a.Say(network, target, "* "+text) }

// Run looks up the bound channels, makes sure each connected one is
// subscribed to its events, and sends replies until ctx ends. Webhooks arrive
// through Webhook meanwhile. Channels come and go without touching the others.
func (a *Adapter) Run(ctx context.Context, hub adapter.Hub) error {
	a.mu.Lock()
	key := a.key
	a.mu.Unlock()
	if key == nil {
		k, err := (&api{http: a.http, base: a.cfg.APIURL}).publicKey(ctx)
		if err != nil {
			return fmt.Errorf("fetching Kick's webhook key: %w", err)
		}
		key = k
	}

	var bot *api
	var botID int64
	ts, err := hub.BotGrant(ctx)
	if err == nil {
		bot = a.newAPI(ts)
		botID, err = bot.me(ctx)
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return nil
	case !final(err):
		return fmt.Errorf("bot account: %w", err) // the server runs us again soon
	case ts == nil:
		a.log.Info("no bot account connected; replying as each streamer", "err", err)
	default:
		a.log.Warn("bot account grant doesn't work; replying as each streamer instead", "err", err)
		bot, botID = nil, 0
	}
	a.mu.Lock()
	a.key, a.botID = key, botID
	a.chans, a.byID = map[string]*channel{}, map[int64]*channel{}
	a.mu.Unlock()

	a.Take() // about to read the whole list
	todo := a.follow(ctx, hub, bot, hub.Channels())
	a.mu.Lock()
	a.hub = hub
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.hub = nil
		a.mu.Unlock()
	}()
	var wg sync.WaitGroup
	wg.Go(func() { a.sendLoop(ctx) })
	wg.Go(func() { a.checkLive(ctx, hub) })
	wg.Go(func() { a.checkSubscribed(ctx) })
	a.loop(ctx, hub, bot, todo)
	wg.Wait()
	return nil
}

// checkLive asks who's on air every few minutes. Kick doesn't send a missed webhook
// again, and a stream that never ends keeps everyone's open tab counting.
func (a *Adapter) checkLive(ctx context.Context, hub adapter.Hub) {
	t := time.NewTicker(liveCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.mu.Lock()
		chans := slices.Collect(maps.Values(a.chans))
		a.mu.Unlock()
		for _, c := range chans {
			_, live, err := c.owner.channel(ctx, c.slug)
			if err != nil {
				if ctx.Err() == nil {
					a.log.Warn("checking whether the channel's live failed", "channel", c.slug, "err", err)
				}
				continue
			}
			c.mu.Lock()
			if a.at(c.slug) == c && time.Since(c.liveSet) >= liveSettle {
				hub.Live(c.slug, live)
			}
			c.mu.Unlock()
		}
	}
}

// checkSubscribed asks again now and then for any events Kick has dropped.
func (a *Adapter) checkSubscribed(ctx context.Context) {
	t := time.NewTicker(subscribedCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.mu.Lock()
		chans := slices.Collect(maps.Values(a.chans))
		a.mu.Unlock()
		for _, c := range chans {
			if err := c.owner.ensureSubscribed(ctx, subscribedEvents); err != nil && ctx.Err() == nil {
				a.log.Warn("checking the channel's event subscriptions failed", "channel", c.slug, "err", err)
			}
		}
	}
}

// loop follows the adapter's channels until ctx ends. todo is the ones to try
// again.
func (a *Adapter) loop(ctx context.Context, hub adapter.Hub, bot *api, todo []string) {
	wait := retryAfter
	retry := time.NewTimer(wait)
	defer retry.Stop()
	for {
		if len(todo) == 0 {
			retry.Stop()
		}
		select {
		case <-ctx.Done():
			return
		case <-a.Pending():
			todo = append(todo, a.Take()...)
			wait = retryAfter
		case <-retry.C:
			wait = min(wait*2, maxRetry)
		}
		todo = a.follow(ctx, hub, bot, todo)
		retry.Reset(wait)
	}
}

// follow brings the channels with these slugs in line with what's bound: in,
// out, or over again. Until a channel's new self is ready the old one keeps
// playing. It returns the ones worth another try.
func (a *Adapter) follow(ctx context.Context, hub adapter.Hub, bot *api, slugs []string) (again []string) {
	done := map[string]bool{}
	for _, slug := range slugs {
		slug = strings.ToLower(slug)
		if done[slug] || ctx.Err() != nil {
			continue
		}
		done[slug] = true
		if !slices.ContainsFunc(hub.Channels(), func(c string) bool { return strings.EqualFold(c, slug) }) {
			a.put(slug, nil)
			continue
		}
		err := a.setUp(ctx, hub, bot, slug)
		switch {
		case err == nil || ctx.Err() != nil:
		case final(err):
			a.log.Warn("can't play this channel; connect it at /connect as the broadcaster", "channel", slug, "err", err)
			a.put(slug, nil)
		default:
			a.log.Warn("setting the channel up failed; trying again soon", "channel", slug, "err", err)
			again = append(again, slug)
		}
	}
	return again
}

// What's wrong with a channel until someone does something about it.
var (
	errNoChannel    = errors.New("no such channel")
	errOtherAccount = errors.New("connected with another Kick account")
)

// final reports whether trying again would get the same answer.
func final(err error) bool {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status/100 == 4 && ae.Status != http.StatusTooManyRequests && ae.Status != http.StatusRequestTimeout
	}
	return errors.Is(err, errNoChannel) || errors.Is(err, errOtherAccount) || errors.Is(err, connections.ErrReconnect)
}

// setUp starts one channel, or starts it over with its current grant.
func (a *Adapter) setUp(ctx context.Context, hub adapter.Hub, bot *api, slug string) error {
	ts, err := hub.ChannelGrant(ctx, slug)
	if err != nil {
		return fmt.Errorf("its grant: %w", err)
	}
	owner := a.newAPI(ts)
	ownerID, err := owner.me(ctx)
	if err != nil {
		return fmt.Errorf("its grant: %w", err)
	}
	id, live, err := owner.channel(ctx, slug)
	if err != nil {
		return fmt.Errorf("looking it up: %w", err)
	}
	if id != ownerID {
		return errOtherAccount
	}
	c := &channel{slug: slug, id: id, owner: owner, sender: owner}
	if bot != nil {
		c.sender = bot
	}
	hub.Live(slug, live) // from here on, webhooks say, and checkLive
	a.put(slug, c)
	err = owner.ensureSubscribed(ctx, subscribedEvents)
	if err != nil && final(err) {
		a.log.Warn("subscribing to the channel's events failed", "channel", slug, "err", err)
		return nil
	}
	return err
}

// at is the channel at slug, or nil.
func (a *Adapter) at(slug string) *channel {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chans[slug]
}

// put makes c the channel at slug, or takes slug out if c is nil.
func (a *Adapter) put(slug string, c *channel) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if old := a.chans[slug]; old != nil {
		if a.byID[old.id] == old { // a new slug for the same streamer may have it by now
			delete(a.byID, old.id)
		}
		delete(a.chans, slug)
	}
	if c != nil {
		a.chans[slug], a.byID[c.id] = c, c
	}
}

func (a *Adapter) newAPI(ts oauth2.TokenSource) *api {
	return &api{http: a.http, base: a.cfg.APIURL, tokens: ts}
}

// Webhook is Kick's delivery endpoint, mounted at /hooks/<adapter name>.
func (a *Adapter) Webhook() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		key, hub := a.key, a.hub
		a.mu.Unlock()
		if key == nil || hub == nil {
			w.WriteHeader(http.StatusServiceUnavailable) // Kick retries
			return
		}
		id := r.Header.Get("Kick-Event-Message-Id")
		ts := r.Header.Get("Kick-Event-Message-Timestamp")
		if err := a.signed(r.Context(), key, id, ts, body, r.Header.Get("Kick-Event-Signature")); err != nil {
			a.log.Warn("webhook with a bad signature", "remote", r.RemoteAddr, "err", err)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if sent, err := time.Parse(time.RFC3339, ts); err != nil || a.now().Sub(sent) > time.Duration(a.cfg.MaxAge) {
			a.log.Warn("stale webhook dropped", "message_id", id, "timestamp", ts)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		fresh := a.seen.add(id)
		a.mu.Unlock()
		w.WriteHeader(http.StatusOK) // answer fast so Kick doesn't retry
		if fresh {
			a.dispatch(hub, r.Header.Get("Kick-Event-Type"), body)
		}
	})
}

// signed checks a webhook's signature with key. If that fails, Kick may have changed
// its key since we asked, so we ask again, unless the config says which to use.
func (a *Adapter) signed(ctx context.Context, key *rsa.PublicKey, id, ts string, body []byte, sig string) error {
	err := verify(key, id, ts, body, sig)
	if !errors.Is(err, rsa.ErrVerification) || a.cfg.PublicKey != "" {
		return err
	}
	a.keyMu.Lock() // the rest wait for the answer
	defer a.keyMu.Unlock()
	a.mu.Lock()
	cur := a.key
	a.mu.Unlock()
	if cur.Equal(key) {
		if a.now().Sub(a.keyAsked) < keyEvery {
			return err
		}
		a.keyAsked = a.now()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		k, ferr := (&api{http: a.http, base: a.cfg.APIURL}).publicKey(ctx)
		if ferr != nil {
			a.log.Warn("couldn't check whether Kick has a new webhook key", "err", ferr)
			return err
		}
		if k.Equal(key) {
			return err
		}
		a.log.Info("Kick has a new webhook key")
		a.mu.Lock()
		a.key = k
		a.mu.Unlock()
		cur = k
	}
	return verify(cur, id, ts, body, sig)
}

// verify checks Kick's signature: RSA-SHA256 (PKCS #1 v1.5) over
// "<message id>.<timestamp>.<body>", base64-encoded.
func verify(key *rsa.PublicKey, id, ts string, body []byte, sig string) error {
	if id == "" || ts == "" || sig == "" {
		return errors.New("missing signature headers")
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return errors.New("signature isn't base64")
	}
	sum := sha256.Sum256([]byte(id + "." + ts + "." + string(body)))
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], raw)
}

type kickUser struct {
	UserID      int64  `json:"user_id"`
	Username    string `json:"username"`
	ChannelSlug string `json:"channel_slug"`
	IsAnonymous bool   `json:"is_anonymous"`
}

type event struct {
	Broadcaster kickUser   `json:"broadcaster"`
	Sender      kickUser   `json:"sender"`
	Content     string     `json:"content"`
	Follower    kickUser   `json:"follower"`
	Subscriber  kickUser   `json:"subscriber"`
	Gifter      kickUser   `json:"gifter"`
	Giftees     []kickUser `json:"giftees"`
	IsLive      bool       `json:"is_live"`
	Gift        struct {
		Amount int64 `json:"amount"`
	} `json:"gift"`
}

// dispatch turns one webhook into a chat line or a stream event.
func (a *Adapter) dispatch(hub adapter.Hub, typ string, body []byte) {
	var e event
	if err := json.Unmarshal(body, &e); err != nil {
		a.log.Warn("bad webhook body", "type", typ, "err", err)
		return
	}
	a.mu.Lock()
	c := a.byID[e.Broadcaster.UserID]
	own := a.botID != 0 && e.Sender.UserID == a.botID
	if a.botID == 0 { // the streamers are the senders, so their lines are ours
		own = a.byID[e.Sender.UserID] != nil
	}
	a.mu.Unlock()
	if c == nil {
		a.log.Debug("webhook for a channel this adapter doesn't play", "broadcaster", e.Broadcaster.UserID)
		return
	}
	actor := func(u kickUser) (string, string) {
		if u.IsAnonymous || u.UserID == 0 {
			return "", ""
		}
		return u.Username, strconv.FormatInt(u.UserID, 10)
	}
	ev := game.StreamEvent{Channel: c.slug, Count: 1}
	switch typ {
	case "chat.message.sent":
		if own {
			return
		}
		name, id := actor(e.Sender)
		hub.Deliver(chat.Message{Channel: c.slug, Nick: name, Text: e.Content, Account: id})
		return
	case "livestream.status.updated":
		c.mu.Lock()
		c.liveSet = time.Now()
		hub.Live(c.slug, e.IsLive)
		c.mu.Unlock()
		return
	case "channel.followed":
		ev.Kind = game.Follow
		ev.Actor, ev.Account = actor(e.Follower)
	case "channel.subscription.new":
		ev.Kind = game.Sub
		ev.Actor, ev.Account = actor(e.Subscriber)
	case "channel.subscription.renewal":
		ev.Kind = game.Resub
		ev.Actor, ev.Account = actor(e.Subscriber)
	case "channel.subscription.gifts":
		ev.Kind, ev.Count = game.Gift, int64(max(len(e.Giftees), 1))
		ev.Actor, ev.Account = actor(e.Gifter)
	case "kicks.gifted":
		ev.Kind, ev.Amount = game.Cheer, e.Gift.Amount // a Kick is about a cent
		ev.Actor, ev.Account = actor(e.Sender)
	default:
		return
	}
	hub.StreamEvent(ev)
}

// sendLoop posts queued replies until ctx ends.
func (a *Adapter) sendLoop(ctx context.Context) {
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
				a.log.Warn("send to a channel this adapter doesn't play", "channel", m.channel)
				continue
			}
			if !lim.Wait(ctx) {
				return
			}
			if err := c.sender.send(ctx, c.id, clip(m.text)); err != nil && ctx.Err() == nil {
				a.log.Warn("send failed", "channel", m.channel, "err", err)
			}
		}
	}
}

func parseKey(s string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		return nil, errors.New("not PEM")
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rk, nil
}

func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}

// recent remembers the last n webhook message IDs; Kick retries until it
// sees a 200, so one can arrive twice.
type recent struct {
	n    int
	ids  map[string]bool
	ring []string
	next int
}

func newRecent(n int) *recent { return &recent{n: n, ids: map[string]bool{}, ring: make([]string, n)} }

func (r *recent) add(id string) bool {
	if r.ids[id] {
		return false
	}
	if old := r.ring[r.next]; old != "" {
		delete(r.ids, old)
	}
	r.ring[r.next], r.ids[id] = id, true
	r.next = (r.next + 1) % r.n
	return true
}
