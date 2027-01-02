package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/store"
)

// What can be wrong with a change to the worlds. Match them with errors.Is.
var (
	ErrConfigWorld  = errors.New("that world is set in the config file and can't be changed while the server runs")
	ErrWorldExists  = errors.New("there's already a world with that id")
	ErrNoWorld      = errors.New("no such world")
	ErrChannelTaken = errors.New("that channel already plays in a world")
	ErrNotBound     = errors.New("that channel isn't in that world")
	ErrBadWorld     = errors.New("invalid world")
)

// WorldSpec is a world added while the server runs. It's kept in the store and
// comes back after a restart. Zero durations take the game's defaults.
type WorldSpec struct {
	ID            string        `json:"id"`                // 1-32 of [a-z0-9-], different from every other world's
	Ruleset       string        `json:"ruleset"`           // "stream" or "classic"; empty is stream
	Interval      time.Duration `json:"interval,omitzero"` // how often the game ticks
	BaseTTL       time.Duration `json:"base_ttl,omitzero"` // time from level 0 to 1
	QuestInterval time.Duration `json:"quest_interval,omitzero"`
	QuestDuration time.Duration `json:"quest_duration,omitzero"`
	AlwaysLive    bool          `json:"always_live,omitzero"` // count open tabs with nothing on air
	Strict        bool          `json:"strict,omitzero"`      // Twitch viewers need an open tab and a spot in chat
	Owner         string        `json:"owner,omitzero"`       // the account running it. The server only remembers it
	Channels      []ChannelSpec `json:"channels,omitempty"`   // it can start with none
	// Founder is the platform identity ("twitch|1234") the world was made for.
	// Whoever holds it runs the world, so Owner isn't needed as well.
	Founder string `json:"founder,omitzero"`
	// Tokens are for NewStreamToken to add.
	Tokens []StreamToken `json:"tokens,omitempty"`
}

// ChannelSpec is one channel in a world added while the server runs.
type ChannelSpec struct {
	Network string `json:"network"` // the adapter's name
	Channel string `json:"channel"`
	// Owner is the account whose channel it is. Channels with the same owner
	// are one stream: what happens on one can reward viewers of another. A
	// channel with no owner is a stream of its own.
	Owner string `json:"owner,omitzero"`
	// ID is the platform's own ID for the channel's owner, if they've proved it's
	// theirs: a Twitch or Kick user ID, or a YouTube channel ID. A channel with one
	// belongs to whichever account holds that identity right now, whatever Owner
	// says.
	ID    string `json:"id,omitzero"`
	Title string `json:"title,omitzero"` // what people call the channel
	// Listed is whether whoever's it is wants to be on the list of who's live.
	Listed bool `json:"listed,omitzero"`
	// PageOnly keeps the bot out of the chat: the game neither reads it nor talks in it.
	PageOnly bool `json:"page_only,omitzero"`
}

// WorldInfo describes a running world.
type WorldInfo struct {
	ID         string
	Ruleset    string
	Owner      string // empty for the config's worlds
	Founder    string // see WorldSpec
	FromConfig bool   // set in the config file, so its settings can't be changed here
	Open       bool   // streamers' channels can come and go
	AlwaysLive bool
	Strict     bool
	Channels   []ChannelInfo // in the order they were bound
}

// ChannelInfo describes a channel a world plays in.
type ChannelInfo struct {
	World, Network, Channel string
	ID, Title               string // see ChannelSpec
	Owner                   string // empty when nobody said, as in the config's worlds
	FromConfig              bool
	Listed, PageOnly        bool // see ChannelSpec
}

const (
	worldsKey     = "server:worlds" // global: outside every world's prefix
	worldsVersion = 1
	maxChannel    = 200 // longest channel name taken at runtime
	saveTimeout   = 10 * time.Second
)

// drainTimeout is how long a change waits for calls already inside a world.
var drainTimeout = 15 * time.Second

// savedWorlds is what's stored under worldsKey.
type savedWorlds struct {
	Version int         `json:"version"`
	Worlds  []WorldSpec `json:"worlds"`
	Past    []string    `json:"past,omitempty"` // removed worlds, whose heroes are still there
	// Founders is who the removed worlds were made for, by ID, where anyone.
	Founders map[string]string `json:"founders,omitempty"`
}

