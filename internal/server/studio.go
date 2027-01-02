package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/castwright/questwright/internal/alert"
	"golang.org/x/oauth2"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/studio"
)

// studioPlatforms are the platforms where a streamer can prove a channel is
// theirs. Discord and IRC have no such sign-in.
var studioPlatforms = []string{"twitch", "youtube", "kick"}

// setupStudio makes the shared world if it isn't there, and gets /studio ready.
// With enrollment off that's only to finish what it was in the middle of: someone
// may have been half way in or out when it was last on.
func (s *Server) setupStudio(ctx context.Context) error {
	nc := s.cfg.Network
	if s.vault == nil {
		return nil // enrollment needs one. A change that isn't finished waits: it has a grant to delete
	}
	c := studio.Config{
		Net: studioNet{s}, Login: s.login, Store: s.base, Key: s.flow.Key, AdminToken: s.flow.AdminToken,
		PublicURL: s.cfg.HTTP.PublicURL, Enrollment: studio.Off, SharedWorld: nc.SharedWorld,
		Platforms: s.studioPlatforms(), TrustForwarded: s.cfg.HTTP.TrustForwarded, Log: s.log.With("component", "studio"),
	}
	var err error
	if !nc.on() {
		if s.studio, err = studio.New(ctx, c); err != nil {
			s.log.Error("couldn't finish what /studio was in the middle of; trying again at the next start", "err", err)
		}
		return nil
	}
	if err := s.ensureShared(ctx, nc.SharedWorld); err != nil {
		return fmt.Errorf("network: shared_world %s: %w", nc.SharedWorld, err)
	}
	c.Contact = nc.Contact.look()
	c.Enrollment, c.MaxWorlds, c.MaxChannels = nc.Enrollment, *nc.MaxWorlds, nc.MaxChannels
	if s.alerts = s.newAlerts(nc.AlertsWebhookEnv); s.alerts != nil {
		c.Alert = s.alerts.Send
	}
	s.studio, err = studio.New(ctx, c)
	return err
}

// newAlerts is where the operator hears about sign-ups, or nil. Nobody's stream should
// be down over an alert, so a bad address only gets a warning.
func (s *Server) newAlerts(env string) *alert.Discord {
	if env == "" {
		return nil
	}
	address := strings.TrimSpace(os.Getenv(env))
	if address == "" {
		s.log.Warn("no sign-up alerts: the variable's empty", "alerts_webhook_env", env)
		return nil
	}
	d, err := alert.New(address, s.log.With("component", "alerts"))
	if err != nil {
		s.log.Warn("no sign-up alerts: the address is no good", "alerts_webhook_env", env, "err", err)
		return nil
	}
	s.log.Info("sign-up alerts go to Discord")
	return d
}

