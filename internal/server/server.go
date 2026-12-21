package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/rpgweb"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// Sender is where a world's replies go.
type Sender = chat.Sender

// World is one running world.
type World struct {
	ID    string
	Game  *game.Manager
	Store store.Store // the world-scoped view

	accounts *account.Manager
	activity *presence.Activity // chat-activity presence; nil in classic worlds
}

// Server runs every configured world.
type Server struct {
	cfg    *Config
	log    *slog.Logger
	base   store.Store
	worlds []*World
	byID   map[string]*World
}

// New opens the store and builds every world. senders picks where each
// world's replies go; nil (or a nil result) logs them instead.
func New(cfg *Config, senders func(world string) Sender, log *slog.Logger) (*Server, error) {
	var base store.Store
	if cfg.Store.Memory {
		base = store.NewMem()
	} else {
		base = store.NewRedis(cfg.Store.RedisAddr, os.Getenv(cfg.Store.RedisPasswordEnv), cfg.Store.Prefix)
	}
	s := &Server{cfg: cfg, log: log, base: base, byID: map[string]*World{}}
	for _, wc := range cfg.Worlds {
		rules, err := game.RulesetByName(wc.Ruleset)
		if err != nil {
			_ = base.Close()
			return nil, fmt.Errorf("world %s: %w", wc.ID, err)
		}
		var out Sender
		if senders != nil {
			out = senders(wc.ID)
		}
		if out == nil {
			out = logSender{log: log.With("world", wc.ID)}
		}
		// Accounts are global (the unscoped store); each world gets its own
		// account front end only so replies go out through that world's sender.
		accts := account.New(base, out, log)
		scoped := store.Scoped(base, wc.ID)
		g := game.New(scoped, out, accts.Resolve,
			wc.Interval.D(), wc.BaseTTL.D(), wc.QuestInterval.D(), wc.QuestDuration.D(),
			log.With("world", wc.ID))
		g.SetRuleset(rules)
		w := &World{ID: wc.ID, Game: g, Store: scoped, accounts: accts}
		if rules.Name() == "stream" {
			w.activity = presence.NewActivity(cfg.Presence.ChatActivityWindow.D(), time.Now)
		}
		s.worlds = append(s.worlds, w)
		s.byID[wc.ID] = w
	}
	return s, nil
}

// World returns the world with id, or nil.
func (s *Server) World(id string) *World { return s.byID[id] }

// Deliver routes one inbound chat message to a world: account commands first,
// then presence, then the game.
func (s *Server) Deliver(world string, msg chat.Message) {
	w := s.byID[world]
	if w == nil {
		s.log.Warn("message for unknown world dropped", "world", world)
		return
	}
	if w.accounts.Handle(msg) {
		return
	}
	if w.activity != nil {
		w.activity.Observe(msg)
	}
	w.Game.Handle(msg)
}

// Handler serves /healthz and each world's dashboard at /w/<id>/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	for _, w := range s.worlds {
		prefix := "/w/" + w.ID
		mux.Handle(prefix+"/", http.StripPrefix(prefix, rpgweb.NewAt(w.Store, prefix).Handler()))
	}
	return mux
}

// Run ticks every world, runs their presence sources and serves HTTP until ctx
// is cancelled, then shuts down cleanly. It returns nil on cancel.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.HTTP.Addr)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()
	s.log.Info("questwright running", "addr", ln.Addr().String(), "worlds", len(s.worlds))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for _, w := range s.worlds {
		wg.Go(func() { tickLoop(ctx, w.Game.Interval(), w.Game.Tick) })
		if w.activity != nil {
			wg.Go(func() { _ = w.activity.Run(ctx, w.Game) })
		}
	}

	var runErr error
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	}
	cancel()
	shutCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_ = httpSrv.Shutdown(shutCtx)
	wg.Wait()
	s.log.Info("questwright stopped")
	return runErr
}

// Close releases the store.
func (s *Server) Close() error { return s.base.Close() }

// tickLoop calls tick every interval until ctx is cancelled.
func tickLoop(ctx context.Context, interval time.Duration, tick func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}

// logSender logs a world's replies when nothing is listening for them.
type logSender struct{ log *slog.Logger }

func (l logSender) Say(network, target, text string) {
	l.log.Info("say", "network", network, "target", target, "text", text)
}

func (l logSender) Action(network, target, text string) {
	l.log.Info("action", "network", network, "target", target, "text", text)
}
