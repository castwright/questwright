// Package irc is questwright's IRC adapter: one network connection that joins
// the channels its worlds bind, turns PRIVMSGs into chat lines, and turns
// channel membership (JOIN, PART, QUIT, KICK, NAMES, NICK) into presence.
// Ported from annoybots' transport, minus the bot-only parts (channel ops,
// botnet, plugins, Twitch-over-IRC).
package irc

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ergochat/irc-go/ircevent"
	"github.com/ergochat/irc-go/ircmsg"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/adapter/pace"
	"github.com/castwright/questwright/presence"
)

// Config is an `irc` adapter's settings. Secrets are named by *_env fields.
type Config struct {
	Server             string `yaml:"server"` // host:port
	TLS                bool   `yaml:"tls"`
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify"` // self-signed test nets only
	Nick               string `yaml:"nick"`
	User               string `yaml:"user"`
	RealName           string `yaml:"real_name"`
	PasswordEnv        string `yaml:"password_env"` // server password (PASS)
	SASLUser           string `yaml:"sasl_user"`
	SASLPasswordEnv    string `yaml:"sasl_password_env"`
	NickServPassEnv    string `yaml:"nickserv_password_env"` // IDENTIFY on connect, for networks without SASL
	Rate               Rate   `yaml:"rate"`
}

// Rate paces outbound lines: a burst, then PerSecond.
type Rate struct {
	Burst     int     `yaml:"burst"`
	PerSecond float64 `yaml:"per_second"`
}

const (
	defaultNick = "questwright"
	outboxSize  = 256
	maxLines    = 3 // one reply is never more than this
)

// Kicked from a bound channel, rejoin after a pause, at most once per
// cooldown, so a kick loop can't make the adapter hammer the server.
var (
	rejoinDelay    = 3 * time.Second
	rejoinCooldown = 20 * time.Second
)

// Every channel is looked at again this often: who's in it, or if the server
// wouldn't have us, whether it will now. A few seconds apart, so a bot in many
// channels doesn't flood the server.
var (
	recheckEvery = 5 * time.Minute
	recheckGap   = 3 * time.Second
)

func (c *Config) defaults() error {
	if c.Server == "" {
		return errors.New("server is required (host:port)")
	}
	if c.Nick == "" {
		c.Nick = defaultNick
	}
	if c.User == "" {
		c.User = c.Nick
	}
	if c.RealName == "" {
		c.RealName = "questwright"
	}
	if c.SASLUser != "" && c.SASLPasswordEnv == "" {
		return errors.New("sasl_user needs sasl_password_env")
	}
	if c.Rate.Burst < 0 || c.Rate.PerSecond < 0 {
		return errors.New("rate must not be negative")
	}
	if c.Rate.Burst == 0 {
		c.Rate.Burst = 4
	}
	if c.Rate.PerSecond == 0 {
		c.Rate.PerSecond = 0.5
	}
	return nil
}

// New returns the `irc` adapter type. getenv resolves *_env names (os.Getenv).
func New(getenv func(string) string) adapter.Factory {
	return func(name string, decode func(any) error, log *slog.Logger) (adapter.Adapter, error) {
		var cfg Config
		if err := decode(&cfg); err != nil {
			return nil, err
		}
		if err := cfg.defaults(); err != nil {
			return nil, fmt.Errorf("adapter %s (irc): %w", name, err)
		}
		return &Adapter{
			name: name, cfg: cfg, log: log, getenv: getenv,
			out: make(chan outMsg, outboxSize),
		}, nil
	}
}

type outMsg struct {
	target, text   string
	action, notice bool
}

// Adapter is one IRC network connection.
type Adapter struct {
	adapter.Changes

	name   string
	cfg    Config
	log    *slog.Logger
	getenv func(string) string
	out    chan outMsg

	mu      sync.Mutex
	members map[string]*member   // by folded nick
	rejoins map[string]time.Time // folded channel → last auto-rejoin, or the one that's coming
	joined  map[string]bool      // folded channels the server says we're in
}

// member is someone in a channel with us. The worlds know them by the nick as
// it's written, so that's what they have to hear when we lose sight of someone.
type member struct {
	nick    string
	account string            // services account, once we've seen one: NAMES doesn't say
	chans   map[string]string // folded channel → channel as seen
}