// AddWorld starts a world and keeps it in the store. If its heroes are still
// there from last time, it picks up where it left off. When it returns an
// error, nothing was added. A world made for someone only picks up their own old
// heroes: an ID with anyone else's behind it counts as taken.
//
// Like every change here, it waits its turn behind other changes until ctx
// ends. Don't call one from inside a world (its game, or its /w/ pages): the
// change would wait for the call that made it.
func (s *Server) AddWorld(ctx context.Context, spec WorldSpec) error {
	spec = spec.clone()
	if spec.Ruleset == "" {
		spec.Ruleset = "stream"
	}
	if err := spec.validate(); err != nil {
		return err
	}
	err := s.inTurn(ctx, func() error {
		t := s.topo.Load()
		if w := t.byID[spec.ID]; w != nil {
			return fmt.Errorf("world %s: %w", spec.ID, ErrWorldExists)
		}
		if err := s.checkHeirs(ctx, spec); err != nil {
			return err
		}
		if err := s.checkChannels(t, spec.ID, spec.Channels); err != nil {
			return err
		}
		if err := s.waitGone(ctx, spec.ID); err != nil {
			return err
		}
		w, err := s.newWorld(spec.config(), false, nil)
		if err != nil {
			return err
		}
		w.owner, w.founder = spec.Owner, spec.Founder
		w.setTokens(spec.Tokens)
		next := forget(s.stored, spec.Channels)
		next = slices.DeleteFunc(next, func(o WorldSpec) bool { return o.ID == spec.ID }) // one we'd skipped
		if err := s.saveWorlds(ctx, append(next, spec)); err != nil {
			return err
		}
		s.watchTabs(w)
		s.publish(t.with(w, s.bind(w, spec.Channels)), w)
		s.retireMerged(w)
		s.log.Info("world added", "world", w.ID, "ruleset", spec.Ruleset, "channels", len(spec.Channels))
		return nil
	})
	if err != nil {
		return err
	}
	s.nudge(spec.Channels...)
	return nil
}

// RemoveWorld stops a world: its ticks, its presence, its open event streams.
// Its heroes stay in the store, so adding it back finds them. Grants for its
// channels stay too; see DeleteChannelGrant.
func (s *Server) RemoveWorld(ctx context.Context, id string) error {
	var left []ChannelSpec
	err := s.inTurn(ctx, func() error {
		t := s.topo.Load()
		w := t.byID[id]
		if w != nil && w.fixed && w.open { // what's stored is who has joined it
			return fmt.Errorf("world %s: %w", id, ErrConfigWorld)
		}
		next := slices.DeleteFunc(slices.Clone(s.stored), func(o WorldSpec) bool { return o.ID == id })
		if len(next) == len(s.stored) {
			if w != nil {
				return fmt.Errorf("world %s: %w", id, ErrConfigWorld)
			}
			return fmt.Errorf("world %s: %w", id, ErrNoWorld)
		}
		if w != nil && w.fixed {
			w = nil // the stored one was skipped at start, because the config has its ID
		}
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		if w == nil {
			return nil // stored, but skipped at start: there's nothing to stop
		}
		s.publish(t.without(w), nil)
		for _, b := range t.bound[w] {
			left = append(left, ChannelSpec{Network: b.network, Channel: b.channel})
		}
		s.stopWorld(w, t.bound[w])
		s.log.Info("world removed", "world", id)
		return nil
	})
	if err != nil {
		return err
	}
	s.nudge(left...)
	return nil
}

