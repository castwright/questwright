package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/alert"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/front"
	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/pack"
	"github.com/castwright/questwright/internal/play"
	"github.com/castwright/questwright/internal/publicapi"
	"github.com/castwright/questwright/internal/studio"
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
	handler  http.Handler       // everything under /w/<id>/
	sprites  *pack.Pack         // what its heroes look like in fights; nil for the built-in art

	streamToken string            // for stream overlays and tips; empty turns them off
	netPlatform map[string]string // network → adapter type

	fixed    bool   // the config's: its settings never change while we run
	open     bool   // streamers' channels can come and go: every world but the config's, and its shared one
	owner    string // whoever added it, if it isn't
	founder  string // the platform identity whose holder runs it, if anyone's; see owners.go
	tokens   atomic.Pointer[[]StreamToken]
	channels func() []worldChannel // where it plays right now

	calls   inflight           // calls inside that no one channel's binding counts
	stop    context.CancelFunc // ends running; nil until started
	running sync.WaitGroup
}

// start runs the world's own goroutines until ctx ends or stop is called.
func (w *World) start(ctx context.Context) {
	ctx, w.stop = context.WithCancel(ctx)
	w.running.Go(func() {
		tickLoop(ctx, w.Game.Interval(), func() {
			w.recount() // whose stream a channel is can change without anyone saying
			w.Game.Tick()
		})
	})
	w.running.Go(func() { _ = w.live.Run(ctx) })
	if w.activity != nil {
		w.running.Go(func() { _ = w.activity.Run(ctx, w.chatSink()) })
	}
}

// Server runs every world and every chat adapter feeding them. See topology.go
// for how worlds come and go while it does.
type Server struct {
	cfg  *Config
	log  *slog.Logger
	base store.Store
	out  *router // every reply, by the adapter its network names

	topo atomic.Pointer[topology]

	turn       chan struct{}              // held by the one change being made
	stored     []WorldSpec                // the worlds under worldsKey; only touch it in a turn
	past       []string                   // the IDs under worldsKey of worlds that were removed; likewise
	configured []string                   // the IDs of every world the config has ever had; set at start
	founders   map[string]string          // removed world → who it was made for; likewise
	leaving    map[string]<-chan struct{} // removed worlds still finishing, by ID; likewise

	mu     sync.Mutex
	runCtx context.Context // set while Run is; new worlds start under it
	worlds sync.WaitGroup  // every world Run started, until it has stopped; added to under mu, while runCtx is set

	adapters  []namedAdapter
	platforms map[string]string // adapter name → its type

	restartBase, restartMax time.Duration

	vault     *connections.Vault              // nil without connections configured
	providers map[string]connections.Provider // adapter name → its OAuth app
	flow      *connections.Flow

	revoked sync.Map // hash of a stream token that's being taken out of the store → revocation

	people   *account.Manager   // knows whose platform identities are whose; see owners.go
	accounts []*account.Manager // every account front end, all over the one global store
	login    *login.Service     // nil without login configured
	alerts   *alert.Discord     // nil if nobody asked for them
	studio   *studio.Service    // nil without connections. It only serves /studio with enrollment on

	heartbeat *presence.Heartbeat // open game tabs, across every world
	roster    roster              // who has a hero in which world
}

type namedAdapter struct {
	name    string
	a       adapter.Adapter
	restart chan struct{} // asks for a fresh run, for an adapter that can't Rebind
}

// New opens the store, builds every adapter in cfg from types, and builds
// every world: the config's, then the ones added while an earlier run was up.
// Replies go out through the adapter named by their network; replies for a
// network with no adapter are logged.
func New(cfg *Config, types adapter.Types, log *slog.Logger) (*Server, error) {
	base, err := openStore(cfg.Store)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	s, err := newServer(cfg, types, log, base)
	if err != nil {
		_ = base.Close()
		return nil, err
	}
	return s, nil
}