var (
	_ adapter.Adapter  = (*Adapter)(nil)
	_ adapter.Rebinder = (*Adapter)(nil)
	_ chat.Noticer     = (*Adapter)(nil)
)

// Say queues a PRIVMSG.
func (a *Adapter) Say(_, target, text string) { a.enqueue(outMsg{target: target, text: text}) }

// Action queues a CTCP ACTION (/me).
func (a *Adapter) Action(_, target, text string) {
	a.enqueue(outMsg{target: target, text: text, action: true})
}

// Notice queues a NOTICE.
func (a *Adapter) Notice(_, target, text string) {
	a.enqueue(outMsg{target: target, text: text, notice: true})
}

func (a *Adapter) enqueue(m outMsg) {
	select {
	case a.out <- m:
	default:
		a.log.Warn("outbox full, dropping a line", "target", m.target)
	}
}

func (a *Adapter) connection() *ircevent.Connection {
	ic := &ircevent.Connection{
		Server:        a.cfg.Server,
		Nick:          a.cfg.Nick,
		User:          a.cfg.User,
		RealName:      a.cfg.RealName,
		UseTLS:        a.cfg.TLS,
		QuitMessage:   "the realm sleeps",
		Timeout:       60 * time.Second,
		KeepAlive:     4 * time.Minute,
		ReconnectFreq: 30 * time.Second,
		RequestCaps:   []string{"message-tags", "server-time", "account-tag", "extended-join"},
		Log:           slog.NewLogLogger(a.log.Handler(), slog.LevelDebug),
	}
	if a.cfg.TLS {
		ic.TLSConfig = &tls.Config{
			ServerName:         hostOnly(a.cfg.Server),
			InsecureSkipVerify: a.cfg.InsecureSkipVerify, //nolint:gosec // opt-in for self-signed test nets
		}
	}
	if a.cfg.PasswordEnv != "" {
		ic.Password = a.getenv(a.cfg.PasswordEnv)
	}
	if a.cfg.SASLUser != "" {
		ic.SASLLogin = a.cfg.SASLUser
		ic.SASLPassword = a.getenv(a.cfg.SASLPasswordEnv)
	}
	return ic
}

// Run connects, joins the bound channels and reads until ctx ends. The
// connection reconnects on its own after a drop; Run returns an error only when
// it can't connect at all, and the server retries it with backoff.
func (a *Adapter) Run(ctx context.Context, hub adapter.Hub) error {
	ic := a.connection()
	a.mu.Lock()
	a.members = map[string]*member{}
	a.rejoins = map[string]time.Time{}
	a.joined = map[string]bool{}
	a.mu.Unlock()
	a.bind(ic, hub)

	if err := ic.Connect(); err != nil {
		return fmt.Errorf("connect %s: %w", a.cfg.Server, err)
	}
	loopDone := make(chan struct{})
	go func() {
		ic.Loop() // reconnects on its own until Quit
		close(loopDone)
	}()
	sendDone := make(chan struct{})
	go func() {
		a.sendLoop(ctx, ic)
		close(sendDone)
	}()

	var recheck []string // channels left to look at this time round
	again := time.NewTimer(recheckEvery)
	defer again.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-a.Pending():
			a.follow(ic, hub)
		case <-again.C:
			if len(recheck) == 0 {
				recheck = hub.Channels()
			}
			if len(recheck) > 0 {
				a.recheck(ic, hub, recheck[0])
				recheck = recheck[1:]
			}
			if len(recheck) > 0 {
				again.Reset(recheckGap)
			} else {
				again.Reset(recheckEvery)
			}
		}
	}
	ic.Quit()
	select {
	case <-loopDone:
	case <-time.After(5 * time.Second):
		a.log.Warn("IRC loop didn't stop after QUIT")
	}
	<-sendDone
	a.dropAll(hub)
	return nil
}

// follow joins the channels that have been bound and parts the ones that have
// been unbound. Trouble sending means we aren't connected, and connecting joins
// whatever's bound by then.
func (a *Adapter) follow(ic *ircevent.Connection, hub adapter.Hub) {
	for _, changed := range a.Take() {
		var err error
		if ch := bound(hub, changed); ch == "" {
			a.setIn(changed, false) // now, not when the server confirms: it may be bound again by then
			a.dropChannel(hub, changed)
			err = ic.Part(changed)
		} else if a.in(ch) {
			err = ic.SendRaw("NAMES " + ch) // already here, but its world is new to it
		} else {
			err = ic.Join(ch)
		}
		if err != nil {
			a.log.Info("channel change waits for the connection", "channel", changed, "err", err)
		}
	}
}

