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
	"net/http"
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
	sender *api // who replies there
}

// Adapter is one Kick app.
type Adapter struct {
	name string
	cfg  Config
	log  *slog.Logger
	http *http.Client
	out  chan outMsg
	now  func() time.Time

	mu    sync.Mutex
	key   *rsa.PublicKey
	hub   adapter.Hub         // set while running; webhooks before that get 503
	chans map[string]*channel // slug → channel
	byID  map[int64]*channel
	self  map[int64]bool // our own user IDs, to skip our lines
	seen  *recent
}

var (
	_ adapter.Adapter  = (*Adapter)(nil)
	_ adapter.Webhooks = (*Adapter)(nil)
)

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
// through Webhook meanwhile.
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
	self := map[int64]bool{}
	if ts, err := hub.BotGrant(ctx); err == nil {
		bot = a.newAPI(ts)
		if id, err := bot.me(ctx); err != nil {
			a.log.Warn("bot account grant doesn't work; replying as each streamer instead", "err", err)
			bot = nil
		} else {
			self[id] = true
		}
	}

	chans, byID := map[string]*channel{}, map[int64]*channel{}
	for _, slug := range hub.Channels() {
		slug = strings.ToLower(slug)
		ts, err := hub.ChannelGrant(ctx, slug)
		if err != nil {
			a.log.Warn("no channel grant: connect it at /connect to play this channel", "channel", slug, "err", err)
			continue
		}
		owner := a.newAPI(ts)
		ownerID, err := owner.me(ctx)
		if err != nil {
			a.log.Warn("channel grant doesn't work; reconnect it at /connect", "channel", slug, "err", err)
			continue
		}
		id, live, err := owner.channel(ctx, slug)
		if err != nil {
			a.log.Warn("no Kick channel by that name", "channel", slug, "err", err)
			continue
		}
		if id != ownerID {
			a.log.Warn("the channel was connected with another Kick account; reconnect it as the broadcaster", "channel", slug)
			continue
		}
		if err := owner.ensureSubscribed(ctx, subscribedEvents); err != nil {
			a.log.Warn("subscribing to the channel's events failed", "channel", slug, "err", err)
		}
		hub.Live(slug, live) // from here on, webhooks say
		c := &channel{slug: slug, id: id, sender: owner}
		if bot != nil {
			c.sender = bot
		}
		chans[slug], byID[id] = c, c
		if bot == nil {
			self[ownerID] = true // the streamer is the sender, so their lines are ours
		}
	}

	a.mu.Lock()
	a.key, a.hub, a.chans, a.byID, a.self = key, hub, chans, byID, self
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.hub = nil
		a.mu.Unlock()
	}()
	a.sendLoop(ctx)
	return nil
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
		if err := verify(key, id, ts, body, r.Header.Get("Kick-Event-Signature")); err != nil {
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
	own := a.self[e.Sender.UserID]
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
		hub.Live(c.slug, e.IsLive)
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