func newServer(cfg *Config, types adapter.Types, log *slog.Logger, base store.Store) (*Server, error) {
	s := &Server{
		cfg: cfg, log: log, base: base, platforms: cfg.adapterTypes(),
		turn: make(chan struct{}, 1), leaving: map[string]<-chan struct{}{},
		restartBase: defaultRestartBase, restartMax: defaultRestartMax,
		heartbeat: presence.NewHeartbeat(time.Now),
	}
	s.people = newPeople(base, log)
	t := newTopology(nil, nil)
	s.topo.Store(t)
	if err := s.setupConnections(); err != nil {
		return nil, err
	}
	out := &router{adapters: map[string]adapter.Adapter{}, fallback: logSender{log: log}}
	s.out = out
	for i := range cfg.Adapters {
		ac := &cfg.Adapters[i]
		f := types[ac.Type]
		if f == nil {
			return nil, fmt.Errorf("adapter %s: unknown type %q", ac.Name, ac.Type)
		}
		a, err := f(ac.Name, ac.Decode, log.With("adapter", ac.Name))
		if err != nil {
			return nil, fmt.Errorf("adapter %s: %w", ac.Name, err)
		}
		if r, ok := a.(adapter.Rememberer); ok {
			r.Remember(adapterMemory{s: base, prefix: "adapter:" + ac.Name + ":"})
		}
		out.adapters[ac.Name] = a
		s.adapters = append(s.adapters, namedAdapter{name: ac.Name, a: a, restart: make(chan struct{}, 1)})
	}
	if err := s.setupLogin(); err != nil {
		return nil, err
	}
	streamTokens := map[string]string{} // token → its world
	for _, wc := range cfg.Worlds {
		w, err := s.newWorld(wc, true, streamTokens)
		if err != nil {
			return nil, err
		}
		s.accounts = append(s.accounts, w.accounts)
		s.watchTabs(w)
		cs := make([]ChannelSpec, len(wc.Channels))
		for i, b := range wc.Channels {
			cs[i] = ChannelSpec{Network: b.Network, Channel: b.Channel, PageOnly: b.PageOnly}
		}
		bs := s.bind(w, cs)
		for _, b := range bs {
			b.fixed = true
		}
		t = t.with(w, bs)
	}
	t, err := s.loadWorlds(context.Background(), t)
	if err != nil {
		return nil, err
	}
	s.publish(t, nil)
	for _, w := range t.worlds {
		s.retireMerged(w)
	}
	if err := s.setupStudio(context.Background()); err != nil {
		return nil, err
	}
	return s, nil
}

