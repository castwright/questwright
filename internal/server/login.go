package server

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/internal/login"
)

// setupAccounts tells every account front end which platform each adapter is,
// gives them the server's view of heroes for linking, and turns on viewer
// sign-in when it's configured. With sign-in on, !register stops making new
// accounts: viewers sign in on the web and IRC links by code.
func (s *Server) setupAccounts(out Sender) error {
	heroes := worldHeroes{s}
	for _, m := range s.accounts {
		for _, a := range s.cfg.Adapters {
			m.SetNetworkType(a.Name, a.Type)
		}
		m.SetHeroes(heroes)
	}
	lc := s.cfg.Login
	if len(lc.Providers) == 0 {
		return nil
	}
	key, err := connections.ParseKey(os.Getenv(s.cfg.Connections.SecretsKeyEnv))
	if err != nil {
		return fmt.Errorf("login: %s: %w", s.cfg.Connections.SecretsKeyEnv, err)
	}
	provs := map[string]login.Provider{}
	for typ, p := range lc.Providers {
		pl := login.Platforms[typ]
		pl.AuthURL, pl.TokenURL, pl.APIURL = p.AuthURL, p.TokenURL, p.APIURL
		provs[typ] = login.Provider{Type: typ, ClientID: p.ClientID, ClientSecret: os.Getenv(p.ClientSecretEnv), Platform: pl}
	}
	// Sign-in has its own front end; replies never go anywhere from it.
	core := account.New(s.base, out, s.log)
	s.accounts = append(s.accounts, core)
	for _, a := range s.cfg.Adapters {
		core.SetNetworkType(a.Name, a.Type)
	}
	core.SetHeroes(heroes)
	s.login, err = login.New(login.Config{
		Accounts: core, Store: s.base, Key: key, PublicURL: s.cfg.HTTP.PublicURL,
		Providers: provs, Log: s.log.With("component", "login"),
	})
	if err != nil {
		return err
	}
	for _, m := range s.accounts {
		m.CloseRegistration("sign in at " + s.cfg.HTTP.PublicURL + "/login, then get a code there for !link <code>")
	}
	return nil
}

// worldHeroes is account.Heroes across every world.
type worldHeroes struct{ s *Server }

func (h worldHeroes) Heroes(_ context.Context, key string) map[string]int64 {
	out := map[string]int64{}
	for _, w := range h.s.worlds {
		if lvl, ok := w.Game.HeroLevel(key); ok {
			out[w.ID] = lvl
		}
	}
	return out
}

func (h worldHeroes) Retire(_ context.Context, key string) {
	for _, w := range h.s.worlds {
		w.Game.Retire(key)
	}
}

// viewer is the live API's view of sign-in, or nil without login configured.
func (s *Server) viewer() func(*http.Request) (live.Viewer, bool) {
	if s.login == nil {
		return nil
	}
	return func(r *http.Request) (live.Viewer, bool) {
		sess, ok := s.login.Session(r)
		if !ok {
			return live.Viewer{}, false
		}
		return live.Viewer{Account: sess.Account, Session: sess.Key(), CSRF: sess.CSRF}, true
	}
}

// Login is the sign-in service, or nil when login isn't configured.
func (s *Server) Login() *login.Service { return s.login }
