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
	if msg.Private {
		return s.firstWorld[network]
	}
	return s.bindings[bindingKey(network, msg.Channel)]
}

// hub is one adapter's view of the server.
type hub struct {
	s    *Server
	name string
	log  *slog.Logger
}

func (h *hub) Deliver(msg chat.Message) {
	msg.Network = h.name
	w := h.s.route(h.name, msg)
	if w == nil {
		h.log.Debug("line from an unbound channel dropped", "channel", msg.Channel, "nick", msg.Nick)
		return
	}
	h.s.deliverTo(w, msg)
}

func (h *hub) StreamEvent(ev game.StreamEvent) {
	ev.Network = h.name
	w := h.s.bindings[bindingKey(h.name, ev.Channel)]
	if w == nil {
		h.log.Debug("stream event from an unbound channel dropped", "channel", ev.Channel, "kind", ev.Kind)
		return
	}
	w.Game.StreamEvent(ev)
}

func (h *hub) Presence(channel string) presence.Sink {
	w := h.s.bindings[bindingKey(h.name, channel)]
	if w == nil {
		return nopSink{}
	}
	sink := networkSink{sink: w.listSink(bindingKey(h.name, channel)), network: h.name}
	if w.watch != nil && w.watch.needsChatters(h.name) {
		return chattersSink{Sink: sink, w: w.watch, key: bindingKey(h.name, channel)}
	}
	return sink
}

func (h *hub) Live(channel string, live bool) {
	key := bindingKey(h.name, channel)
	w := h.s.bindings[key]
	if w == nil || w.watch == nil {
		return
	}
	if w.watch.setLive(key, live) {
		h.log.Info("stream status changed", "world", w.ID, "channel", channel, "live", live)
	}
}

func (h *hub) Rename(oldNick, newNick string) {
	ev := event.Event{Kind: event.Nick, Network: h.name, Nick: oldNick, Text: newNick}
	for _, w := range h.s.networkWorlds[h.name] {
		w.Game.OnNick(ev)
		if w.present != nil {
			w.present.Rename(h.name, oldNick, newNick, chatSource)
		}
	}
}

func (h *hub) Channels() []string { return slices.Clone(h.s.channels[h.name]) }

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

// supervise runs one adapter until ctx ends, restarting it with backoff when it
// fails or panics. A nil return means the adapter is finished.
func (s *Server) supervise(ctx context.Context, name string, a adapter.Adapter) {
	log := s.log.With("adapter", name)
	h := &hub{s: s, name: name, log: log}
	delay := s.restartBase
	for {
		start := time.Now()
		err := runOnce(ctx, a, h)
		if ctx.Err() != nil {
			return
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
		case <-time.After(delay):
		}
		delay = nextBackoff(delay, s.restartMax)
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
