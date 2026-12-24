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

// newAccounts is an account front end over the one global store. It knows which
// platform each adapter is and which heroes linking would move. With sign-in
// on, !register doesn't make new accounts: viewers sign in on the web and IRC
// links by code.
func (s *Server) newAccounts() *account.Manager {
	m := account.New(s.base, s.out, s.log)
	for _, a := range s.cfg.Adapters {
		m.SetNetworkType(a.Name, a.Type)
	}
	m.SetHeroes(worldHeroes{s})
	if len(s.cfg.Login.Providers) > 0 {
		m.CloseRegistration("sign in at " + s.cfg.HTTP.PublicURL + "/login, then get a code there for !link <code>")
	}
	return m
}

// setupLogin turns on viewer sign-in when it's configured.
func (s *Server) setupLogin() error {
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
	s.login, err = login.New(login.Config{
		// Sign-in has its own front end; replies never go anywhere from it.
		Accounts: s.newAccounts(), Store: s.base, Key: key, PublicURL: s.cfg.HTTP.PublicURL,
		Providers: provs, Log: s.log.With("component", "login"),
	})
	return err
}

// worldHeroes is account.Heroes across every world.
type worldHeroes struct{ s *Server }

func (h worldHeroes) Heroes(_ context.Context, key string) map[string]int64 {
	out := map[string]int64{}
	for _, w := range h.s.topo.Load().worlds {
		w.calls.do(func() {
			if lvl, ok := w.Game.HeroLevel(key); ok {
				out[w.ID] = lvl
			}
		})
	}
	return out
}

func (h worldHeroes) Retire(_ context.Context, key string) {
	for _, w := range h.s.topo.Load().worlds {
		w.calls.do(func() { w.Game.Retire(key) })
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
