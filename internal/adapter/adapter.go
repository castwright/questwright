// Package adapter is the contract between questwright's server and a chat
// platform. An adapter reads one connection (an IRC network, a Twitch bot, a
// Discord bot) and hands what it sees to a Hub; the server routes it to the
// right world by channel, so adapters never know about worlds.
package adapter

import (
	"context"
	"log/slog"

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
	// Rename says a user changed nick on this network. Each world bound here
	// follows them, and its ruleset prices the rename.
	Rename(oldNick, newNick string)
	// Channels lists the channels bound to this adapter, as configured, so it
	// knows what to join or subscribe to.
	Channels() []string
}

// Factory builds an adapter from its config entry. name is the entry's name
// (and the network its messages carry). decode strictly decodes the entry's
// type-specific settings into v; unknown fields are errors.
type Factory func(name string, decode func(v any) error, log *slog.Logger) (Adapter, error)

// Types maps a config `type:` to its factory.
type Types map[string]Factory
