// Package presence decides who is "here" in a world right now. A Source watches
// some signal — channel membership, chat activity, later a watch-page heartbeat
// — and tells a Sink when an identity becomes present or absent. The game is the
// Sink and doesn't care which signal it came from.
//
// One Sink is one world: wire each world's sources to that world's game.
package presence

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
)

// AbsentReason says why an identity stopped being present. Rulesets price them
// differently: classic penalizes part, quit and kick, and nothing penalizes a
// timeout.
type AbsentReason int

const (
	Part    AbsentReason = iota // left the channel
	Quit                        // disconnected from the network
	Kick                        // removed by someone else
	Timeout                     // went quiet or away without doing anything penalty-worthy
)

// String renders the reason for logs and tests.
func (r AbsentReason) String() string {
	switch r {
	case Part:
		return "part"
	case Quit:
		return "quit"
	case Kick:
		return "kick"
	case Timeout:
		return "timeout"
	default:
		return "unknown"
	}
}

// Sink receives presence changes for one world.
type Sink interface {
	// Present says (network, nick) is here now. account is the verified
	// account when known; channel is where they were seen.
	Present(network, nick, account, channel string)
	// Absent says they're gone, and why. account is as in Present: a source that
	// can't know it passes "", which is fine wherever nicks are unique.
	Absent(network, nick, account string, reason AbsentReason)
}

// SharedNicks reports whether two people on a network can go by the same nick,
// like Discord members with the same server nickname. They're told apart by
// account there. Everywhere else a nick is one person, and it has to be the
// nick: IRC doesn't always say which account is behind it. nil means no
// network shares.
type SharedNicks func(network string) bool

// Key identifies a person: the same for everything they do, and nobody else's.
func (s SharedNicks) Key(network, nick, account string) string {
	who := strings.ToLower(nick)
	if account != "" && s != nil && s(network) {
		who = "\x00" + account // no nick has a NUL, so none can pass for an account
	}
	return strings.ToLower(network) + "|" + who
}

// Source feeds a Sink until ctx is cancelled. Run returns nil on cancel.
type Source interface {
	Run(ctx context.Context, sink Sink) error
}

// sinkSlot holds the currently attached Sink, or nothing.
type sinkSlot struct{ v atomic.Pointer[Sink] }

func (s *sinkSlot) get() Sink {
	if p := s.v.Load(); p != nil {
		return *p
	}
	return nil
}

// attach sets sink and returns a func that clears it, but only if it's still
// the one attached.
func (s *sinkSlot) attach(sink Sink) (detach func()) {
	p := &sink
	s.v.Store(p)
	return func() { s.v.CompareAndSwap(p, nil) }
}

// Channel is today's IRC behavior: being in the channel is being present. It
// turns the dispatcher's Join, Present, Part, Quit and Kick events into Sink
// calls. Nick changes aren't presence and stay with the chat layer.
type Channel struct{ slot sinkSlot }

// NewChannel subscribes to d. Events are dropped until a Sink is attached.
func NewChannel(d *event.Dispatcher) *Channel {
	c := &Channel{}
	for _, k := range []event.Kind{event.Join, event.Present, event.Part, event.Quit, event.Kick} {
		d.On(k, c.handle)
	}
	return c
}

func (c *Channel) handle(ev event.Event) {
	sink := c.slot.get()
	if sink == nil {
		return
	}
	switch ev.Kind {
	case event.Join, event.Present:
		sink.Present(ev.Network, ev.Nick, ev.Account, ev.Channel)
	case event.Part:
		sink.Absent(ev.Network, ev.Nick, ev.Account, Part)
	case event.Quit:
		sink.Absent(ev.Network, ev.Nick, ev.Account, Quit)
	case event.Kick:
		sink.Absent(ev.Network, ev.Nick, ev.Account, Kick)
	}
}

// Attach delivers events to sink until the returned detach is called. Events
// are delivered synchronously on the emitter's goroutine.
func (c *Channel) Attach(sink Sink) (detach func()) { return c.slot.attach(sink) }

