package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/presence"
)

// fakeAdapter records what it's told to send and hands its hub to the test.
// It fails its first `fails` runs, and panics on the first if panicky is set.
type fakeAdapter struct {
	fails   atomic.Int32
	panicky atomic.Bool
	runs    atomic.Int32
	hubs    chan adapter.Hub

	mu   sync.Mutex
	said []string
}

func newFake() *fakeAdapter { return &fakeAdapter{hubs: make(chan adapter.Hub, 8)} }

func (f *fakeAdapter) Run(ctx context.Context, hub adapter.Hub) error {
	f.runs.Add(1)
	if f.panicky.CompareAndSwap(true, false) {
		panic("adapter blew up")
	}
	if f.fails.Load() > 0 {
		f.fails.Add(-1)
		return errors.New("connection refused")
	}
	f.hubs <- hub
	<-ctx.Done()
	return nil
}

func (f *fakeAdapter) Say(network, target, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.said = append(f.said, network+" "+target+" "+text)
}

func (f *fakeAdapter) Action(network, target, text string) { f.Say(network, target, "* "+text) }

func (f *fakeAdapter) saidTo(target string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, l := range f.said {
		if strings.Contains(l, " "+target+" ") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

func fakeTypes(fakes map[string]*fakeAdapter) adapter.Types {
	return adapter.Types{"fake": func(name string, decode func(any) error, _ *slog.Logger) (adapter.Adapter, error) {
		if err := decode(nil); err != nil {
			return nil, err
		}
		f := fakes[name]
		if f == nil {
			return nil, fmt.Errorf("no fake for %s", name)
		}
		return f, nil
	}}
}

// startServer runs srv until the test ends.
func startServer(t *testing.T, srv *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
		_ = srv.Close()
	})
}

func hubOf(t *testing.T, f *fakeAdapter) adapter.Hub {
	t.Helper()
	select {
	case h := <-f.hubs:
		return h
	case <-time.After(5 * time.Second):
		t.Fatal("adapter never ran")
		return nil
	}
}

// publicView is what a world tells anyone who asks: its leaderboard, who's
// online, the map and the feed.
func publicView(t *testing.T, srv *Server, world string) string {
	t.Helper()
	var out strings.Builder
	for _, path := range []string{"boards", "world"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/w/"+world+"/api/"+path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s's %s = %d", world, path, rec.Code)
		}
		out.WriteString(rec.Body.String())
	}
	return out.String()
}

// Two worlds on two channels of one network: each line lands in its own
// world, replies go back out through the adapter, and an unbound channel is
// ignored. Channel matching ignores case.
func TestAdapterRoutesByChannel(t *testing.T) {
	cfg := testConfig("stream", "stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "fake"}}
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "net", Channel: "#a"}}
	cfg.Worlds[1].Channels = []ChannelBinding{{Network: "net", Channel: "#B"}}
	fake := newFake()
	srv, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"net": fake}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	startServer(t, srv)
	hub := hubOf(t, fake)

	hub.Deliver(chat.Message{Channel: "#a", Nick: "alice", Text: "!rpg"})
	hub.Deliver(chat.Message{Channel: "#b", Nick: "bob", Text: "!rpg"})
	hub.Deliver(chat.Message{Channel: "#c", Nick: "carol", Text: "!rpg"})

	waitFor(t, "alice's welcome on #a", func() bool { return strings.Contains(fake.saidTo("#a"), "net #a") })
	waitFor(t, "bob's welcome on #b", func() bool { return fake.saidTo("#b") != "" })

	def, other := publicView(t, srv, "default"), publicView(t, srv, "other")
	if !strings.Contains(def, "alice") || strings.Contains(def, "bob") {
		t.Errorf("world default should have alice only")
	}
	if !strings.Contains(other, "bob") || strings.Contains(other, "alice") {
		t.Errorf("world other should have bob only")
	}
	if strings.Contains(def+other, "carol") || fake.saidTo("#c") != "" {
		t.Errorf("a line from an unbound channel reached a world")
	}
}

