// Package chat holds the platform-neutral types a game talks to chat through:
// an inbound Message, and the Sender (plus optional Noticer) that carries
// replies back out. Adapters for each network translate to and from these, so
// the game never imports an IRC, Twitch or Discord library.
package chat

// Message is a normalized inbound chat line, deliberately independent of any
// chat library so the game can be unit-tested and reused across networks.
type Message struct {
	Network string // logical network name, e.g. "libera" or "twitch"
	Channel string // channel where it was said; for PMs, the sender's nick
	Nick    string // who said it
	Text    string // message body
	Private bool   // true if a direct message rather than a channel
	Self    string // the bot's own current nick on this network
	Account string // verified, stable identity (IRC services account, or the platform user ID on Discord, Twitch, YouTube, Kick); empty if none
	Ident   string // IRC username/ident from the prefix; empty off-IRC
	Host    string // IRC hostname/cloak from the prefix; empty off-IRC
}

// Sender emits lines back out to any network by name.
type Sender interface {
	Say(network, target, text string)
	Action(network, target, text string)
}

// Noticer is an optional capability: transports with a distinct "notice" channel
// (IRC NOTICE) implement it. Callers type-assert a Sender to it and fall back to
// Say when it's absent (e.g. Discord, which has no NOTICE).
type Noticer interface {
	Notice(network, target, text string)
}
