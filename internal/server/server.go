package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/play"
	"github.com/castwright/questwright/internal/rpgweb"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
	"github.com/castwright/questwright/store/postgres"
	"github.com/castwright/questwright/store/sqlite"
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
	present  *presence.Union    // what chat activity and channel lists agree on; nil in classic worlds
	watch    *watch             // stream state for the heartbeat; nil in classic worlds
	live     *live.API          // the world's JSON + SSE API

	// For stream overlays; all empty without a stream token.
	streamToken string
	netPlatform map[string]string // network → adapter type
	boundTo     map[string]bool   // adapter types this world has a channel on
	home        ChannelBinding    // its first channel, where tips are announced
}

// Server runs every configured world and every chat adapter feeding them.
type Server struct {
	cfg    *Config
	log    *slog.Logger
	base   store.Store
	worlds []*World
	byID   map[string]*World

	adapters      []namedAdapter
	bindings      map[string]*World   // bindingKey(network, channel) → world
	firstWorld    map[string]*World   // network → its first bound world, for private messages
	networkWorlds map[string][]*World // network → every world bound on it, once each
	channels      map[string][]string // network → its bound channels, as configured

	restartBase, restartMax time.Duration

	vault     *connections.Vault              // nil without connections configured
	providers map[string]connections.Provider // adapter name → its OAuth app
	flow      *connections.Flow

	accounts []*account.Manager // every account front end, all over the one global store
	login    *login.Service     // nil without login configured

	heartbeat *presence.Heartbeat // open game tabs, across every world
}

type namedAdapter struct {
	name string
	a    adapter.Adapter
}

// New opens the store, builds every adapter in cfg from types, and builds
// every world. Replies go out through the adapter named by their network;
// replies for a network with no adapter are logged.
func New(cfg *Config, types adapter.Types, log *slog.Logger) (*Server, error) {
	base, err := openStore(cfg.Store)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	s := &Server{
		cfg: cfg, log: log, base: base, byID: map[string]*World{},
		bindings: map[string]*World{}, firstWorld: map[string]*World{},
		networkWorlds: map[string][]*World{}, channels: map[string][]string{},
		restartBase: defaultRestartBase, restartMax: defaultRestartMax,
		heartbeat: presence.NewHeartbeat(time.Now),
	}
	if err := s.setupConnections(); err != nil {
		_ = base.Close()
		return nil, err
	}
	out := &router{adapters: map[string]adapter.Adapter{}, fallback: logSender{log: log}}
	for i := range cfg.Adapters {
		ac := &cfg.Adapters[i]
		f := types[ac.Type]
		if f == nil {
			_ = base.Close()
			return nil, fmt.Errorf("adapter %s: unknown type %q", ac.Name, ac.Type)
		}
		a, err := f(ac.Name, ac.Decode, log.With("adapter", ac.Name))
		if err != nil {
			_ = base.Close()
			return nil, fmt.Errorf("adapter %s: %w", ac.Name, err)
		}
		out.adapters[ac.Name] = a
		s.adapters = append(s.adapters, namedAdapter{name: ac.Name, a: a})
	}
	platforms := cfg.adapterTypes()
	streamTokens := map[string]string{} // token → its world
	shared := func(network string) bool { return platformsWithSharedNicks[platforms[network]] }
	for _, wc := range cfg.Worlds {
		rules, err := game.RulesetByName(wc.Ruleset)
		if err != nil {
			_ = base.Close()
			return nil, fmt.Errorf("world %s: %w", wc.ID, err)
		}
		// Accounts are global (the unscoped store); each world gets its own
		// account front end only so replies go out through that world's sender.
		accts := account.New(base, out, log)
		s.accounts = append(s.accounts, accts)
		scoped := store.Scoped(base, wc.ID)
		g := game.New(scoped, out, accts.Resolve,
			wc.Interval.D(), wc.BaseTTL.D(), wc.QuestInterval.D(), wc.QuestDuration.D(),
			log.With("world", wc.ID))
		if err := g.LoadErr(); err != nil {
			_ = base.Close()
			return nil, fmt.Errorf("world %s: can't read the store: %w", wc.ID, err)
		}
		g.SetRuleset(rules)
		g.SetSharedNicks(shared)
		if cfg.HTTP.PublicURL != "" {
			g.SetGuide(strings.TrimRight(cfg.HTTP.PublicURL, "/") + "/w/" + wc.ID + "/#help")
		}
		w := &World{ID: wc.ID, Game: g, Store: scoped, accounts: accts}
		if rules.Name() == "stream" {
			w.activity = presence.NewActivity(cfg.Presence.ChatActivityWindow.D(), time.Now)
			w.present = presence.NewUnion(g)
			w.activity.Shared, w.present.Shared = shared, shared
			w.watch = newWatch(wc, platforms)
			if w.watch.strict {
				g.RequireTab(w.watch.needsChatters)
			}
			s.heartbeat.AddWorld(w.ID, tabSink{w}, w.gate)
		}
		if err := w.setupOverlay(wc, platforms, streamTokens); err != nil {
			_ = base.Close()
			return nil, err
		}
		s.worlds = append(s.worlds, w)
		s.byID[wc.ID] = w
		for _, b := range wc.Channels {
			s.bindings[bindingKey(b.Network, b.Channel)] = w
			if s.firstWorld[b.Network] == nil {
				s.firstWorld[b.Network] = w
			}
			if !slices.Contains(s.networkWorlds[b.Network], w) {
				s.networkWorlds[b.Network] = append(s.networkWorlds[b.Network], w)
			}
			s.channels[b.Network] = append(s.channels[b.Network], b.Channel)
		}
	}
	if err := s.setupAccounts(out); err != nil {
		_ = base.Close()
		return nil, err
	}
	for _, w := range s.worlds {
		lc := live.Config{
			World: w.ID, Store: w.Store, Game: w.Game, Viewer: s.viewer(), Beat: s.heartbeat.Beat,
			Stream: w.streamInfo, TrustForwarded: cfg.HTTP.TrustForwarded, Log: log.With("world", w.ID),
			StreamToken: w.streamToken, Chatters: w.chatters, Tip: w.tip,
		}
		if w.watch != nil {
			lc.Enlist = w.enlist
		}
		w.live = live.New(lc)
	}
	return s, nil
}