// Run attaches sink and blocks until ctx is cancelled.
func (c *Channel) Run(ctx context.Context, sink Sink) error {
	detach := c.Attach(sink)
	defer detach()
	<-ctx.Done()
	return nil
}

// Activity treats talking as being present: anyone who spoke within the window
// is here, and they go absent with reason Timeout after a window of silence.
// Feed it every channel message with Observe.
type Activity struct {
	Shared SharedNicks // set it before the first Observe

	// Follow reports someone present again when they speak in another channel,
	// so news about them goes where they are now. Set it before the first
	// Observe, in a world where it matters whose channel that is.
	Follow bool

	window     time.Duration
	now        func() time.Time
	sweepEvery time.Duration

	slot sinkSlot
	mu   sync.Mutex
	seen map[string]*speaker
}

type speaker struct {
	network, nick, account, channel string
	last                            time.Time
}

// NewActivity returns a chat-activity source with the given window. now is the
// clock (time.Now in production, a fake in tests).
func NewActivity(window time.Duration, now func() time.Time) *Activity {
	every := window / 10
	if every < time.Second {
		every = time.Second
	}
	return &Activity{window: window, now: now, sweepEvery: every, seen: map[string]*speaker{}}
}

// Observe records a channel message. A speaker who wasn't present becomes
// present; one who was has their window reset, and is reported present again if
// they go by another nick now. Private and empty messages
// don't count.
func (a *Activity) Observe(msg chat.Message) {
	if msg.Private || msg.Text == "" {
		return
	}
	key := a.Shared.Key(msg.Network, msg.Nick, msg.Account)
	a.mu.Lock()
	sp, ok := a.seen[key]
	if ok {
		sp.last = a.now()
	}
	moved := ok && a.Follow && !strings.EqualFold(sp.channel, msg.Channel)
	if ok && !moved && strings.EqualFold(sp.nick, msg.Nick) {
		a.mu.Unlock()
		return
	}
	sink := a.slot.get()
	if sink == nil {
		a.mu.Unlock()
		return
	}
	a.seen[key] = &speaker{network: msg.Network, nick: msg.Nick, account: msg.Account, channel: msg.Channel, last: a.now()}
	a.mu.Unlock()
	sink.Present(msg.Network, msg.Nick, msg.Account, msg.Channel)
}

// Sweep marks absent everyone whose last message is a full window old.
func (a *Activity) Sweep() {
	sink := a.slot.get()
	if sink == nil {
		return
	}
	now := a.now()
	a.expire(sink, func(sp *speaker) bool { return now.Sub(sp.last) >= a.window })
}

// Forget marks absent everyone last heard from in one channel, for when a world
// leaves it.
func (a *Activity) Forget(network, channel string) {
	a.expire(a.slot.get(), func(sp *speaker) bool {
		return sp.network == network && strings.EqualFold(sp.channel, channel)
	})
}

// expire marks absent every speaker over picks. sink may be nil.
func (a *Activity) expire(sink Sink, over func(*speaker) bool) {
	var gone []*speaker
	a.mu.Lock()
	for k, sp := range a.seen {
		if over(sp) {
			gone = append(gone, sp)
			delete(a.seen, k)
		}
	}
	a.mu.Unlock()
	if sink == nil {
		return
	}
	for _, sp := range gone {
		sink.Absent(sp.network, sp.nick, sp.account, Timeout)
	}
}

// Attach delivers presence changes to sink until the returned detach is
// called. Call Sweep yourself, or use Run.
func (a *Activity) Attach(sink Sink) (detach func()) { return a.slot.attach(sink) }

func (a *Activity) attached() bool { return a.slot.get() != nil }

// Run attaches sink and sweeps on a ticker until ctx is cancelled.
func (a *Activity) Run(ctx context.Context, sink Sink) error {
	detach := a.Attach(sink)
	defer detach()
	t := time.NewTicker(a.sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			a.Sweep()
		}
	}
}

var (
	_ Source = (*Channel)(nil)
	_ Source = (*Activity)(nil)
)