// recheck asks who's in channel, in case someone was missed the first time. If
// we aren't in it, because the server refused us, it tries again.
func (a *Adapter) recheck(ic *ircevent.Connection, hub adapter.Hub, channel string) {
	if bound(hub, channel) == "" {
		return
	}
	a.mu.Lock()
	in := a.joined[fold(channel)]
	coming := a.rejoins[fold(channel)].After(time.Now())
	a.mu.Unlock()
	var err error
	switch {
	case in:
		err = ic.SendRaw("NAMES " + channel)
	case !coming:
		err = ic.Join(channel)
	}
	if err != nil {
		a.log.Debug("not connected, so no second look", "channel", channel, "err", err)
	}
}

// bound is channel as it's bound, or "" if it isn't.
func bound(hub adapter.Hub, channel string) string {
	for _, ch := range hub.Channels() {
		if fold(ch) == fold(channel) {
			return ch
		}
	}
	return ""
}

func (a *Adapter) in(channel string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.joined[fold(channel)]
}

func (a *Adapter) setIn(channel string, in bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if in {
		a.joined[fold(channel)] = true
	} else {
		delete(a.joined, fold(channel))
	}
}

func (a *Adapter) bind(ic *ircevent.Connection, hub adapter.Hub) {
	ic.AddConnectCallback(func(ircmsg.Message) {
		a.log.Info("connected", "nick", ic.CurrentNick())
		if a.cfg.NickServPassEnv != "" {
			if pass := a.getenv(a.cfg.NickServPassEnv); pass != "" {
				if err := ic.Privmsg("NickServ", "IDENTIFY "+pass); err != nil {
					a.log.Warn("NickServ identify failed", "err", err)
				}
			}
		}
		for _, ch := range hub.Channels() {
			if err := ic.Join(ch); err != nil {
				a.log.Warn("join failed", "channel", ch, "err", err)
			}
		}
	})
	ic.AddDisconnectCallback(func(ircmsg.Message) {
		// Whoever we saw is unseen until NAMES after the reconnect re-seeds
		// them. A timeout stops progress without a penalty: they didn't leave.
		a.mu.Lock()
		a.joined = map[string]bool{}
		a.mu.Unlock()
		a.dropAll(hub)
	})
	ic.AddCallback("PRIVMSG", func(e ircmsg.Message) {
		if len(e.Params) < 2 || strings.EqualFold(e.Nick(), ic.CurrentNick()) {
			return
		}
		target := e.Params[0]
		private := !isChannel(target)
		channel := target
		if private {
			channel = e.Nick()
		}
		account := ""
		if ok, v := e.GetTag("account"); ok {
			account = v
		}
		if !private {
			// Speaking in a channel means being in it, even if we missed the
			// JOIN (a truncated NAMES, a race on connect). Track it so a later
			// QUIT reaches the right world.
			a.track(channel, e.Nick(), account)
		}
		ident, host := event.SplitUserHost(e.Source)
		hub.Deliver(chat.Message{
			Channel: channel,
			Nick:    e.Nick(),
			Text:    e.Params[1],
			Private: private,
			Self:    ic.CurrentNick(),
			Account: account,
			Ident:   ident,
			Host:    host,
		})
	})
	ic.AddCallback("JOIN", func(e ircmsg.Message) {
		if len(e.Params) < 1 {
			return
		}
		if strings.EqualFold(e.Nick(), ic.CurrentNick()) {
			// Our own join; NAMES follows with who's there. A late one, for a
			// channel that's been unbound since, is undone.
			a.setIn(e.Params[0], true)
			if bound(hub, e.Params[0]) == "" {
				a.setIn(e.Params[0], false)
				_ = ic.Part(e.Params[0])
			}
			return
		}
		a.join(hub, e.Params[0], e.Nick(), joinAccount(e))
	})
	ic.AddCallback("353", func(e ircmsg.Message) { // RPL_NAMREPLY
		if len(e.Params) < 4 {
			return
		}
		for _, raw := range strings.Fields(e.Params[3]) {
			if nick := stripPrefixes(raw); nick != "" && !strings.EqualFold(nick, ic.CurrentNick()) {
				a.join(hub, e.Params[2], nick, "")
			}
		}
	})
	ic.AddCallback("PART", func(e ircmsg.Message) {
		if len(e.Params) < 1 {
			return
		}
		if strings.EqualFold(e.Nick(), ic.CurrentNick()) {
			a.setIn(e.Params[0], false)
			a.dropChannel(hub, e.Params[0])
			return
		}
		a.leave(hub, e.Params[0], e.Nick(), presence.Part)
	})
	ic.AddCallback("KICK", func(e ircmsg.Message) {
		if len(e.Params) < 2 {
			return
		}
		channel, kicked := e.Params[0], e.Params[1]
		if strings.EqualFold(kicked, ic.CurrentNick()) {
			a.setIn(channel, false)
			a.dropChannel(hub, channel)
			a.maybeRejoin(ic, hub, channel)
			return
		}
		a.leave(hub, channel, kicked, presence.Kick)
	})
	ic.AddCallback("QUIT", func(e ircmsg.Message) { a.quit(hub, e.Nick()) })
	ic.AddCallback("NICK", func(e ircmsg.Message) {
		if len(e.Params) < 1 || strings.EqualFold(e.Params[0], ic.CurrentNick()) {
			return
		}
		a.rename(hub, e.Nick(), e.Params[0])
	})
}

