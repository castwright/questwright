package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/login"
)

// setupConnections opens the grant vault and the /connect flow when any OAuth
// provider is configured. A missing key or admin token stops the server here,
// with a clear message, rather than failing on the first sign-in.
func (s *Server) setupConnections() error {
	cc := s.cfg.Connections
	if len(cc.Providers) == 0 {
		return nil
	}
	key, err := connections.ParseKey(os.Getenv(cc.SecretsKeyEnv))
	if err != nil {
		return fmt.Errorf("connections: %s: %w", cc.SecretsKeyEnv, err)
	}
	admin := os.Getenv(cc.AdminTokenEnv)
	if admin == "" {
		return fmt.Errorf("connections: %s is empty: set an admin token to guard /connect", cc.AdminTokenEnv)
	}
	if s.vault, err = connections.NewVault(s.base, key); err != nil {
		return fmt.Errorf("connections: %w", err)
	}
	s.providers = map[string]connections.Provider{}
	var targets []connections.Target
	for _, a := range s.cfg.Adapters {
		p, ok := cc.Providers[a.Type]
		if !ok {
			continue
		}
		s.providers[a.Name] = connections.Provider{
			ClientID:     p.ClientID,
			ClientSecret: os.Getenv(p.ClientSecretEnv),
			Endpoint: connections.Endpoint{
				AuthURL: p.AuthURL, TokenURL: p.TokenURL, RevokeURL: p.RevokeURL, APIURL: p.APIURL,
				BotScopes: p.BotScopes, ChannelScopes: p.ChannelScopes,
				AuthParams: connections.Endpoints[a.Type].AuthParams,
			},
		}
		targets = append(targets, connections.Target{Adapter: a.Name})
		for _, w := range s.cfg.Worlds {
			for _, b := range w.Channels {
				if b.Network == a.Name {
					targets = append(targets, connections.Target{Adapter: a.Name, World: w.ID, Channel: b.Channel})
				}
			}
		}
	}
	s.flow = &connections.Flow{
		Vault: s.vault, Key: key, AdminToken: admin, PublicURL: s.cfg.HTTP.PublicURL,
		Providers: s.providers, Targets: targets, Log: s.log.With("component", "connect"),
		Connected: s.connected, WhoIs: s.whoIs, TrustForwarded: s.cfg.HTTP.TrustForwarded,
	}
	return nil
}

// whoIs asks an adapter's platform whose sign-in tok is.
func (s *Server) whoIs(ctx context.Context, adapter string, tok *oauth2.Token) (connections.Account, error) {
	p := s.providers[adapter]
	asks := login.Provider{Type: s.platforms[adapter], ClientID: p.ClientID, Platform: login.Platform{APIURL: p.Endpoint.APIURL}}
	who, err := asks.WhoAmI(ctx, &http.Client{Timeout: 5 * time.Second}, tok)
	return connections.Account{ID: who.ID, Name: who.Display}, err
}

// connected wakes whatever uses the grant that was just stored for t.
func (s *Server) connected(t connections.Target) {
	switch {
	case t.World == "":
		s.restartAdapter(t.Adapter)
	case t.Channel != "":
		s.nudgeIfBound(ChannelSpec{Network: t.Adapter, Channel: t.Channel})
	default: // one grant for all of the world's channels there
		topo := s.topo.Load()
		for _, b := range topo.bound[topo.byID[t.World]] {
			if b.network == t.Adapter {
				s.nudge(ChannelSpec{Network: b.network, Channel: b.channel})
			}
		}
	}
}

// grant is the token source for the grant at key, through adapter's provider.
func (s *Server) grant(ctx context.Context, adapter, key string) (oauth2.TokenSource, error) {
	p, ok := s.providers[adapter]
	if !ok || s.vault == nil {
		return nil, fmt.Errorf("adapter %s: no OAuth provider configured under connections.providers: %w", adapter, connections.ErrReconnect)
	}
	cfg := &oauth2.Config{
		ClientID: p.ClientID, ClientSecret: p.ClientSecret,
		Endpoint: oauth2.Endpoint{AuthURL: p.Endpoint.AuthURL, TokenURL: p.Endpoint.TokenURL},
	}
	return s.vault.TokenSource(ctx, cfg, key)
}

// AppToken is good for the app alone, so nobody has to connect anything for it.
func (h *hub) AppToken(ctx context.Context) (oauth2.TokenSource, error) {
	p, ok := h.s.providers[h.name]
	if !ok {
		return nil, fmt.Errorf("adapter %s: no OAuth provider configured under connections.providers", h.name)
	}
	cfg := clientcredentials.Config{
		ClientID: p.ClientID, ClientSecret: p.ClientSecret, TokenURL: p.Endpoint.TokenURL, AuthStyle: oauth2.AuthStyleInParams,
	}
	return cfg.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: 10 * time.Second})), nil
}

func (h *hub) BotGrant(ctx context.Context) (oauth2.TokenSource, error) {
	return h.s.grant(ctx, h.name, connections.BotKey(h.name))
}

// ChannelGrant prefers the channel's own grant. A config world may still have
// one from when a grant was for the whole world, which counts unless this
// channel's was deleted since.
func (h *hub) ChannelGrant(ctx context.Context, channel string) (oauth2.TokenSource, error) {
	b := h.binding(channel)
	if b == nil {
		return nil, fmt.Errorf("adapter %s: channel %s isn't bound to a world", h.name, channel)
	}
	key := connections.ChannelKey(h.name, channel)
	if b.fixed && h.s.vault != nil { // never a streamer's: that grant's the operator's
		if _, ok, err := h.s.vault.Get(ctx, key); err != nil {
			return nil, err
		} else if !ok {
			gone, err := h.s.vault.Withdrawn(ctx, key)
			if err != nil {
				return nil, err
			}
			if !gone {
				key = connections.WorldKey(b.w.ID, h.name)
			}
		}
	}
	return h.s.grant(ctx, h.name, key)
}
