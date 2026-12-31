package server

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

const (
	defaultRestartBase = time.Second
	defaultRestartMax  = time.Minute
	// An adapter that stayed up this long before failing starts its backoff
	// over, so a connection that drops once a day doesn't wait a minute.
	stableAfter = time.Minute
)

// route finds the world a line from network belongs to: by channel, or for a
// private message, the network's first bound world. nil means drop it.
func (s *Server) route(network string, msg chat.Message) *World {
	t := s.topo.Load()
	if msg.Private {
		return t.firstWorld[network]
	}
	if b := t.bindings[bindingKey(network, msg.Channel)]; b != nil {
		return b.w
	}
	return nil
}

// hub is one adapter's view of the server.
type hub struct {
	s    *Server
	name string
	log  *slog.Logger
}

// binding is who plays in channel right now, or nil.
func (h *hub) binding(channel string) *binding {
	return h.s.topo.Load().bindings[bindingKey(h.name, channel)]
}

func (h *hub) Deliver(msg chat.Message) {
	msg.Network = h.name
	in := false
	if msg.Private {
		if w := h.s.route(h.name, msg); w != nil {
			in = w.calls.do(func() { w.deliver(msg) })
		}
	} else if b := h.binding(msg.Channel); b != nil {
		if b.pageOnly.Load() {
			return
		}
		in = b.calls.do(func() { b.w.deliver(msg) })
	}
	if !in {
		h.log.Debug("line from an unbound channel dropped", "channel", msg.Channel, "nick", msg.Nick)
	}
}

func (h *hub) StreamEvent(ev game.StreamEvent) {
	ev.Network = h.name
	b := h.binding(ev.Channel)
	if b == nil || !b.calls.do(func() { b.w.Game.StreamEvent(ev) }) {
		h.log.Debug("stream event from an unbound channel dropped", "channel", ev.Channel, "kind", ev.Kind)
	}
}

func (h *hub) Presence(channel string) presence.Sink {
	b := h.binding(channel)
	if b == nil {
		return nopSink{}
	}
	w := b.w
	list := w.listSink(b.key)
	if !w.fixed && w.activity != nil {
		list = leavingSink{Sink: list, a: w.activity, channel: b.channel}
	}
	var sink presence.Sink = networkSink{sink: list, network: h.name}
	if w.watch != nil && w.watch.needsChatters(h.name) {
		sink = chattersSink{Sink: sink, w: w.watch, key: b.key}
	}
	if !w.fixed {
		sink = boundSink{sink: sink, b: b}
	}
	return sink
}

func (h *hub) Live(channel string, live bool) {
	b := h.binding(channel)
	if b == nil {
		return
	}
	b.calls.do(func() {
		changed := b.onAir.Swap(live) != live
		if b.w.watch != nil {
			changed = b.w.watch.setLive(b.key, live)
		}
		if changed {
			h.log.Info("stream status changed", "world", b.w.ID, "channel", channel, "live", live)
			if live {
				h.s.goingLive(slices.DeleteFunc(slices.Clone(b.w.channels()), func(c worldChannel) bool {
					return c.key == b.key || !b.w.fixed && c.stream() != b.stream()
				}))
			}
		}
	})
}

// goingLive tells the adapters that want to know that these channels are, or soon
// will be, on air. Someone who's live in one place often is in the others. It
// returns how many channels are being looked at.
func (s *Server) goingLive(cs []worldChannel) (n int) {
	for _, c := range cs {
		for _, na := range s.adapters {
			if w, ok := na.a.(adapter.Waker); ok && na.name == c.network {
				w.GoingLive(c.channel)
				n++
			}
		}
	}
	return n
}

func (h *hub) Rename(oldNick, newNick string) {
	ev := event.Event{Kind: event.Nick, Network: h.name, Nick: oldNick, Text: newNick}
	for _, w := range h.s.topo.Load().networkWorlds[h.name] {
		w.calls.do(func() {
			w.Game.OnNick(ev)
			if w.present != nil {
				w.present.Rename(h.name, oldNick, newNick, chatSource)
			}
			if !w.fixed && w.activity != nil {
				w.activity.Left(h.name, oldNick, "", "") // nobody goes by that now
			}
		})
	}
}

func (h *hub) Channels() []string { return slices.Clone(h.s.topo.Load().channels[h.name]) }

func (h *hub) PageOnly(channel string) bool {
	b := h.binding(channel)
	return b != nil && b.pageOnly.Load()
}

// boundSink stops passing presence on once its channel is unbound. An adapter
// can hold a sink for as long as it reads a channel.
type boundSink struct {
	sink presence.Sink
	b    *binding
}

func (s boundSink) Present(network, nick, account, channel string) {
	s.b.calls.do(func() { s.sink.Present(network, nick, account, channel) })
}