// join records nick in channel and tells its world they're present.
func (a *Adapter) join(hub adapter.Hub, channel, nick, account string) {
	account = a.track(channel, nick, account)
	hub.Presence(channel).Present("", nick, account, channel)
}

// track records nick as a member of channel, and returns the account they're
// known by: this one, or if there's none this time, the last one seen.
func (a *Adapter) track(channel, nick, account string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.members[fold(nick)]
	if m == nil {
		m = &member{chans: map[string]string{}}
		a.members[fold(nick)] = m
	}
	m.nick = nick
	m.chans[fold(channel)] = channel
	if account != "" {
		m.account = account
	}
	return m.account
}

// leave records nick leaving channel and tells its world why.
func (a *Adapter) leave(hub adapter.Hub, channel, nick string, reason presence.AbsentReason) {
	a.mu.Lock()
	if m := a.members[fold(nick)]; m != nil {
		delete(m.chans, fold(channel))
		if len(m.chans) == 0 {
			delete(a.members, fold(nick))
		}
	}
	a.mu.Unlock()
	hub.Presence(channel).Absent("", nick, "", reason)
}

// quit tells each world nick was in that they quit — once per world, however
// many of its channels they shared.
func (a *Adapter) quit(hub adapter.Hub, nick string) {
	a.mu.Lock()
	m := a.members[fold(nick)]
	delete(a.members, fold(nick))
	a.mu.Unlock()
	if m == nil {
		return
	}
	for _, sink := range sinksFor(hub, m.chans) {
		sink.Absent("", nick, "", presence.Quit)
	}
}

func (a *Adapter) rename(hub adapter.Hub, oldNick, newNick string) {
	a.mu.Lock()
	if m, ok := a.members[fold(oldNick)]; ok {
		delete(a.members, fold(oldNick))
		m.nick = newNick
		a.members[fold(newNick)] = m
	}
	a.mu.Unlock()
	hub.Rename(oldNick, newNick)
}

// dropChannel forgets everyone in a channel we've left, without penalty.
func (a *Adapter) dropChannel(hub adapter.Hub, channel string) {
	var gone []string
	a.mu.Lock()
	for k, m := range a.members {
		if _, ok := m.chans[fold(channel)]; ok {
			delete(m.chans, fold(channel))
			gone = append(gone, m.nick)
			if len(m.chans) == 0 {
				delete(a.members, k)
			}
		}
	}
	a.mu.Unlock()
	sink := hub.Presence(channel)
	for _, nick := range gone {
		sink.Absent("", nick, "", presence.Timeout)
	}
}

// dropAll forgets everyone, without penalty: the connection went away.
func (a *Adapter) dropAll(hub adapter.Hub) {
	a.mu.Lock()
	members := a.members
	a.members = map[string]*member{}
	a.mu.Unlock()
	for _, m := range members {
		for _, sink := range sinksFor(hub, m.chans) {
			sink.Absent("", m.nick, "", presence.Timeout)
		}
	}
}