// Bind adds a channel to a world that's already running. The adapter joins it
// without dropping its other channels, where it can.
func (s *Server) Bind(ctx context.Context, world string, c ChannelSpec) error {
	err := s.inTurn(ctx, func() error {
		t := s.topo.Load()
		w, err := t.changeable(world)
		if err != nil {
			return err
		}
		if err := s.checkChannels(t, world, []ChannelSpec{c}); err != nil {
			return err
		}
		next := forget(s.stored, []ChannelSpec{c})
		for i := range next {
			if next[i].ID == world {
				next[i].Channels = append(next[i].Channels, c)
			}
		}
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		s.publish(t.with(w, append(slices.Clone(t.bound[w]), s.bind(w, []ChannelSpec{c})...)), nil)
		s.log.Info("channel bound", "world", world, "network", c.Network, "channel", c.Channel)
		return nil
	})
	if err != nil {
		return err
	}
	s.nudge(c)
	return nil
}

// MoveChannel makes c play in world, whichever world added at runtime it's in now,
// if any. was is more channels to unbind in the same step: the name c had before
// its streamer renamed it, say. It all happens or none of it does. A channel the
// config has bound can't be moved.
func (s *Server) MoveChannel(ctx context.Context, world string, c ChannelSpec, was ...ChannelSpec) error {
	out := append([]ChannelSpec{c}, was...)
	err := s.inTurn(ctx, func() error {
		t := s.topo.Load()
		w, err := t.changeable(world)
		if err != nil {
			return err
		}
		if err := s.checkChannel(c); err != nil {
			return err
		}
		var left []*binding
		for _, o := range out {
			b := t.bindings[bindingKey(o.Network, o.Channel)]
			if b == nil || slices.Contains(left, b) {
				continue
			}
			if b.fixed {
				return fmt.Errorf("%s %s: %w", o.Network, o.Channel, ErrConfigWorld)
			}
			left = append(left, b)
		}
		next := forget(s.stored, out)
		for i := range next {
			if next[i].ID == world {
				next[i].Channels = append(next[i].Channels, c)
			}
		}
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		for _, b := range left {
			t = t.with(b.w, slices.DeleteFunc(slices.Clone(t.bound[b.w]), func(o *binding) bool { return o == b }))
		}
		moved := s.bind(w, []ChannelSpec{c})
		for _, b := range left { // nobody's going to say again that it's live
			if b.key == moved[0].key {
				moved[0].onAir.Store(b.onAir.Load())
			}
		}
		s.publish(t.with(w, append(slices.Clone(t.bound[w]), moved...)), nil)
		for _, b := range left {
			s.drain("channel "+b.network+" "+b.channel, b.calls.refuse())
			b.w.leaveChannel(b)
		}
		if w.watch != nil && moved[0].onAir.Load() {
			w.watch.setLive(moved[0].key, true)
			w.recount()
		}
		s.log.Info("channel moved", "world", world, "network", c.Network, "channel", c.Channel, "left", len(left))
		return nil
	})
	if err != nil {
		return err
	}
	s.nudge(out...)
	return nil
}

// SetWorldRules changes what can be changed about a world without starting it
// over. Everyone playing stays, except that turning strict on sends those offline
// who don't have the game open.
func (s *Server) SetWorldRules(ctx context.Context, id string, alwaysLive, strict bool) error {
	var redo []ChannelSpec // channels to start over: strict wants to know who's in chat
	err := s.inTurn(ctx, func() error {
		w, err := s.topo.Load().changeable(id)
		if err != nil {
			return err
		}
		if w.fixed {
			return fmt.Errorf("world %s: %w", id, ErrConfigWorld)
		}
		next := forget(s.stored, nil)
		i := slices.IndexFunc(next, func(o WorldSpec) bool { return o.ID == id })
		next[i].AlwaysLive, next[i].Strict = alwaysLive, strict
		if err := next[i].validate(); err != nil {
			return err
		}
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		if w.watch == nil {
			return nil
		}
		if w.watch.always.Swap(alwaysLive) != alwaysLive {
			w.recount()
		}
		if w.watch.strict.Swap(strict) == strict {
			return nil
		}
		w.watch.forgetChatters() // nobody keeps the list up to date without strict
		for _, c := range w.channels() {
			if c.platform == "twitch" {
				redo = append(redo, ChannelSpec{Network: c.network, Channel: c.channel})
			}
		}
		w.Game.DropChat()
		return nil
	})
	if err != nil {
		return err
	}
	s.nudge(redo...)
	return nil
}