// postgresOpenTimeout covers connecting and any schema upgrade.
const postgresOpenTimeout = time.Minute

func openStore(c StoreConfig) (store.Store, error) {
	switch {
	case c.Memory:
		return store.NewMem(), nil
	case c.SQLitePath != "":
		return sqlite.Open(c.SQLitePath)
	case c.PostgresURLEnv != "":
		url := os.Getenv(c.PostgresURLEnv)
		if url == "" {
			return nil, fmt.Errorf("%s is empty: set it to a postgres:// URL", c.PostgresURLEnv)
		}
		ctx, cancel := context.WithTimeout(context.Background(), postgresOpenTimeout)
		defer cancel()
		return postgres.Open(ctx, url)
	}
	return store.NewRedis(c.RedisAddr, os.Getenv(c.RedisPasswordEnv), c.Prefix), nil
}

// World returns the world with id, or nil.
func (s *Server) World(id string) *World { return s.byID[id] }

// Deliver hands one chat message straight to a world, bypassing channel
// routing. Adapters go through their Hub instead.
func (s *Server) Deliver(world string, msg chat.Message) {
	w := s.byID[world]
	if w == nil {
		s.log.Warn("message for unknown world dropped", "world", world)
		return
	}
	s.deliverTo(w, msg)
}

// deliverTo runs account commands first, then presence, then the game.
func (s *Server) deliverTo(w *World, msg chat.Message) {
	if w.accounts.Handle(msg) {
		return
	}
	w.sawLogin(msg)
	if w.activity != nil {
		w.activity.Observe(msg)
	}
	w.Game.Handle(msg)
}

// Handler serves /healthz and each world at /w/<id>/: the play client, its API
// under api/, and the old read-only dashboard under classic/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	for _, w := range s.worlds {
		prefix := "/w/" + w.ID
		mux.Handle(prefix+"/", http.StripPrefix(prefix, play.Handler(w.platforms()...)))
		classic := prefix + "/classic"
		mux.Handle(classic+"/", http.StripPrefix(classic, rpgweb.NewAt(w.Store, classic).Handler()))
		// The dashboard's pages used to sit right under the world.
		for _, page := range []string{"/map", "/hall", "/help", "/bestiary", "/p/"} {
			mux.HandleFunc("GET "+prefix+page, func(rw http.ResponseWriter, r *http.Request) {
				http.Redirect(rw, r, classic+strings.TrimPrefix(r.URL.EscapedPath(), prefix), http.StatusFound)
			})
		}
		mux.Handle(prefix+"/api/", http.StripPrefix(prefix, w.live.Handler()))
	}
	for _, na := range s.adapters {
		if wh, ok := na.a.(adapter.Webhooks); ok {
			mux.Handle("/hooks/"+na.name, wh.Webhook())
		}
	}
	if s.flow != nil {
		h := s.flow.Handler()
		mux.Handle("/connect", h)
		mux.Handle("/connect/", h)
	}
	if s.login != nil {
		h := s.login.Handler()
		mux.Handle("/login", h)
		mux.Handle("/login/", h)
		mux.Handle("/logout", h)
	}
	return mux
}

// Run ticks every world, runs the adapters and presence sources, and serves HTTP until ctx
// is cancelled, then shuts down cleanly. It returns nil on cancel.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.HTTP.Addr)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()
	s.log.Info("questwright running", "addr", ln.Addr().String(), "worlds", len(s.worlds), "adapters", len(s.adapters))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for _, w := range s.worlds {
		wg.Go(func() { tickLoop(ctx, w.Game.Interval(), w.Game.Tick) })
		wg.Go(func() { _ = w.live.Run(ctx) })
		if w.activity != nil {
			wg.Go(func() { _ = w.activity.Run(ctx, w.chatSink()) })
		}
	}
	wg.Go(func() { _ = s.heartbeat.Run(ctx) })
	for _, na := range s.adapters {
		wg.Go(func() { s.supervise(ctx, na.name, na.a) })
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
