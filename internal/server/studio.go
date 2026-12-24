package server

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/studio"
)

// studioPlatforms are the platforms where a streamer can prove a channel is
// theirs. Discord and IRC have no such sign-in.
var studioPlatforms = []string{"twitch", "youtube", "kick"}

// setupStudio makes the shared world if it isn't there, and turns on /studio.
func (s *Server) setupStudio(ctx context.Context) error {
	nc := s.cfg.Network
	if !nc.on() {
		return nil
	}
	if err := s.ensureShared(ctx, nc.SharedWorld); err != nil {
		return fmt.Errorf("network: shared_world %s: %w", nc.SharedWorld, err)
	}
	var err error
	s.studio, err = studio.New(ctx, studio.Config{
		Net: studioNet{s}, Login: s.login, Store: s.base, Key: s.flow.Key, AdminToken: s.flow.AdminToken,
		PublicURL: s.cfg.HTTP.PublicURL, Enrollment: nc.Enrollment, SharedWorld: nc.SharedWorld, MaxWorlds: *nc.MaxWorlds,
		Platforms: s.studioPlatforms(), TrustForwarded: s.cfg.HTTP.TrustForwarded, Log: s.log.With("component", "studio"),
	})
	return err
}

func (s *Server) studioPlatforms() []studio.Platform {
	var out []studio.Platform
	for _, typ := range s.cfg.enrollable() {
		i := slices.IndexFunc(s.cfg.Adapters, func(a AdapterConfig) bool { return a.Type == typ })
		name := s.cfg.Adapters[i].Name
		out = append(out, studio.Platform{Type: typ, Adapter: name, Provider: s.providers[name]})
	}
	return out
}

// ensureShared makes sure the shared world is running, and that it's one
// streamers can share.
func (s *Server) ensureShared(ctx context.Context, id string) error {
	for _, w := range s.Worlds() {
		if w.ID != id {
			continue
		}
		switch {
		case w.FromConfig:
			return errors.New("it's under worlds:, and nobody can join one of those while the server runs. Pick another ID")
		case w.Founder != "" || w.Owner != "":
			return errors.New("a streamer already has a world of their own by that name. Pick another ID")
		case w.Ruleset != "stream":
			return fmt.Errorf("it's a %s world, and it has to be a stream one. Pick another ID", w.Ruleset)
		}
		return nil
	}
	if slices.ContainsFunc(s.stored, func(o WorldSpec) bool { return o.ID == id }) {
		return errors.New("it's in the store but couldn't be started: the log says why") // don't write over who's in it
	}
	return s.AddWorld(ctx, WorldSpec{ID: id, Ruleset: "stream"})
}

// studioNet is the server as the studio sees it.
type studioNet struct{ *Server }

func (n studioNet) Identities(ctx context.Context, acct string) []string {
	return n.people.Identities(ctx, acct)
}

func (n studioNet) channel(c ChannelInfo) studio.Channel {
	return studio.Channel{
		Adapter: c.Network, Platform: n.platforms[c.Network], Name: c.Channel, ID: c.ID, Title: c.Title,
		World: c.World, FromConfig: c.FromConfig,
	}
}

func spec(c studio.Channel) ChannelSpec {
	return ChannelSpec{Network: c.Adapter, Channel: c.Name, ID: c.ID, Title: c.Title}
}

func (n studioNet) Worlds() []studio.World {
	var out []studio.World
	for _, w := range n.Server.Worlds() {
		sw := studio.World{ID: w.ID, Founder: w.Founder, FromConfig: w.FromConfig, AlwaysLive: w.AlwaysLive, Strict: w.Strict}
		for _, c := range w.Channels {
			sw.Channels = append(sw.Channels, n.channel(c))
		}
		out = append(out, sw)
	}
	return out
}

func (n studioNet) Channel(adapter, name string) (studio.Channel, bool) {
	c, ok := n.Server.Channel(adapter, name)
	return n.channel(c), ok
}

func (n studioNet) AddWorld(ctx context.Context, w studio.World) error {
	ws := WorldSpec{ID: w.ID, Ruleset: "stream", Founder: w.Founder}
	for _, c := range w.Channels {
		ws.Channels = append(ws.Channels, spec(c))
	}
	err := n.Server.AddWorld(ctx, ws)
	if errors.Is(err, ErrWorldExists) {
		return studio.ErrWorldTaken
	}
	return err
}

func (n studioNet) MoveChannel(ctx context.Context, world string, c studio.Channel, was ...studio.Channel) error {
	old := make([]ChannelSpec, len(was))
	for i, o := range was {
		old[i] = spec(o)
	}
	return n.Server.MoveChannel(ctx, world, spec(c), old...)
}

func (n studioNet) Unbind(ctx context.Context, c studio.Channel) error {
	return n.Server.Unbind(ctx, c.World, c.Adapter, c.Name)
}

func (n studioNet) PutGrant(ctx context.Context, adapter, name string, t connections.Token) error {
	if err := n.PutChannelGrant(ctx, adapter, name, t); err != nil {
		return err
	}
	n.nudgeIfBound(ChannelSpec{Network: adapter, Channel: name}) // connected again: use the new one
	return nil
}

func (n studioNet) DeleteGrant(ctx context.Context, adapter, name string) error {
	return n.DeleteChannelGrant(ctx, adapter, name)
}

func (n studioNet) Grant(ctx context.Context, adapter, name string) (connections.Token, error) {
	ts, err := n.grant(ctx, adapter, connections.ChannelKey(adapter, name))
	if err != nil {
		return connections.Token{}, err
	}
	t, err := ts.Token()
	if err != nil {
		return connections.Token{}, err
	}
	return connections.Token{AccessToken: t.AccessToken}, nil
}