// SetListed changes whether a channel is on the list of who's live.
func (s *Server) SetListed(ctx context.Context, network, channel string, listed bool) error {
	return s.setChannel(ctx, network, channel, func(c *ChannelSpec) { c.Listed = listed }, func(b *binding) { b.listed.Store(listed) })
}

// SetPageOnly takes the bot out of a channel's chat, or puts it back. Everyone playing
// stays.
func (s *Server) SetPageOnly(ctx context.Context, network, channel string, pageOnly bool) error {
	changed := false
	err := s.setChannel(ctx, network, channel, func(c *ChannelSpec) { c.PageOnly = pageOnly }, func(b *binding) { changed = b.pageOnly.Swap(pageOnly) != pageOnly })
	if err == nil && changed { // a nudge costs the streamer a moment's subs and cheers
		s.nudge(ChannelSpec{Network: network, Channel: channel})
	}
	return err
}

// setChannel changes something about a channel where it's stored, then where it plays.
func (s *Server) setChannel(ctx context.Context, network, channel string, stored func(*ChannelSpec), bound func(*binding)) error {
	c := ChannelSpec{Network: network, Channel: channel}
	return s.inTurn(ctx, func() error {
		b := s.topo.Load().bindings[bindingKey(network, channel)]
		if b == nil || b.fixed {
			return fmt.Errorf("%s %s: %w", network, channel, ErrConfigWorld)
		}
		next := forget(s.stored, nil)
		for i := range next {
			for j := range next[i].Channels {
				if next[i].Channels[j].same(c) {
					stored(&next[i].Channels[j])
				}
			}
		}
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		bound(b)
		return nil
	})
}

// Unbind takes a channel out of a world. Whoever was only here through that
// channel goes offline at no cost; their heroes stay, and so does the
// channel's grant (see DeleteChannelGrant).
func (s *Server) Unbind(ctx context.Context, world, network, channel string) error {
	c := ChannelSpec{Network: network, Channel: channel}
	err := s.inTurn(ctx, func() error {
		t := s.topo.Load()
		w := t.byID[world]
		if b := t.bindings[bindingKey(network, channel)]; b != nil && b.fixed && b.w == w {
			return fmt.Errorf("%s %s: %w", network, channel, ErrConfigWorld)
		}
		i := slices.IndexFunc(s.stored, func(o WorldSpec) bool { return o.ID == world })
		if i < 0 {
			_, err := t.changeable(world)
			return err
		}
		if !slices.ContainsFunc(s.stored[i].Channels, c.same) {
			return fmt.Errorf("%s %s in world %s: %w", network, channel, world, ErrNotBound)
		}
		if err := s.saveWorlds(ctx, forget(s.stored, []ChannelSpec{c})); err != nil {
			return err
		}
		b := t.bindings[bindingKey(network, channel)]
		if b == nil || b.w != w {
			return nil // stored, but skipped at start
		}
		s.publish(t.with(w, slices.DeleteFunc(slices.Clone(t.bound[w]), func(o *binding) bool { return o == b })), nil)
		s.drain("channel "+network+" "+channel, b.calls.refuse())
		w.leaveChannel(b)
		s.log.Info("channel unbound", "world", world, "network", network, "channel", channel)
		return nil
	})
	if err != nil {
		return err
	}
	s.nudge(c)
	return nil
}

// Worlds lists every running world, the config's first.
func (s *Server) Worlds() []WorldInfo {
	t := s.topo.Load()
	out := make([]WorldInfo, 0, len(t.worlds))
	for _, w := range t.worlds {
		wi := WorldInfo{ID: w.ID, Ruleset: w.Game.Ruleset().Name(), Owner: w.owner, Founder: w.founder, FromConfig: w.fixed, Open: w.open}
		if w.watch != nil {
			wi.AlwaysLive, wi.Strict = w.watch.always.Load(), w.watch.strict.Load()
		}
		for _, b := range t.bound[w] {
			wi.Channels = append(wi.Channels, b.info())
		}
		out = append(out, wi)
	}
	return out
}