func (a *Adapter) maybeRejoin(ic *ircevent.Connection, hub adapter.Hub, channel string) {
	if bound(hub, channel) == "" {
		return
	}
	now := time.Now()
	at := now.Add(rejoinDelay)
	a.mu.Lock()
	last, ok := a.rejoins[fold(channel)]
	if ok && last.After(now) {
		a.mu.Unlock()
		return // there's one coming already
	}
	if ok && last.Add(rejoinCooldown).After(at) {
		at = last.Add(rejoinCooldown)
	}
	a.rejoins[fold(channel)] = at
	a.mu.Unlock()
	a.log.Info("kicked, rejoining shortly", "channel", channel, "in", at.Sub(now).Round(time.Second))
	time.AfterFunc(at.Sub(now), func() {
		if bound(hub, channel) == "" || a.in(channel) {
			return
		}
		if err := ic.Join(channel); err != nil {
			a.log.Warn("rejoin failed", "channel", channel, "err", err)
		}
	})
}

// sinksFor returns the distinct presence sinks behind a set of channels, so a
// world with two of them hears about a quit once.
func sinksFor(hub adapter.Hub, chans map[string]string) []presence.Sink {
	var out []presence.Sink
	seen := map[presence.Sink]bool{}
	for _, ch := range chans {
		s := hub.Presence(ch)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// sendLoop drains the outbox, pacing lines through the rate limiter.
func (a *Adapter) sendLoop(ctx context.Context, ic *ircevent.Connection) {
	lim := pace.New(a.cfg.Rate.Burst, a.cfg.Rate.PerSecond, time.Now)
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-a.out:
			room := ic.MaxMessageLength(m.target)
			if m.action {
				room -= len("\x01ACTION \x01")
			}
			for _, text := range wrap(m.text, room) {
				if !lim.Wait(ctx) {
					return
				}
				var err error
				switch {
				case m.notice:
					err = ic.Notice(m.target, text)
				case m.action:
					err = ic.Action(m.target, text)
				default:
					err = ic.Privmsg(m.target, text)
				}
				if err != nil {
					a.log.Warn("send failed", "target", m.target, "err", err)
				}
			}
		}
	}
}

// wrap breaks text into lines of up to room bytes, at spaces where it can. IRC
// refuses anything longer. Past maxLines the rest is cut off.
func wrap(text string, room int) []string {
	room = max(room, 50) // a silly nick or host; the server can cut it
	text = strings.TrimRight(text, " ")
	var out []string
	for len(text) > room {
		last := len(out) == maxLines-1
		limit := room
		if last {
			limit -= len("…")
		}
		// Never inside a letter. In text that isn't UTF-8 there may be no start
		// of one to find, so look no further back than a letter is long.
		for back := 1; back < utf8.UTFMax && !utf8.RuneStart(text[limit]); back++ {
			limit--
		}
		if last {
			return append(out, text[:limit]+"…")
		}
		cut := limit
		if i := strings.LastIndexByte(text[:limit+1], ' '); i > 0 {
			cut = i
		}
		out = append(out, text[:cut])
		text = strings.TrimLeft(text[cut:], " ")
	}
	return append(out, text)
}

// fold lower-cases a nick or channel for matching. IRC's rfc1459 casemapping
// also folds []\ to {}|, so do that too.
func fold(s string) string {
	return strings.NewReplacer("[", "{", "]", "}", "\\", "|").Replace(strings.ToLower(s))
}

// stripPrefixes removes membership sigils (@&~+%) from a NAMES entry.
func stripPrefixes(raw string) string {
	return strings.TrimLeft(raw, "@&~+%")
}

// joinAccount reads the joiner's services account from the account tag, or
// from extended-join's second parameter ("*" means not logged in).
func joinAccount(e ircmsg.Message) string {
	if ok, a := e.GetTag("account"); ok && a != "" && a != "*" {
		return a
	}
	if len(e.Params) >= 2 && e.Params[1] != "*" {
		return e.Params[1]
	}
	return ""
}

// isChannel reports whether a PRIVMSG target is a channel rather than a nick.
func isChannel(target string) bool {
	return target != "" && strings.ContainsRune("#&+!", rune(target[0]))
}

// hostOnly strips a trailing :port for TLS SNI.
func hostOnly(server string) string {
	if i := strings.LastIndex(server, ":"); i > 0 {
		return server[:i]
	}
	return server
}
