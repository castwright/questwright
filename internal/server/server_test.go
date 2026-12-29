package server

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
)

// A console world with no real chat tells all; one with a chat, or that says what
// it wants, is left alone.
func TestConsoleHearsEverythingUnlessAChatIsBound(t *testing.T) {
	for name, tc := range map[string]struct {
		world WorldConfig
		want  string
	}{
		"nobody else":  {WorldConfig{}, "all"},
		"set already":  {WorldConfig{Announce: "none"}, "none"},
		"a chat bound": {WorldConfig{Channels: []ChannelBinding{{Network: "tw", Channel: "ann"}}}, ""},
	} {
		cfg := testConfig("stream", "stream")
		cfg.Worlds[0].Announce, cfg.Worlds[0].Channels = tc.world.Announce, tc.world.Channels
		if len(tc.world.Channels) > 0 {
			cfg.Adapters = []AdapterConfig{{Name: "tw", Type: "twitch"}}
		}
		if _, err := AddConsole(cfg, NewConsole(strings.NewReader(""), io.Discard, "hero", "default")); err != nil {
			t.Fatal(err)
		}
		if got := cfg.Worlds[0].Announce; got != tc.want {
			t.Errorf("%s: announce = %q, want %q", name, got, tc.want)
		}
		if got := cfg.Worlds[1].Announce; got != "" {
			t.Errorf("%s: the other world changed too, to %q", name, got)
		}
	}
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestTickLoopStopsOnCancel(t *testing.T) {
	var ticks atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		tickLoop(ctx, time.Millisecond, func() { ticks.Add(1) })
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for ticks.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("tick loop never ticked")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("tick loop didn't stop on cancel")
	}
	n := ticks.Load()
	time.Sleep(10 * time.Millisecond)
	if ticks.Load() != n {
		t.Fatal("tick loop kept ticking after it returned")
	}
}

func testConfig(rulesets ...string) *Config {
	cfg := &Config{Store: StoreConfig{Memory: true}, HTTP: HTTPConfig{Addr: "127.0.0.1:0"}}
	cfg.Presence.ChatActivityWindow = Duration(time.Minute)
	ids := []string{"default", "other"}
	for i, r := range rulesets {
		cfg.Worlds = append(cfg.Worlds, WorldConfig{
			ID: ids[i], Ruleset: r,
			Interval: Duration(5 * time.Millisecond), BaseTTL: Duration(5 * time.Millisecond),
			QuestInterval: Duration(time.Hour), QuestDuration: Duration(time.Hour),
		})
	}
	return cfg
}

// !rpg help links this world's own guide once we know our address.
func TestHelpLinksTheWorldsGuide(t *testing.T) {
	cfg, err := Parse([]byte("store: memory\nhttp:\n  public_url: \"https://game.example/\"\nworlds:\n  - id: alpha\n"))
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer // no adapters, so replies are logged
	srv, err := New(cfg, nil, slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.Deliver("alpha", chat.Message{Network: "net", Channel: "#c", Nick: "alice", Text: "!rpg help"})
	if want := "https://game.example/w/alpha/#help"; !strings.Contains(log.String(), want) {
		t.Fatalf("help never linked %s:\n%s", want, log.String())
	}
}

// No Redis means no start: running without the saved world would save over it.
func TestWontStartWithoutItsStore(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens there now
	cfg, err := Parse([]byte("store:\n  redis_addr: \"" + addr + "\"\nworlds:\n  - id: alpha\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, nil, quietLog()); err == nil || !strings.Contains(err.Error(), "alpha: can't read the store") {
		t.Fatalf("err = %v; want it to say the store can't be read", err)
	}
}

func TestHandlerMountsWorldsAndHealthz(t *testing.T) {
	srv, err := New(testConfig("classic", "stream"), nil, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	h := srv.Handler()
	for path, want := range map[string]int{
		"/":                         http.StatusOK,
		"/healthz":                  http.StatusOK,
		"/w/default/":               http.StatusOK,
		"/w/default/static/main.js": http.StatusOK,
		"/w/default/nope":           http.StatusNotFound,
		"/w/default/api/world":      http.StatusOK,
		"/w/other/api/world":        http.StatusOK,
		"/w/nope/api/world":         http.StatusNotFound,
		"/w/other/classic/":         http.StatusNotFound, // the old dashboard, gone
		"/w/nope/":                  http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("GET %s = %d; want %d", path, rec.Code, want)
		}
	}
}

func TestWorldsGetTheirRulesets(t *testing.T) {
	srv, err := New(testConfig("classic", "stream"), nil, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if got := srv.World("default").Game.Ruleset().Name(); got != "classic" {
		t.Errorf("default ruleset = %s", got)
	}
	if got := srv.World("other").Game.Ruleset().Name(); got != "stream" {
		t.Errorf("other ruleset = %s", got)
	}
	if srv.World("missing") != nil {
		t.Error("World(missing) should be nil")
	}
}

// syncBuffer is a bytes.Buffer safe for one writer and a polling reader.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// End to end: a console player enrolls in a stream world, chats, levels up,
// and shows up on that world's leaderboard — the Phase 1 acceptance harness.
func TestConsolePlaysAStreamWorld(t *testing.T) {
	out := &syncBuffer{}
	inR, inW := io.Pipe()
	con := NewConsole(inR, out, "hero", "default")

	cfg := testConfig("stream")
	types, err := AddConsole(cfg, con)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- srv.Run(ctx) }()

	_, _ = io.WriteString(inW, "!rpg\n")
	waitFor(t, "enrollment", func() bool { return strings.Contains(out.String(), "welcome to the grind") })
	_, _ = io.WriteString(inW, "gg chat, what a run\n")
	waitFor(t, "a level-up", func() bool { return strings.Contains(out.String(), "attained level") })
	if strings.Contains(out.String(), "broke the silence") {
		t.Fatalf("a stream world penalized chat:\n%s", out.String())
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/w/default/api/boards")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), `"name":"hero"`) {
		t.Fatalf("/w/default/api/boards doesn't show the hero:\n%s", body)
	}

	cancel()
	_ = inW.Close()
	if err := <-runDone; err != nil {
		t.Fatalf("Run = %v; want nil on cancel", err)
	}
}