// Channel says which world a channel plays in and whose it is. ok is false when
// no world plays there.
func (s *Server) Channel(network, channel string) (info ChannelInfo, ok bool) {
	b := s.topo.Load().bindings[bindingKey(network, channel)]
	if b == nil {
		return ChannelInfo{}, false
	}
	return b.info(), true
}

// PutChannelGrant stores what a streamer granted for their channel, sealed. The
// channel needn't be bound yet: store the grant, then Bind. If it is bound, the
// adapter picks the new grant up. The caller must already have checked that the
// grant is for this channel; the adapters check again.
func (s *Server) PutChannelGrant(ctx context.Context, network, channel string, t connections.Token) error {
	if s.vault == nil {
		return errors.New("no connections configured, so there's nowhere to keep a grant")
	}
	c := ChannelSpec{Network: network, Channel: channel}
	if _, bound := s.Channel(network, channel); !bound { // the config can spell one in ways we wouldn't take
		if err := s.checkChannel(c); err != nil {
			return err
		}
	}
	if err := s.vault.Put(ctx, connections.ChannelKey(network, channel), t); err != nil {
		return err
	}
	s.nudgeIfBound(c)
	return nil
}

// DeleteChannelGrant forgets a channel's grant, and stops the channel falling
// back on one from when grants were per world. That older one stays for the
// world's other channels. None of it is revoked on the platform.
func (s *Server) DeleteChannelGrant(ctx context.Context, network, channel string) error {
	if s.vault == nil {
		return nil
	}
	if err := s.vault.Withdraw(ctx, connections.ChannelKey(network, channel)); err != nil {
		return err
	}
	s.nudgeIfBound(ChannelSpec{Network: network, Channel: channel})
	return nil
}

// inTurn runs one change at a time.
func (s *Server) inTurn(ctx context.Context, change func() error) error {
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.turn }()
	if err := ctx.Err(); err != nil {
		return err
	}
	return change()
}

// changeable is the running world with id, if channels can come and go in it.
func (t *topology) changeable(id string) (*World, error) {
	w := t.byID[id]
	switch {
	case w == nil:
		return nil, fmt.Errorf("world %s: %w", id, ErrNoWorld)
	case !w.open:
		return nil, fmt.Errorf("world %s: %w", id, ErrConfigWorld)
	}
	return w, nil
}

// publish makes t current, and starts added if the server is running.
func (s *Server) publish(t *topology, added *World) {
	t.idle = s.idle(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.topo.Store(t)
	if added != nil && s.runCtx != nil {
		s.start(added)
	}
}

// idle is the worlds t doesn't run that may have heroes in the store.
func (s *Server) idle(t *topology) []string {
	var out []string
	for _, spec := range s.stored {
		if t.byID[spec.ID] == nil && store.ValidWorld(spec.ID) {
			out = append(out, spec.ID)
		}
	}
	for _, id := range s.past {
		if t.byID[id] == nil && store.ValidWorld(id) {
			out = append(out, id)
		}
	}
	for _, id := range s.configured {
		if t.byID[id] == nil && !slices.Contains(out, id) && store.ValidWorld(id) {
			out = append(out, id)
		}
	}
	return out
}

// configuredKey holds the ID of every world the config has ever had, as fields. One
// that's been taken out of the file still has its heroes.
const configuredKey = "server:configured"

func (s *Server) rememberConfigured(ctx context.Context, t *topology) error {
	had, err := s.base.HGetAll(ctx, configuredKey)
	if err != nil {
		return fmt.Errorf("can't read which worlds the config has had: %w", err)
	}
	for _, w := range t.worlds {
		if had[w.ID] != 0 {
			continue
		}
		had[w.ID] = 1
		if err := s.base.HSet(ctx, configuredKey, w.ID, 1); err != nil {
			s.log.Warn("couldn't note a world from the config: if it's taken out, links won't count its heroes", "world", w.ID, "err", err)
		}
	}
	s.configured = slices.Sorted(maps.Keys(had))
	return nil
}

// stopWorld ends a world that's no longer in the topology.
func (s *Server) stopWorld(w *World, bs []*binding) {
	s.mu.Lock()
	stop := w.stop
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	w.live.Close()
	s.heartbeat.RemoveWorld(w.ID)
	waits := []<-chan struct{}{w.calls.refuse()}
	for _, b := range bs {
		waits = append(waits, b.calls.refuse())
	}
	ticks := make(chan struct{})
	go func() { w.running.Wait(); close(ticks) }()
	if done := s.drain("world "+w.ID, append(waits, ticks)...); done != nil {
		s.leaving[w.ID] = done
	}
}

// drain waits for every channel to close. If that takes too long it says so and
// returns a channel that closes when they finally have.
func (s *Server) drain(what string, waits ...<-chan struct{}) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		for _, c := range waits {
			<-c
		}
		close(done)
	}()
	t := time.NewTimer(drainTimeout)
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-t.C:
		s.log.Error("still busy long after it was removed", "what", what, "waited", drainTimeout)
		return done
	}
}

