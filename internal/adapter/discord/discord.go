// Package discord is questwright's Discord adapter: one bot token, reading the
// text channels its worlds bind (by channel ID) and answering in them.
// Ported from annoybots' transport, minus its slash commands.
//
// Reading message text needs the privileged MESSAGE CONTENT intent, switched
// on for the bot in the Discord developer portal. Without it the bot connects
// but every message arrives empty.
package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/internal/adapter"
)

// Config is a `discord` adapter's settings.
type Config struct {
	TokenEnv string `yaml:"token_env"` // the bot token, without "Bot "
}

const (
	outboxSize = 256
	maxLen     = 2000 // Discord's message length limit, in characters
)

// session is the slice of discordgo.Session the adapter uses, so tests can
// stand in for the gateway.
type session interface {
	Open() error
	Close() error
	ChannelMessageSend(channelID, content string, options ...discordgo.RequestOption) (*discordgo.Message, error)
	AddHandler(handler any) func()
	// Self is the bot's own username and user ID, once connected.
	Self() (name, id string)
}

// gateway wraps a real discordgo session.
type gateway struct{ *discordgo.Session }

// ChannelMessageSend sends without pinging anyone. Lines repeat names players
// picked, and a guild can be called @everyone.
func (g gateway) ChannelMessageSend(channelID, content string, options ...discordgo.RequestOption) (*discordgo.Message, error) {
	return g.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content: content, AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}},
	}, options...)
}

func (g gateway) Self() (string, string) {
	if g.State != nil && g.State.User != nil {
		return g.State.User.Username, g.State.User.ID
	}
	return "", ""
}

func dial(token string) (session, error) {
	dg, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, err
	}
	dg.Identify.Intents = discordgo.IntentGuildMessages |
		discordgo.IntentDirectMessages |
		discordgo.IntentMessageContent
	dg.SyncEvents = true // else each message gets a goroutine, and two can swap places
	return gateway{dg}, nil
}

// New returns the `discord` adapter type. getenv resolves token_env.
func New(getenv func(string) string) adapter.Factory {
	return newWith(getenv, dial)
}

func newWith(getenv func(string) string, dialer func(string) (session, error)) adapter.Factory {
	return func(name string, decode func(any) error, log *slog.Logger) (adapter.Adapter, error) {
		var cfg Config
		if err := decode(&cfg); err != nil {
			return nil, err
		}
		if cfg.TokenEnv == "" {
			return nil, fmt.Errorf("adapter %s (discord): token_env is required", name)
		}
		return &Adapter{
			name: name, cfg: cfg, log: log, getenv: getenv, dial: dialer,
			out: make(chan outMsg, outboxSize),
		}, nil
	}
}

type outMsg struct{ channel, text string }

// Adapter is one Discord bot.
type Adapter struct {
	name   string
	cfg    Config
	log    *slog.Logger
	getenv func(string) string
	dial   func(token string) (session, error)
	out    chan outMsg
}

var (
	_ adapter.Adapter  = (*Adapter)(nil)
	_ adapter.Rebinder = (*Adapter)(nil)
)

// Rebind does nothing: the bot hears every channel it's been invited to, and the
// server drops the ones no world plays in.
func (a *Adapter) Rebind(string) {}

// Say queues a message to a channel ID.
func (a *Adapter) Say(_, target, text string) {
	select {
	case a.out <- outMsg{channel: target, text: text}:
	default:
		a.log.Warn("outbox full, dropping a message", "channel", target)
	}
}

// Action is IRC's /me, in italics.
func (a *Adapter) Action(network, target, text string) { a.Say(network, target, "_"+text+"_") }

// Run connects to the gateway and reads until ctx ends. discordgo reconnects
// on its own after a drop; Run returns an error only when it can't connect.
func (a *Adapter) Run(ctx context.Context, hub adapter.Hub) error {
	token := a.getenv(a.cfg.TokenEnv)
	if token == "" {
		return fmt.Errorf("%s is empty: no bot token", a.cfg.TokenEnv)
	}
	s, err := a.dial(token)
	if err != nil {
		return err
	}
	remove := s.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageCreate) {
		self, selfID := s.Self()
		if m.Author == nil || m.Author.Bot || m.Author.ID == selfID {
			return
		}
		hub.Deliver(toMessage(m, self, selfID))
	})
	defer remove()
	if err := s.Open(); err != nil {
		return fmt.Errorf("discord open: %w", err)
	}
	a.log.Info("connected to Discord")

	var wg sync.WaitGroup
	wg.Go(func() { a.sendLoop(ctx, s) })
	<-ctx.Done()
	wg.Wait()
	if err := s.Close(); err != nil && !errors.Is(err, context.Canceled) {
		a.log.Warn("discord close failed", "err", err)
	}
	return nil
}

// sendLoop sends queued messages one at a time; discordgo paces them to
// Discord's rate limits.
func (a *Adapter) sendLoop(ctx context.Context, s session) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-a.out:
			if _, err := s.ChannelMessageSend(m.channel, clip(m.text)); err != nil {
				a.log.Warn("send failed", "channel", m.channel, "err", err)
			}
		}
	}
}

// toMessage turns a Discord message into a chat line. The channel is the
// channel ID (worlds bind IDs); the account is the user ID, which never
// changes; the nick is the server nickname if set, else the username.
func toMessage(m *discordgo.MessageCreate, self, selfID string) chat.Message {
	nick, account := "", ""
	if m.Author != nil {
		nick, account = m.Author.Username, m.Author.ID
		if m.Member != nil && m.Member.Nick != "" {
			nick = m.Member.Nick
		}
	}
	return chat.Message{
		Channel: m.ChannelID,
		Nick:    nick,
		Text:    replaceMentions(m.Content, m.Mentions, selfID, self),
		Private: m.GuildID == "",
		Self:    self,
		Account: account,
	}
}

// replaceMentions rewrites "<@id>" and "<@!id>" to the user's name (the bot's
// own mention becomes self), so "@questwright" reads like an IRC highlight.
func replaceMentions(content string, mentions []*discordgo.User, selfID, self string) string {
	for _, u := range mentions {
		if u == nil {
			continue
		}
		name := u.Username
		if u.ID == selfID && self != "" {
			name = self
		}
		content = strings.ReplaceAll(content, "<@"+u.ID+">", name)
		content = strings.ReplaceAll(content, "<@!"+u.ID+">", name)
	}
	return content
}

// clip keeps a message within Discord's length limit.
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}