// newWorld builds a world over whatever the store has under its ID. Nothing
// knows about it yet, and it isn't running. fixed is for the config's worlds.
func (s *Server) newWorld(wc WorldConfig, fixed bool, streamTokens map[string]string) (*World, error) {
	rules, err := game.RulesetByName(wc.Ruleset)
	if err != nil {
		return nil, fmt.Errorf("world %s: %w", wc.ID, err)
	}
	announce, err := game.AnnounceByName(wc.Announce, rules)
	if err != nil {
		return nil, fmt.Errorf("world %s: %w", wc.ID, err)
	}
	open := !fixed || wc.ID == s.cfg.Network.SharedWorld
	w := &World{ID: wc.ID, Store: store.Scoped(s.base, wc.ID), netPlatform: s.platforms, fixed: fixed, open: open}
	w.channels = func() []worldChannel { return s.topo.Load().played[w] }
	// Accounts are global (the unscoped store); each world gets its own
	// account front end only so replies go out through that world's sender.
	w.accounts = s.newAccounts()
	var out Sender = s.out
	if open {
		out = boundSender{s: s, w: w}
	}
	log := s.log.With("world", wc.ID)
	g := game.New(w.Store, out, w.accounts.Resolve,
		wc.Interval.D(), wc.BaseTTL.D(), wc.QuestInterval.D(), wc.QuestDuration.D(), log)
	if err := g.LoadErr(); err != nil {
		return nil, fmt.Errorf("world %s: can't read the store: %w", wc.ID, err)
	}
	w.Game = g
	shared := func(network string) bool { return platformsWithSharedNicks[s.platforms[network]] }
	g.SetRuleset(rules)
	g.SetAnnounce(announce)
	g.SetSharedNicks(shared)
	if len(wc.Admins) > 0 {
		g.SetAuthz(adminCheck(wc.Admins, s.platforms))
	}
	if s.cfg.HTTP.PublicURL != "" {
		g.SetGuide(strings.TrimRight(s.cfg.HTTP.PublicURL, "/") + "/w/" + wc.ID + "/#help")
	}
	streaming := rules.Name() == "stream"
	if streaming || open {
		w.present = presence.NewUnion(g)
		w.present.Shared, w.present.Follow = shared, open
	}
	if streaming { // in classic, talking costs you: that you have to ask for
		g.SetPlays(func(key string) bool { return s.roster.playsOutside(w, key, s.topo.Load) })
		w.activity = presence.NewActivity(s.cfg.Presence.ChatActivityWindow.D(), time.Now)
		w.activity.Shared, w.activity.Follow = shared, open
		w.watch = newWatch(wc, s.platforms)
		w.watch.channels, w.watch.shared = w.channels, open
		w.present.Counts = w.watch.counts
		w.present.Met = g.Present // it has a hero for whoever plays elsewhere, and RequireTab keeps them offline
		g.RequireTab(func(network, channel string) bool {
			return w.watch.needsChatters(network) || !w.watch.counts(network, channel)
		})
	}
	if open {
		g.SetStreams(func(network, channel string) string {
			if b := s.topo.Load().bindings[bindingKey(network, channel)]; b != nil && b.w == w {
				return b.stream()
			}
			return ""
		})
	}
	if err := w.setupOverlay(wc, streamTokens); err != nil {
		return nil, err
	}
	lc := live.Config{
		World: w.ID, Store: w.Store, Game: g, Viewer: s.viewer(), Beat: s.heartbeat.Beat,
		Stream: w.streamInfo, TrustForwarded: s.cfg.HTTP.TrustForwarded, Log: log,
		StreamToken: w.streamToken, Chatters: w.chatters, Tip: w.tip,
		GoingLive: func() int { return s.goingLive(w.channels()) },
		NoAdmins:  len(wc.Admins) == 0,
	}
	if open {
		lc.Streamer = func(ctx context.Context, token string) (live.Streamer, bool, error) { return s.streamer(ctx, w, token) }
		lc.StreamToken = "" // streamer knows the config's one too, and who it's for
	}
	if w.watch != nil {
		lc.Enlist = w.enlist
	}
	if wc.SpritePack != "" {
		var err error
		if w.sprites, err = pack.Load(wc.SpritePack, heroLooks()); err != nil {
			log.Error("sprite pack skipped: heroes keep the built-in art", "world", w.ID, "pack", wc.SpritePack, "err", err)
		}
	}
	w.live = live.New(lc)
	w.handler = w.pages()
	return w, nil
}