// waitGone holds up adding a world until the last one with its ID has stopped
// touching the heroes.
func (s *Server) waitGone(ctx context.Context, id string) error {
	done := s.leaving[id]
	if done == nil {
		return nil
	}
	select {
	case <-done:
		delete(s.leaving, id)
		return nil
	case <-ctx.Done():
	case <-time.After(drainTimeout):
	}
	return fmt.Errorf("world %s is still shutting down: try again shortly", id)
}

// nudge tells the adapters whose channels changed.
func (s *Server) nudge(cs ...ChannelSpec) {
	for _, c := range cs {
		for _, na := range s.adapters {
			if na.name != c.Network {
				continue
			}
			if r, ok := na.a.(adapter.Rebinder); ok {
				r.Rebind(c.Channel)
				continue
			}
			na.askRestart()
		}
	}
}

// restartAdapter gives an adapter a fresh run, for a change to more than its
// channels.
func (s *Server) restartAdapter(name string) {
	for _, na := range s.adapters {
		if na.name == name {
			na.askRestart()
		}
	}
}

func (na namedAdapter) askRestart() {
	select {
	case na.restart <- struct{}{}:
	default: // one's already due, and it'll see this change too
	}
}

func (s *Server) nudgeIfBound(c ChannelSpec) {
	if _, ok := s.Channel(c.Network, c.Channel); ok {
		s.nudge(c)
	}
}

// bind makes w's bindings for cs.
func (s *Server) bind(w *World, cs []ChannelSpec) []*binding {
	out := make([]*binding, len(cs))
	for i, c := range cs {
		b := &binding{
			key: bindingKey(c.Network, c.Channel), network: c.Network, channel: c.Channel,
			platform: s.platforms[c.Network], id: c.ID, title: c.Title, w: w,
		}
		b.owner.Store(&c.Owner)
		b.listed.Store(c.Listed)
		b.pageOnly.Store(c.PageOnly)
		_, _ = s.lookUpOwner(context.Background(), b) // or in a minute, by followOwners
		out[i] = b
	}
	return out
}

// loadWorlds reads the stored worlds at start and adds them to t. The config
// always wins: a stored world or channel it now claims is skipped, and kept in
// the store for when it doesn't. If it's the world streamers share, whoever's in
// the stored one plays in the config's. A list we can't read is an error, though:
// running without it would look like a network nobody had joined.
func (s *Server) loadWorlds(ctx context.Context, t *topology) (*topology, error) {
	if err := s.rememberConfigured(ctx, t); err != nil {
		return nil, err
	}
	blob, err := s.base.GetStr(ctx, worldsKey)
	if err != nil {
		return nil, fmt.Errorf("can't read the stored worlds: %w", err)
	}
	if blob == "" {
		return t, nil
	}
	var saved savedWorlds
	if err := json.Unmarshal([]byte(blob), &saved); err != nil {
		return nil, fmt.Errorf("can't read the stored worlds: %w", err)
	}
	if saved.Version != worldsVersion {
		return nil, fmt.Errorf("the stored worlds are version %d and this server reads %d: run the version that wrote them", saved.Version, worldsVersion)
	}
	s.stored, s.past, s.founders = saved.Worlds, saved.Past, saved.Founders
	for _, spec := range saved.Worlds {
		log := s.log.With("world", spec.ID)
		w := t.byID[spec.ID]
		if w != nil && (!w.fixed || !w.open || !spec.joinable()) {
			log.Warn("stored world skipped: another world has its id", "from_config", w.fixed)
			continue
		}
		if err := spec.validate(); err != nil {
			log.Warn("stored world skipped", "err", err)
			continue
		}
		spec = spec.clone()
		spec.Channels = slices.DeleteFunc(spec.Channels, func(c ChannelSpec) bool {
			err := s.checkChannels(t, spec.ID, []ChannelSpec{c})
			if err != nil {
				log.Warn("stored channel skipped", "network", c.Network, "channel", c.Channel, "err", err)
			}
			return err != nil
		})
		if w == nil {
			if w, err = s.newWorld(spec.config(), false, nil); err != nil {
				return nil, err
			}
			w.owner, w.founder = spec.Owner, spec.Founder
			s.watchTabs(w)
		}
		w.setTokens(spec.Tokens)
		t = t.with(w, append(slices.Clone(t.bound[w]), s.bind(w, spec.Channels)...))
	}
	return t, nil
}