// page_only in the config keeps the bot out of one channel's chat, both ways. The
// world's other channel carries on, and the stream still counts.
func TestPageOnlyFromTheConfig(t *testing.T) {
	cfg, err := Parse([]byte(`
store: memory
adapters:
  - {name: tw, type: twitch}
  - {name: yt, type: youtube}
worlds:
  - id: a
    ruleset: stream
    channels:
      - {network: tw, channel: ann}
      - {network: yt, channel: UCann, page_only: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	tw, yt := newFake(), newFake()
	types := fakeTypes(map[string]*fakeAdapter{"tw": tw, "yt": yt})
	types["twitch"], types["youtube"] = types["fake"], types["fake"]
	srv, err := New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	startServer(t, srv)
	twitch, youtube := hubOf(t, tw), hubOf(t, yt)
	if twitch.PageOnly("ann") || !youtube.PageOnly("UCann") {
		t.Errorf("page-only: Twitch %v, YouTube %v; want YouTube alone", twitch.PageOnly("ann"), youtube.PageOnly("UCann"))
	}

	youtube.Deliver(chat.Message{Channel: "UCann", Nick: "yve", Text: "!rpg"})
	twitch.Deliver(chat.Message{Channel: "ann", Nick: "tia", Text: "!rpg"})
	waitFor(t, "tia's welcome on Twitch", func() bool { return tw.saidTo("ann") != "" })
	say := boundSender{s: srv, w: srv.World("a")}
	say.Say("yt", "UCann", "news")
	say.Say("tw", "ann", "news")
	waitFor(t, "the news on Twitch", func() bool { return strings.Contains(tw.saidTo("ann"), "news") })
	if got := yt.saidTo("UCann"); got != "" {
		t.Errorf("said on YouTube: %s", got)
	}
	if strings.Contains(publicView(t, srv, "a"), "yve") {
		t.Error("it read the YouTube chat")
	}
	youtube.Live("UCann", true)
	if !srv.World("a").watch.onAir(bindingKey("yt", "UCann")) {
		t.Error("it doesn't know the YouTube stream is on")
	}
}

// A stream event goes to the world bound to its channel and nowhere else.
func TestAdapterRoutesStreamEvents(t *testing.T) {
	cfg := testConfig("stream", "stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "fake"}}
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "net", Channel: "#a"}}
	cfg.Worlds[1].Channels = []ChannelBinding{{Network: "net", Channel: "#b"}}
	fake := newFake()
	srv, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"net": fake}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	startServer(t, srv)
	hub := hubOf(t, fake)

	// A raid needs someone online to fight, so put a hero in each world.
	hub.Deliver(chat.Message{Channel: "#a", Nick: "alice", Text: "!rpg"})
	hub.Deliver(chat.Message{Channel: "#b", Nick: "bob", Text: "!rpg"})
	waitFor(t, "both welcomes", func() bool { return fake.saidTo("#a") != "" && fake.saidTo("#b") != "" })

	hub.StreamEvent(game.StreamEvent{Kind: game.Raid, Channel: "#a", Actor: "raider", Count: 10})

	ctx := context.Background()
	if b, _ := game.ReadWorldBoss(ctx, srv.World("default").Store); b == nil {
		t.Error("the raid on #a should raise a boss in world default")
	}
	if b, _ := game.ReadWorldBoss(ctx, srv.World("other").Store); b != nil {
		t.Error("the raid on #a leaked into world other")
	}
}

// A private message has no channel to route by; it goes to the adapter's
// first bound world.
func TestPrivateMessageGoesToFirstBoundWorld(t *testing.T) {
	cfg := testConfig("stream", "stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "fake"}}
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "net", Channel: "#a"}}
	cfg.Worlds[1].Channels = []ChannelBinding{{Network: "net", Channel: "#b"}}
	srv, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"net": newFake()}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if w := srv.route("net", chat.Message{Channel: "dave", Nick: "dave", Private: true}); w == nil || w.ID != "default" {
		t.Fatalf("private message routed to %v; want default", w)
	}
	if w := srv.route("net", chat.Message{Channel: "#B", Nick: "dave"}); w == nil || w.ID != "other" {
		t.Fatalf("#B routed to %v; want other", w)
	}
	if w := srv.route("elsewhere", chat.Message{Channel: "#a"}); w != nil {
		t.Fatalf("a channel on another network routed to %s", w.ID)
	}
}

type recordingSink struct{ calls []string }

func (r *recordingSink) Present(network, nick, account, channel string) {
	r.calls = append(r.calls, "present "+network+" "+nick+" "+account+" "+channel)
}

func (r *recordingSink) Absent(network, nick, _ string, reason presence.AbsentReason) {
	r.calls = append(r.calls, "absent "+network+" "+nick+" "+reason.String())
}

// The presence sink a hub hands out stamps the adapter's name as the network.
func TestPresenceSinkStampsNetwork(t *testing.T) {
	rec := &recordingSink{}
	s := networkSink{sink: rec, network: "libera"}
	s.Present("whatever", "alice", "acct", "#a")
	s.Absent("", "alice", "", presence.Quit)
	want := "present libera alice acct #a\nabsent libera alice quit"
	if got := strings.Join(rec.calls, "\n"); got != want {
		t.Fatalf("calls =\n%s\nwant\n%s", got, want)
	}
	// An unbound channel's sink swallows everything.
	nopSink{}.Present("n", "x", "", "#c")
	nopSink{}.Absent("n", "x", "", presence.Part)
}

// One adapter failing — erroring, even panicking — is restarted with backoff,
// and another adapter keeps delivering the whole time.
func TestFailingAdapterRestartsWhileOthersDeliver(t *testing.T) {
	cfg := testConfig("stream")
	cfg.Adapters = []AdapterConfig{{Name: "good", Type: "fake"}, {Name: "flaky", Type: "fake"}}
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "good", Channel: "#g"}, {Network: "flaky", Channel: "#f"}}
	good, flaky := newFake(), newFake()
	flaky.panicky.Store(true)
	flaky.fails.Store(2)
	srv, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"good": good, "flaky": flaky}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	srv.restartBase, srv.restartMax = time.Millisecond, 4*time.Millisecond
	startServer(t, srv)

	goodHub := hubOf(t, good)
	goodHub.Deliver(chat.Message{Channel: "#g", Nick: "alice", Text: "!rpg"})
	waitFor(t, "good adapter's reply", func() bool { return good.saidTo("#g") != "" })

	flakyHub := hubOf(t, flaky) // only once it survives a panic and two errors
	if n := flaky.runs.Load(); n != 4 {
		t.Errorf("flaky ran %d times; want 4 (panic, 2 errors, success)", n)
	}
	flakyHub.Deliver(chat.Message{Channel: "#f", Nick: "bob", Text: "!rpg"})
	waitFor(t, "flaky adapter's reply after restarts", func() bool { return flaky.saidTo("#f") != "" })
	if good.runs.Load() != 1 {
		t.Errorf("the good adapter was restarted (%d runs)", good.runs.Load())
	}
}

func TestBackoffDoublesToMax(t *testing.T) {
	d := time.Second
	var got []time.Duration
	for range 8 {
		got = append(got, d)
		d = nextBackoff(d, time.Minute)
	}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
	for i := range want {
		if got[i] != want[i]*time.Second {
			t.Fatalf("backoff sequence = %v", got)
		}
	}
}

func TestUnknownAdapterTypeFailsNew(t *testing.T) {
	cfg := testConfig("stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "carrier-pigeon"}}
	_, err := New(cfg, fakeTypes(nil), quietLog())
	if err == nil || !strings.Contains(err.Error(), "carrier-pigeon") {
		t.Fatalf("New error = %v; want it to name the unknown type", err)
	}
}

// Replies to a network with no adapter are logged, not lost silently or
// panicked on; notices fall back to Say when the adapter has none.
func TestRouterFallbacks(t *testing.T) {
	fake := newFake()
	r := &router{adapters: map[string]adapter.Adapter{"net": fake}, fallback: logSender{log: quietLog()}}
	r.Notice("net", "alice", "psst")
	r.Say("nowhere", "#x", "into the void")
	if got := fake.saidTo("alice"); !strings.Contains(got, "psst") {
		t.Fatalf("notice didn't fall back to Say: %q", got)
	}
}

// Channels lists an adapter's bound channels as configured; Rename follows a
// player to their new nick in every world on the network.
func TestHubChannelsAndRename(t *testing.T) {
	cfg := testConfig("classic", "stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "fake"}}
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "net", Channel: "#Idle"}, {Network: "net", Channel: "#idle2"}}
	cfg.Worlds[1].Channels = []ChannelBinding{{Network: "net", Channel: "#stream"}}
	fake := newFake()
	srv, err := New(cfg, fakeTypes(map[string]*fakeAdapter{"net": fake}), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	startServer(t, srv)
	hub := hubOf(t, fake)

	if got := strings.Join(hub.Channels(), " "); got != "#Idle #idle2 #stream" {
		t.Errorf("Channels = %q", got)
	}
	hub.Deliver(chat.Message{Channel: "#Idle", Nick: "alice", Text: "!rpg"})
	waitFor(t, "welcome", func() bool { return fake.saidTo("#Idle") != "" })
	hub.Rename("alice", "alicia")
	hub.Deliver(chat.Message{Channel: "#Idle", Nick: "alicia", Text: "!rpg who"})
	waitFor(t, "who list", func() bool { return strings.Contains(fake.saidTo("#Idle"), "alicia") })
}

// hookAdapter is a fake adapter a platform calls back over HTTP.
type hookAdapter struct{ *fakeAdapter }

func (hookAdapter) Webhook() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hooked") })
}

// An adapter with a webhook is mounted at /hooks/<its name>; others aren't.
func TestWebhooksMounted(t *testing.T) {
	cfg := testConfig("stream")
	cfg.Adapters = []AdapterConfig{{Name: "kicky", Type: "hook"}, {Name: "plain", Type: "fake"}}
	types := fakeTypes(map[string]*fakeAdapter{"plain": newFake()})
	types["hook"] = func(string, func(any) error, *slog.Logger) (adapter.Adapter, error) {
		return hookAdapter{newFake()}, nil
	}
	srv, err := New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	for path, want := range map[string]int{"/hooks/kicky": 200, "/hooks/plain": 404} {
		resp, err := http.Post(ts.URL+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("POST %s = %d; want %d", path, resp.StatusCode, want)
		}
	}
}