func (s boundSink) Absent(network, nick, account string, reason presence.AbsentReason) {
	s.b.calls.do(func() { s.sink.Absent(network, nick, account, reason) })
}

// networkSink stamps the adapter's name as the network on presence calls.
type networkSink struct {
	sink    presence.Sink
	network string
}

func (n networkSink) Present(_, nick, account, channel string) {
	n.sink.Present(n.network, nick, account, channel)
}

func (n networkSink) Absent(_, nick, account string, reason presence.AbsentReason) {
	n.sink.Absent(n.network, nick, account, reason)
}

// nopSink is the presence sink for a channel no world plays in.
type nopSink struct{}

func (nopSink) Present(_, _, _, _ string)                      {}
func (nopSink) Absent(_, _, _ string, _ presence.AbsentReason) {}

// router sends each reply out through the adapter named by its network.
type router struct {
	adapters map[string]adapter.Adapter
	fallback Sender
}

func (r *router) to(network string) Sender {
	if a := r.adapters[network]; a != nil {
		return a
	}
	return r.fallback
}

func (r *router) Say(network, target, text string)    { r.to(network).Say(network, target, text) }
func (r *router) Action(network, target, text string) { r.to(network).Action(network, target, text) }

// Notice uses the adapter's notices where it has them, and Say otherwise.
func (r *router) Notice(network, target, text string) {
	out := r.to(network)
	if n, ok := out.(chat.Noticer); ok {
		n.Notice(network, target, text)
		return
	}
	out.Say(network, target, text)
}

var _ chat.Noticer = (*router)(nil)

// boundSender speaks for a world whose channels can change. Whatever the game
// has to say in a channel it has left, or never had, goes nowhere. Nor does anything
// for one that's page-only.
type boundSender struct {
	s *Server
	w *World
}

func (b boundSender) in(network, channel string) bool {
	at := b.s.topo.Load().bindings[bindingKey(network, channel)]
	return at != nil && at.w == b.w && !at.pageOnly.Load()
}

func (b boundSender) Say(network, channel, text string) {
	if b.in(network, channel) {
		b.s.out.Say(network, channel, text)
	}
}

func (b boundSender) Action(network, channel, text string) {
	if b.in(network, channel) {
		b.s.out.Action(network, channel, text)
	}
}

// Notice goes to a person, not a channel.
func (b boundSender) Notice(network, nick, text string) { b.s.out.Notice(network, nick, text) }

var _ chat.Noticer = boundSender{}

// supervise runs one adapter until ctx ends, restarting it with backoff when it
// fails or panics, and at once when it's asked for a fresh run. A nil return
// means the adapter is finished.
func (s *Server) supervise(ctx context.Context, na namedAdapter) {
	log := s.log.With("adapter", na.name)
	h := &hub{s: s, name: na.name, log: log}
	delay := s.restartBase
	for {
		select {
		case <-na.restart: // this run will see whatever that was about
		default:
		}
		start := time.Now()
		asked, err := runUntilAsked(ctx, na, h)
		if ctx.Err() != nil {
			return
		}
		if asked {
			log.Info("adapter restarting: its channels or its bot account changed")
			continue
		}
		if err == nil {
			log.Info("adapter finished")
			return
		}
		if time.Since(start) >= stableAfter {
			delay = s.restartBase
		}
		log.Warn("adapter failed; restarting", "err", err, "in", delay)
		select {
		case <-ctx.Done():
			return
		case <-na.restart: // what it was missing may be here now
			delay = s.restartBase
			continue
		case <-time.After(delay):
		}
		delay = nextBackoff(delay, s.restartMax)
	}
}

// runUntilAsked runs the adapter until it ends or someone asks for a restart,
// and says whether that was why.
func runUntilAsked(ctx context.Context, na namedAdapter, h adapter.Hub) (asked bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runOnce(ctx, na.a, h) }()
	select {
	case err := <-done:
		return false, err
	case <-na.restart:
		cancel()
		return true, <-done
	}
}

// runOnce runs the adapter, turning a panic into an error so one broken
// adapter can't take the server down.
func runOnce(ctx context.Context, a adapter.Adapter, h adapter.Hub) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return a.Run(ctx, h)
}

func nextBackoff(d, limit time.Duration) time.Duration {
	return min(d*2, limit)
}

// adapterMemory is one adapter's corner of the store.
type adapterMemory struct {
	s      store.Store
	prefix string
}

func (m adapterMemory) GetStr(ctx context.Context, key string) (string, error) {
	return m.s.GetStr(ctx, m.prefix+key)
}

func (m adapterMemory) SetStr(ctx context.Context, key, value string) error {
	return m.s.SetStr(ctx, m.prefix+key, value)
}