// studioPlatforms are the ones a streamer can use, or could when enrollment was on.
func (s *Server) studioPlatforms() []studio.Platform {
	types := s.cfg.enrollable()
	if !s.cfg.Network.on() {
		types = studioPlatforms // giving a grant back takes no sign-in
	}
	var out []studio.Platform
	for _, typ := range types {
		i := slices.IndexFunc(s.cfg.Adapters, func(a AdapterConfig) bool { return a.Type == typ })
		if i < 0 {
			continue
		}
		name := s.cfg.Adapters[i].Name
		if p, ok := s.providers[name]; ok {
			out = append(out, studio.Platform{Type: typ, Adapter: name, Provider: p})
		}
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
			return s.shareConfigWorld(ctx, id)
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

// shareConfigWorld makes sure there's somewhere to keep who joins a world from the
// config. The config's own channels and settings aren't in there.
func (s *Server) shareConfigWorld(ctx context.Context, id string) error {
	return s.inTurn(ctx, func() error {
		i := slices.IndexFunc(s.stored, func(o WorldSpec) bool { return o.ID == id })
		switch {
		case i < 0 && s.founders[id] != "", i >= 0 && !s.stored[i].joinable():
			return errors.New("a streamer already has a world of their own by that name. Pick another ID")
		case i >= 0:
			return nil
		}
		return s.saveWorlds(ctx, append(forget(s.stored, nil), WorldSpec{ID: id, Ruleset: "stream"}))
	})
}

// joinable is whether a stored world is nobody's in particular, so what's in it can
// play in the config's world by that name.
func (spec WorldSpec) joinable() bool {
	return spec.Founder == "" && spec.Owner == "" && spec.Ruleset == "stream"
}

// studioNet is the server as the studio sees it.
type studioNet struct{ *Server }

func (n studioNet) Identities(ctx context.Context, acct string) ([]string, error) {
	return n.people.CheckIdentities(ctx, acct)
}

func (n studioNet) channel(c ChannelInfo) studio.Channel {
	return studio.Channel{
		Adapter: c.Network, Platform: n.platforms[c.Network], Name: c.Channel, ID: c.ID, Title: c.Title,
		World: c.World, FromConfig: c.FromConfig, Listed: c.Listed, PageOnly: c.PageOnly,
	}
}

func spec(c studio.Channel) ChannelSpec {
	return ChannelSpec{Network: c.Adapter, Channel: c.Name, ID: c.ID, Title: c.Title, Listed: c.Listed, PageOnly: c.PageOnly}
}

func (n studioNet) Worlds() []studio.World {
	var out []studio.World
	for _, w := range n.Server.Worlds() {
		sw := studio.World{ID: w.ID, Founder: w.Founder, FromConfig: w.FromConfig && !w.Open, AlwaysLive: w.AlwaysLive, Strict: w.Strict}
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

func (n studioNet) SetListed(ctx context.Context, c studio.Channel, listed bool) error {
	return n.Server.SetListed(ctx, c.Adapter, c.Name, listed)
}

func (n studioNet) SetPageOnly(ctx context.Context, c studio.Channel, pageOnly bool) error {
	return n.Server.SetPageOnly(ctx, c.Adapter, c.Name, pageOnly)
}

func (n studioNet) Unbind(ctx context.Context, c studio.Channel) error {
	return unlessGone(n.Server.Unbind(ctx, c.World, c.Adapter, c.Name))
}

func (n studioNet) RemoveWorld(ctx context.Context, id string) error {
	return unlessGone(n.Server.RemoveWorld(ctx, id))
}

func (n studioNet) RemoveIfEmpty(ctx context.Context, id string) error {
	empty := false
	if err := n.inTurn(ctx, func() error {
		empty = slices.ContainsFunc(n.stored, func(o WorldSpec) bool { return o.ID == id && o.Founder != "" && len(o.Channels) == 0 })
		return nil
	}); err != nil || !empty {
		return err
	}
	return n.RemoveWorld(ctx, id)
}

// unlessGone is err, unless it says there was nothing to take away. What's in the
// config now isn't what the studio made, whatever it's called.
func unlessGone(err error) error {
	if errors.Is(err, ErrConfigWorld) || errors.Is(err, ErrNoWorld) || errors.Is(err, ErrNotBound) {
		return nil
	}
	return err
}

func (n studioNet) NewStreamToken(ctx context.Context, world, acct string, still func(context.Context) error) (string, error) {
	return n.newStreamToken(ctx, world, acct, still)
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
	if n.vault == nil {
		return connections.Token{}, nil
	}
	t, _, err := n.vault.Get(ctx, connections.ChannelKey(adapter, name))
	return t, err
}

// UsesYouTube looks at every grant from a YouTube channel's owner that we could
// still use, on any adapter. A channel's is kept under its ID. For a bot's, and a
// world's from before each channel had its own, only YouTube knows whose they are.
func (n studioNet) UsesYouTube(ctx context.Context, channelID string) (bool, error) {
	for _, a := range n.cfg.Adapters {
		if a.Type != "youtube" {
			continue
		}
		if _, ok, err := n.vault.Get(ctx, connections.ChannelKey(a.Name, channelID)); err != nil || ok {
			return ok, err
		}
		keys := []string{connections.BotKey(a.Name)}
		for _, w := range n.cfg.Worlds {
			if slices.ContainsFunc(w.Channels, func(b ChannelBinding) bool { return b.Network == a.Name }) {
				keys = append(keys, connections.WorldKey(w.ID, a.Name))
			}
		}
		for _, key := range keys {
			id, err := n.youTubeOf(ctx, a.Name, key)
			if err != nil {
				return false, fmt.Errorf("%s: %w", key, err)
			}
			if id == channelID {
				return true, nil
			}
		}
	}
	return false, nil
}

// youTubeOf is the channel the grant at key is from, or "" if there's no grant
// there that works.
func (n studioNet) youTubeOf(ctx context.Context, adapter, key string) (string, error) {
	var who login.Person
	src, err := n.grant(ctx, adapter, key)
	if err == nil {
		var tok *oauth2.Token
		if tok, err = src.Token(); err == nil {
			asks := login.Provider{Type: "youtube", Platform: login.Platform{APIURL: n.providers[adapter].Endpoint.APIURL}}
			who, err = asks.WhoAmI(ctx, &http.Client{Timeout: 10 * time.Second}, tok)
		}
	}
	var none login.NoChannel
	if errors.Is(err, connections.ErrReconnect) || errors.As(err, &none) {
		return "", nil
	}
	return who.ID, err
}
