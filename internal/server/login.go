package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/store"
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
	m.SetOnLeave(s.leftAccount)
	if len(s.cfg.Login.Providers) > 0 {
		m.CloseRegistration("sign in at " + s.cfg.HTTP.PublicURL + "/login, then get a code there for !link <code>")
	}
	return m
}

// leftAccount is an identity having been unlinked from acct: whatever is open
// for it in any world has to check again whose it is. It's also called with an
// account that was merged away: its tokens go along to the other one.
func (s *Server) leftAccount(acct string) {
	if s.people.Current(context.Background(), acct) == acct {
		s.revokeTokens(acct)
	}
	s.RefreshOwners(context.Background())
	for _, w := range s.topo.Load().worlds {
		w.calls.do(func() {
			w.Game.Recheck(acct)
			w.live.Drop(acct)
		})
	}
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
		Providers: provs, Runs: s.runs, Log: s.log.With("component", "login"),
	})
	return err
}

// runs is what goes along with a platform identity when it leaves acct: the
// channels it proved are its own, and the worlds made for it. acct's stream
// tokens stop.
func (s *Server) runs(ctx context.Context, acct, ident string) login.Runs {
	var out login.Runs
	for _, w := range s.Worlds() {
		if _, ok := s.HasStreamToken(ctx, w.ID, acct); ok {
			out.Tokens = append(out.Tokens, w.ID)
		}
		if w.FromConfig {
			continue
		}
		if w.Founder == ident {
			out.Worlds = append(out.Worlds, w.ID)
		}
		for _, c := range w.Channels {
			platform := s.platforms[c.Network]
			if c.ID != "" && account.PlatformIdentity(platform, c.ID) == ident {
				out.Channels = append(out.Channels, login.RunsChannel{Title: cmp.Or(c.Title, c.Channel), Platform: platform, World: w.ID})
			}
		}
	}
	return out
}

// worldHeroes is account.Heroes across every world, running or not. A world that
// was removed can come back, and its heroes with it, so a link has to count them.
type worldHeroes struct{ s *Server }

func (h worldHeroes) Heroes(ctx context.Context, key string) (map[string]int64, error) {
	out := map[string]int64{}
	t := h.s.topo.Load()
	ids := slices.Clone(t.idle)
	for _, w := range t.worlds {
		ids = append(ids, w.ID)
	}
	for _, id := range ids {
		lvl, ok, err := game.ReadHeroLevel(ctx, store.Scoped(h.s.base, id), key)
		if err != nil {
			return nil, fmt.Errorf("look for a hero in world %s: %w", id, err)
		}
		if ok {
			out[id] = lvl
		}
	}
	return out, nil
}

// Retire takes key's heroes out of the running worlds, and leaves a note for the
// others to do it when they start. A world that's stopping may still be writing,
// so its heroes aren't ours to change.
func (h worldHeroes) Retire(ctx context.Context, key string) error {
	var errs []error
	retire := func(w *World) (running bool) {
		return w.calls.do(func() {
			if err := w.Game.Retire(key); err != nil {
				errs = append(errs, fmt.Errorf("retire a hero in world %s: %w", w.ID, err))
			}
		})
	}
	t := h.s.topo.Load()
	idle := slices.Clone(t.idle)
	for _, w := range t.worlds {
		if !retire(w) {
			idle = append(idle, w.ID)
		}
	}
	for _, id := range idle {
		if _, ok, err := game.ReadHeroLevel(ctx, store.Scoped(h.s.base, id), key); err == nil && !ok {
			continue // nothing there to retire
		}
		if err := h.s.base.HSet(ctx, mergedHeroesKey(id), key, 1); err != nil {
			errs = append(errs, fmt.Errorf("note that a hero in world %s has to retire: %w", id, err))
		}
		// If it came back meanwhile, it may have looked for notes before ours.
		if w := h.s.World(id); w != nil {
			retire(w)
		}
	}
	return errors.Join(errs...)
}

// mergedHeroesKey is the heroes account links retired from a world while it
// wasn't running.
func mergedHeroesKey(world string) string { return "server:merged:" + world }

// retireMerged acts on those notes. Call it once w is in the topology: a link
// writes its note and then looks there, so one of the two sees the other.
func (s *Server) retireMerged(w *World) {
	ctx := context.Background()
	notes, err := s.base.HGetAll(ctx, mergedHeroesKey(w.ID))
	if err != nil {
		s.log.Error("can't tell which heroes were merged away while the world was gone", "world", w.ID, "err", err)
		return
	}
	if len(notes) == 0 {
		return
	}
	var errs []error
	for key := range notes {
		// They may have unlinked since, and be playing as this hero again.
		if now, err := s.people.CheckCurrent(ctx, key); err != nil || now == key {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, w.Game.Retire(key))
	}
	if err := errors.Join(errs...); err != nil { // keep the notes
		s.log.Error("a linked account's old hero may still be here until the world next starts", "world", w.ID, "err", err)
		return
	}
	if err := s.base.Del(ctx, mergedHeroesKey(w.ID)); err != nil {
		s.log.Warn("couldn't clear the merged heroes; they'll be retired again next time", "world", w.ID, "err", err)
	}
}

// viewer is the live API's view of sign-in, or nil without login configured.
func (s *Server) viewer() func(*http.Request) (live.Viewer, bool, error) {
	if s.login == nil {
		return nil
	}
	return func(r *http.Request) (live.Viewer, bool, error) {
		sess, ok, err := s.login.Lookup(r)
		if err != nil || !ok {
			return live.Viewer{}, false, err
		}
		return live.Viewer{Account: sess.Account, Session: sess.Key(), CSRF: sess.CSRF}, true, nil
	}
}

// Login is the sign-in service, or nil when login isn't configured.
func (s *Server) Login() *login.Service { return s.login }