// saveWorlds stores next and remembers it. If the write fails, it may still
// have landed, so the old list is put back as best we can.
func (s *Server) saveWorlds(ctx context.Context, next []WorldSpec) error {
	past, founders := s.pastAfter(next)
	write := func(ws []WorldSpec, past []string, founders map[string]string) error {
		blob, err := json.Marshal(savedWorlds{Version: worldsVersion, Worlds: ws, Past: past, Founders: founders})
		if err != nil {
			return err
		}
		// Once it's begun, a caller giving up doesn't leave it in doubt.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
		defer cancel()
		return s.base.SetStr(ctx, worldsKey, string(blob))
	}
	if err := write(next, past, founders); err != nil {
		if undo := write(s.stored, s.past, s.founders); undo != nil {
			s.log.Error("couldn't save the worlds, or put the old list back: a restart may see the change that failed", "err", undo)
		}
		return fmt.Errorf("saving the worlds: %w", err)
	}
	s.stored, s.past, s.founders = next, past, founders
	return nil
}

// pastAfter is the removed worlds once next is what's stored, and who they were
// made for.
func (s *Server) pastAfter(next []WorldSpec) ([]string, map[string]string) {
	in := func(id string) bool { return slices.ContainsFunc(next, func(o WorldSpec) bool { return o.ID == id }) }
	past := slices.DeleteFunc(slices.Clone(s.past), in)
	founders := maps.Clone(s.founders)
	maps.DeleteFunc(founders, func(id, _ string) bool { return in(id) })
	for _, o := range s.stored {
		if in(o.ID) {
			continue
		}
		if !slices.Contains(past, o.ID) {
			past = append(past, o.ID)
		}
		if o.Founder != "" {
			if founders == nil {
				founders = map[string]string{}
			}
			founders[o.ID] = o.Founder
		}
	}
	return past, founders
}

// forget is ws without cs in any of them.
func forget(ws []WorldSpec, cs []ChannelSpec) []WorldSpec {
	out := make([]WorldSpec, len(ws))
	for i, w := range ws {
		out[i] = w.clone()
		out[i].Channels = slices.DeleteFunc(out[i].Channels, func(c ChannelSpec) bool { return slices.ContainsFunc(cs, c.same) })
	}
	return out
}

func (c ChannelSpec) same(o ChannelSpec) bool {
	return bindingKey(c.Network, c.Channel) == bindingKey(o.Network, o.Channel)
}

func (spec WorldSpec) clone() WorldSpec {
	spec.Channels = slices.Clone(spec.Channels)
	spec.Tokens = slices.Clone(spec.Tokens)
	return spec
}

func (spec WorldSpec) config() WorldConfig {
	wc := WorldConfig{
		ID: spec.ID, Ruleset: spec.Ruleset,
		Interval: Duration(spec.Interval), BaseTTL: Duration(spec.BaseTTL),
		QuestInterval: Duration(spec.QuestInterval), QuestDuration: Duration(spec.QuestDuration),
		Presence: WorldPresenceConfig{Strict: spec.Strict},
	}
	if spec.AlwaysLive {
		wc.Live = liveAlways
	}
	return wc
}

