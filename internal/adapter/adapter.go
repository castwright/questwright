// Package adapter is the contract between questwright's server and a chat
// platform. An adapter reads one connection (an IRC network, a Twitch bot, a
// Discord bot) and hands what it sees to a Hub; the server routes it to the
// right world by channel, so adapters never know about worlds.
package adapter

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/presence"
)

// Adapter is one configured connection. It sends replies (chat.Sender, and
// chat.Noticer where the platform has notices) and reads until ctx ends.
//
// Run may be called again after it returns an error: the server restarts a
// failed adapter with backoff, so Run must set up its connection afresh each
// time. Returning nil means the adapter is done and won't be restarted.
type Adapter interface {
	chat.Sender
	Run(ctx context.Context, hub Hub) error
}

// Hub is what an adapter talks to. Every call is routed by channel to the world
// bound to it; lines from unbound channels are dropped. The hub stamps the
// adapter's configured name as the network, so adapters needn't track it.
type Hub interface {
	// Deliver hands over one inbound chat line. A private message goes to the
	// first world bound on this adapter.
	Deliver(msg chat.Message)
	// StreamEvent hands over a sub, raid, cheer or similar, routed by ev.Channel.
	StreamEvent(ev game.StreamEvent)
	// Presence returns the sink for channel's world, for adapters that know
	// who's in a channel (IRC membership, Twitch chatters). An unbound channel
	// gets a sink that ignores everything.
	Presence(channel string) presence.Sink
	// Live says whether channel's stream is on air, whenever that's learned or
	// changes. Repeats are fine. Only streaming platforms call it.
	Live(channel string, live bool)
	// Rename says a user changed nick on this network. Each world bound here
	// follows them, and its ruleset prices the rename.
	Rename(oldNick, newNick string)
	// Channels lists the channels bound to this adapter right now, so it knows
	// what to join or subscribe to. The list can change: see Rebinder.
	Channels() []string
	// PageOnly reports whether channel plays without a bot in its chat. An adapter
	// that can should stop reading that chat; what it hands over is dropped anyway, and
	// so is anything the game has to say there. A change comes as a Rebind.
	PageOnly(channel string) bool
	// BotGrant is the OAuth token source for this adapter's bot account, as
	// connected at /connect. Errors wrap connections.ErrReconnect when someone
	// has to sign in (again).
	BotGrant(ctx context.Context) (oauth2.TokenSource, error)
	// ChannelGrant is the token source for what a streamer granted for channel.
	ChannelGrant(ctx context.Context, channel string) (oauth2.TokenSource, error)
	// AppToken is a token source for the platform app itself, on nobody's behalf.
	AppToken(ctx context.Context) (oauth2.TokenSource, error)
}

// Webhooks is an adapter a platform calls back over HTTP (Kick). The server
// mounts its handler at /hooks/<adapter name>, reachable at http.public_url.
type Webhooks interface {
	Webhook() http.Handler
}

// Rebinder is an adapter that can follow a change to its channels without
// dropping its connection. The server restarts the ones that aren't.
type Rebinder interface {
	// Rebind says something about channel changed: it was bound or unbound, or
	// has a new grant. If it's still in Hub.Channels, start it over; if not,
	// leave it. Rebind can be called at any time, even with nothing running,
	// and must return at once. Changes does the bookkeeping.
	Rebind(channel string)
}

// Waker is an adapter that would rather be told when a stream starts than keep
// asking the platform.
type Waker interface {
	// GoingLive says channel's streamer has gone live, or is about to. It can be
	// called at any time and as often as anyone likes, and must return at once.
	GoingLive(channel string)
}

// Changes collects Rebind calls for an adapter's own loop to act on. Embed it to
// make an adapter a Rebinder. The zero value is ready to use.
type Changes struct {
	mu      sync.Mutex
	changed map[string]bool // lower-cased channels
	wake    chan struct{}
}

// Rebind notes that channel changed.
func (c *Changes) Rebind(channel string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changed == nil {
		c.changed = map[string]bool{}
	}
	c.changed[strings.ToLower(channel)] = true
	select {
	case c.pending() <- struct{}{}:
	default:
	}
}

// Pending delivers when there's something to Take.
func (c *Changes) Pending() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending()
}

func (c *Changes) pending() chan struct{} {
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	return c.wake
}

// Take returns the channels that changed since the last Take, lower-cased.
// Call it before reading Hub.Channels, so a change that lands in between is
// seen twice rather than missed.
func (c *Changes) Take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := slices.Sorted(maps.Keys(c.changed))
	c.changed = nil
	return out
}

// Memory is a little storage of an adapter's own that outlives a restart. A key
// that was never set reads as "".
type Memory interface {
	GetStr(ctx context.Context, key string) (string, error)
	SetStr(ctx context.Context, key, value string) error
}

// Rememberer is an adapter with something to keep. It's given its Memory once,
// before the first Run.
type Rememberer interface {
	Remember(m Memory)
}

// Factory builds an adapter from its config entry. name is the entry's name
// (and the network its messages carry). decode strictly decodes the entry's
// type-specific settings into v; unknown fields are errors.
type Factory func(name string, decode func(v any) error, log *slog.Logger) (Adapter, error)

// Types maps a config `type:` to its factory.
type Types map[string]Factory