// watchTabs lets heartbeats into w. It's the last step before w goes live.
func (s *Server) watchTabs(w *World) {
	if w.watch != nil {
		s.heartbeat.AddWorld(w.ID, tabSink{w}, w.gate)
	}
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
func (s *Server) World(id string) *World { return s.topo.Load().byID[id] }

// Deliver hands one chat message straight to a world, bypassing channel
// routing. Adapters go through their Hub instead.
func (s *Server) Deliver(world string, msg chat.Message) {
	w := s.World(world)
	if w == nil || !w.calls.do(func() { w.deliver(msg) }) {
		s.log.Warn("message for unknown world dropped", "world", world)
	}
}

// deliver runs account commands first, then presence, then the game.
func (w *World) deliver(msg chat.Message) {
	if w.accounts.Handle(msg) {
		return
	}
	w.sawLogin(msg)
	// The chat they typed in last is the one they're in, as far as activity knows.
	// Don't let an offline one take them out of a live one.
	if w.activity != nil && (w.watch.counts(msg.Network, msg.Channel) || !w.present.Present(msg.Network, msg.Nick, msg.Account)) {
		w.activity.Observe(msg)
	}
	w.Game.Handle(msg)
}

// pages is the world's part of the site: the play client, and its API.
func (w *World) pages() http.Handler {
	mux := http.NewServeMux()
	prefix := "/w/" + w.ID
	mux.Handle(prefix+"/", http.StripPrefix(prefix, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && !strings.HasPrefix(r.URL.Path, "/static/") {
			front.NotFound(rw, r)
			return
		}
		play.Handler(w.platforms()...).ServeHTTP(rw, r) // which players to allow changes with its channels
	})))
	api := http.StripPrefix(prefix, w.live.Handler())
	mux.Handle(prefix+"/api/", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Only this touches the heroes, so it's all that removing the world waits for.
		if !w.calls.do(func() { api.ServeHTTP(rw, r) }) {
			http.NotFound(rw, r)
		}
	}))
	mux.Handle(prefix+"/pack/", http.StripPrefix(prefix+"/pack", w.sprites.Handler()))
	return mux
}

// heroLooks are the avatars a sprite pack can have: one a class, and one for
// anybody without.
func heroLooks() []string {
	looks := []string{"adventurer"}
	for _, c := range game.Classes() {
		looks = append(looks, c.Name)
	}
	return looks
}

// serveWorld finds the world a request is for. It's looked up every time,
// because worlds come and go.
func (s *Server) serveWorld(rw http.ResponseWriter, r *http.Request) {
	w := s.World(r.PathValue("world"))
	if w == nil {
		front.NotFound(rw, r)
		return
	}
	w.handler.ServeHTTP(rw, r)
}

// Handler serves the front page at /, /healthz, and each world at /w/<id>/: the
// play client, and its API under api/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("/", s.front())
	mux.HandleFunc("/w/{world}/", s.serveWorld)
	if s.cfg.HTTP.PublicAPI {
		mux.Handle(publicapi.Prefix, s.publicAPI())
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
	if s.cfg.Network.on() {
		h := s.studio.Handler()
		mux.Handle("/studio", h)
		mux.Handle("/studio/", h)
	}
	return cutStalled(mux)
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
	s.log.Info("questwright running", "addr", ln.Addr().String(), "worlds", len(s.topo.Load().worlds), "adapters", len(s.adapters))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	s.mu.Lock()
	s.runCtx = ctx // worlds added from here on start themselves
	for _, w := range s.topo.Load().worlds {
		s.start(w)
	}
	s.mu.Unlock()
	wg.Go(func() { _ = s.heartbeat.Run(ctx) })
	wg.Go(func() { s.followOwners(ctx) })
	if s.alerts != nil {
		wg.Go(func() { s.alerts.Run(ctx) })
	}
	if s.studio != nil {
		wg.Go(func() { s.studio.Run(ctx) })
	}
	for _, na := range s.adapters {
		wg.Go(func() { s.supervise(ctx, na) })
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
	for _, w := range s.topo.Load().worlds {
		w.live.Close() // or the open pages would hold us up for all of that
	}
	_ = httpSrv.Shutdown(shutCtx)
	wg.Wait()
	s.mu.Lock()
	s.runCtx = nil
	s.mu.Unlock()
	s.worlds.Wait() // the removed ones too: the store closes next
	s.log.Info("questwright stopped")
	return runErr
}

// start runs w under Run. Caller holds s.mu, and s.runCtx is set.
func (s *Server) start(w *World) {
	w.start(s.runCtx)
	s.worlds.Go(w.running.Wait)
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