func (spec WorldSpec) validate() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrBadWorld, fmt.Sprintf(format, args...))
	}
	if !store.ValidWorld(spec.ID) {
		return bad("id %q: want 1-32 of [a-z0-9-]", spec.ID)
	}
	if _, err := game.RulesetByName(spec.Ruleset); err != nil {
		return bad("%v", err)
	}
	if min(spec.Interval, spec.BaseTTL, spec.QuestInterval, spec.QuestDuration) < 0 {
		return bad("durations must not be negative")
	}
	if spec.Strict && spec.Ruleset != "stream" {
		return bad("strict needs the stream ruleset")
	}
	return nil
}

// checkHeirs keeps a world made for someone from starting on heroes that aren't
// theirs, and theirs from going to anyone else.
func (s *Server) checkHeirs(ctx context.Context, spec WorldSpec) error {
	taken := false
	if slices.Contains(s.past, spec.ID) {
		taken = s.founders[spec.ID] != spec.Founder
	} else if spec.Founder != "" {
		var err error
		if taken, err = game.HasHeroes(ctx, store.Scoped(s.base, spec.ID)); err != nil {
			return fmt.Errorf("world %s: can't tell if it has heroes: %w", spec.ID, err)
		}
	}
	if taken {
		return fmt.Errorf("world %s has someone else's heroes: %w", spec.ID, ErrWorldExists)
	}
	return nil
}

// PastWorld is a removed world that was made for founder, if there is one.
func (s *Server) PastWorld(ctx context.Context, founder string) (id string, err error) {
	err = s.inTurn(ctx, func() error {
		for _, p := range s.past {
			if founder != "" && s.founders[p] == founder {
				id = p
			}
		}
		return nil
	})
	return id, err
}

// checkChannels says why world can't have cs, if it can't.
func (s *Server) checkChannels(t *topology, world string, cs []ChannelSpec) error {
	for i, c := range cs {
		if err := s.checkChannel(c); err != nil {
			return err
		}
		if b := t.bindings[bindingKey(c.Network, c.Channel)]; b != nil {
			return fmt.Errorf("%s %s is in world %s: %w", c.Network, c.Channel, b.w.ID, ErrChannelTaken)
		}
		if slices.ContainsFunc(cs[:i], c.same) {
			return fmt.Errorf("%s %s is twice in world %s: %w", c.Network, c.Channel, world, ErrChannelTaken)
		}
	}
	return nil
}

// channelNames is what each platform's channel names look like. The config isn't
// held to it: whatever works there goes on working.
var channelNames = map[string]*regexp.Regexp{
	"twitch":  regexp.MustCompile(`^[A-Za-z0-9_]{1,25}$`),
	"kick":    regexp.MustCompile(`^[A-Za-z0-9_-]{1,50}$`),     // the slug
	"youtube": regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`),     // the channel ID
	"discord": regexp.MustCompile(`^[0-9]{15,20}$`),            // the channel ID
	"irc":     regexp.MustCompile(`^[#&+!][^\x00\a\r\n ,:]+$`), // without the prefix, "JOIN 0" leaves every channel
}

// checkChannel keeps out names the platform can't have. They may come from a web
// form and end up in an IRC command, and one bad name can spoil a request that
// asks about many.
func (s *Server) checkChannel(c ChannelSpec) error {
	platform, ok := s.platforms[c.Network]
	if !ok {
		return fmt.Errorf("%w: no adapter named %q", ErrBadWorld, c.Network)
	}
	if c.Channel == "" || len(c.Channel) > maxChannel || strings.ContainsFunc(c.Channel, func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r) || r == ',' || r == '|'
	}) {
		return fmt.Errorf("%w: channel %q isn't a channel name", ErrBadWorld, c.Channel)
	}
	if name := channelNames[platform]; name != nil && !name.MatchString(c.Channel) {
		return fmt.Errorf("%w: %q isn't a %s channel", ErrBadWorld, c.Channel, platform)
	}
	return nil
}
