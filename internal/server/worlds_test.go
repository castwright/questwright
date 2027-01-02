package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// rebinder is a fake adapter that follows its channels without a restart.
type rebinder struct {
	*fakeAdapter
	mu     sync.Mutex
	nudges []string
	told   []string // channels said to be going live
}

func (r *rebinder) Rebind(channel string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nudges = append(r.nudges, channel)
}

func (r *rebinder) nudged() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.nudges, " ")
}

// network is a server with one config world on net's #home, an adapter that
// can rebind (tw, a twitch), and one that can't (net).
type network struct {
	*Server
	net *fakeAdapter
	tw  *rebinder
}

func networkConfig(tweaks ...func(*Config)) *Config {
	cfg := testConfig("stream")
	cfg.Adapters = []AdapterConfig{{Name: "net", Type: "fake"}, {Name: "tw", Type: "twitch"}}
	cfg.Worlds[0].Channels = []ChannelBinding{{Network: "net", Channel: "#home"}}
	for _, tweak := range tweaks {
		tweak(cfg)
	}
	return cfg
}

func newNetwork(cfg *Config, log *slog.Logger, base store.Store) (*network, error) {
	n := &network{net: newFake(), tw: &rebinder{fakeAdapter: newFake()}}
	types := fakeTypes(map[string]*fakeAdapter{"net": n.net})
	types["twitch"] = func(string, func(any) error, *slog.Logger) (adapter.Adapter, error) { return n.tw, nil }
	var err error
	if base == nil {
		n.Server, err = New(cfg, types, log)
	} else {
		n.Server, err = newServer(cfg, types, log, base)
	}
	return n, err
}

func mustNetwork(t *testing.T, tweaks ...func(*Config)) *network {
	t.Helper()
	n, err := newNetwork(networkConfig(tweaks...), quietLog(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (n *network) hub(name string) *hub { return &hub{s: n.Server, name: name, log: quietLog()} }

func (n *network) get(path string) int {
	rec := httptest.NewRecorder()
	n.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code
}

func line(channel, nick, text string) chat.Message {
	return chat.Message{Channel: channel, Nick: nick, Account: "id-" + nick, Text: text}
}

// goLive puts Twitch channels on air.
func goLive(s *Server, channels ...string) {
	for _, c := range channels {
		(&hub{s: s, name: "tw", log: quietLog()}).Live(c, true)
	}
}

func tw(channels ...string) (out []ChannelSpec) {
	for _, c := range channels {
		out = append(out, ChannelSpec{Network: "tw", Channel: c, Owner: "acct-" + c})
	}
	return out
}

// slow makes a world whose clock never runs out during a test.
func slow(id string, cs ...ChannelSpec) WorldSpec {
	return WorldSpec{ID: id, Interval: time.Hour, BaseTTL: 1000 * time.Hour, QuestInterval: 1000 * time.Hour, Channels: cs}
}

func TestAddAndRemoveWorldWhileRunning(t *testing.T) {
	n := mustNetwork(t)
	startServer(t, n.Server)
	ctx := t.Context()
	hubOf(t, n.tw.fakeAdapter)
	if n.get("/w/ann/") != http.StatusNotFound {
		t.Fatal("ann's world is there before it was added")
	}
	spec := slow("ann", tw("ann")...)
	spec.Interval, spec.BaseTTL, spec.Owner = time.Second, time.Second, "acct-ann"
	must(t, n.AddWorld(ctx, spec))
	goLive(n.Server, "ann")
	if n.tw.nudged() != "ann" {
		t.Fatalf("nudged %q; want ann", n.tw.nudged())
	}
	if n.get("/w/ann/") != 200 || n.get("/w/ann/api/world") != 200 {
		t.Fatal("ann's pages aren't up")
	}
	n.hub("tw").Deliver(line("ANN", "viewer", "!rpg"))
	if !strings.Contains(n.tw.saidTo("ann")+n.tw.saidTo("ANN"), "welcome") {
		t.Fatal("no welcome in ann's chat")
	}
	first := n.World("ann")
	waitFor(t, "ann's world to tick", func() bool { l, _ := first.Game.HeroLevel("twitch|id-viewer"); return l > 0 })

	web := httptest.NewServer(n.Handler())
	defer web.Close()
	resp, err := http.Get(web.URL + "/w/ann/api/stream")
	must(t, err)
	defer resp.Body.Close()
	ended := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, resp.Body); close(ended) }()

	must(t, n.RemoveWorld(ctx, "ann"))
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("ann's event stream outlived the world")
	}
	if n.World("ann") != nil || n.get("/w/ann/api/world") != http.StatusNotFound {
		t.Fatal("ann's world is still up")
	}
	level, _ := first.Game.HeroLevel("twitch|id-viewer")
	said := len(n.tw.saidTo("ann"))
	n.hub("tw").Deliver(line("ann", "viewer", "!rpg"))
	time.Sleep(1200 * time.Millisecond) // more than a tick
	if l, _ := first.Game.HeroLevel("twitch|id-viewer"); l != level || len(n.tw.saidTo("ann")) != said {
		t.Fatal("a removed world is still playing")
	}

	must(t, n.AddWorld(ctx, spec))
	if l, ok := n.World("ann").Game.HeroLevel("twitch|id-viewer"); !ok || l != level {
		t.Fatalf("after adding it back, level = %d, %v; want %d", l, ok, level)
	}
	if n.World("default") == nil || n.net.runs.Load() != 1 {
		t.Error("another world or adapter was disturbed")
	}
}

func TestWhatCantChange(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	ctx := t.Context()
	must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
	bind := func(world, network, channel string) error {
		return n.Bind(ctx, world, ChannelSpec{Network: network, Channel: channel})
	}
	for name, c := range map[string]struct{ got, want error }{
		"add over the config":     {n.AddWorld(ctx, slow("default")), ErrWorldExists},
		"add twice":               {n.AddWorld(ctx, slow("ann")), ErrWorldExists},
		"add with a taken one":    {n.AddWorld(ctx, slow("bob", tw("bob", "Ann")...)), ErrChannelTaken},
		"add with one twice":      {n.AddWorld(ctx, slow("bob", tw("bob", "BOB")...)), ErrChannelTaken},
		"bad id":                  {n.AddWorld(ctx, slow("Bob!")), ErrBadWorld},
		"bad ruleset":             {n.AddWorld(ctx, WorldSpec{ID: "bob", Ruleset: "chess"}), ErrBadWorld},
		"strict classic":          {n.AddWorld(ctx, WorldSpec{ID: "bob", Ruleset: "classic", Strict: true}), ErrBadWorld},
		"negative interval":       {n.AddWorld(ctx, WorldSpec{ID: "bob", Interval: -1}), ErrBadWorld},
		"remove the config's":     {n.RemoveWorld(ctx, "default"), ErrConfigWorld},
		"remove nothing":          {n.RemoveWorld(ctx, "bob"), ErrNoWorld},
		"bind to the config's":    {bind("default", "tw", "bob"), ErrConfigWorld},
		"bind to nothing":         {bind("bob", "tw", "bob"), ErrNoWorld},
		"bind the config's":       {bind("ann", "net", "#HOME"), ErrChannelTaken},
		"bind twice":              {bind("ann", "tw", "ANN"), ErrChannelTaken},
		"bind to no adapter":      {bind("ann", "icq", "bob"), ErrBadWorld},
		"bind an injected line":   {bind("ann", "net", "#a\r\nQUIT"), ErrBadWorld},
		"bind two at once":        {bind("ann", "net", "#a,#b"), ErrBadWorld},
		"unbind the config's":     {n.Unbind(ctx, "default", "net", "#home"), ErrConfigWorld},
		"unbind what isn't bound": {n.Unbind(ctx, "ann", "tw", "bob"), ErrNotBound},
	} {
		if !errors.Is(c.got, c.want) {
			t.Errorf("%s: %v; want %v", name, c.got, c.want)
		}
	}
	if len(n.Worlds()) != 2 {
		t.Errorf("a refused change left something behind: %+v", n.Worlds())
	}
	if c, ok := n.Channel("tw", "ANN"); !ok || c.World != "ann" || c.Owner != "acct-ann" || c.FromConfig {
		t.Errorf("Channel = %+v, %v", c, ok)
	}
	if c, ok := n.Channel("net", "#home"); !ok || c.World != "default" || !c.FromConfig {
		t.Errorf("Channel = %+v, %v", c, ok)
	}
}

// Runtime worlds come back after a restart. What the config claims since then is
// the config's, and it's given back if the config lets go.
func TestStoredWorldsSurviveRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qw.db")
	ctx := t.Context()
	open := func(log *slog.Logger, tweaks ...func(*Config)) *network {
		t.Helper()
		n, err := newNetwork(networkConfig(append(tweaks, func(c *Config) { c.Store = StoreConfig{SQLitePath: path} })...), log, nil)
		must(t, err)
		return n
	}
	list := func(n *network) string {
		var out []string
		for _, w := range n.Worlds() {
			s := w.ID
			for _, c := range w.Channels {
				s += " " + c.Channel
			}
			out = append(out, s)
		}
		return strings.Join(out, "; ")
	}

	n := open(quietLog())
	must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
	must(t, n.AddWorld(ctx, slow("both", tw("bob", "cat")...)))
	must(t, n.Bind(ctx, "ann", tw("ann2")[0]))
	must(t, n.Unbind(ctx, "both", "tw", "bob"))
	must(t, n.AddWorld(ctx, slow("gone")))
	must(t, n.RemoveWorld(ctx, "gone"))
	n.hub("tw").Deliver(line("ann", "viewer", "!rpg"))
	const want = "default #home; ann ann ann2; both cat"
	if got := list(n); got != want {
		t.Fatalf("worlds = %q; want %q", got, want)
	}
	before := fmt.Sprint(n.Worlds())
	must(t, n.Close())

	n = open(quietLog())
	if got := fmt.Sprint(n.Worlds()); got != before {
		t.Fatalf("after a restart = %s; want %s", got, before)
	}
	if _, ok := n.World("ann").Game.HeroLevel("twitch|id-viewer"); !ok {
		t.Fatal("the hero in ann's world is gone")
	}
	must(t, n.Close())

	// The config takes the id "both" and the channel ann2.
	var log bytes.Buffer
	n = open(slog.New(slog.NewTextHandler(&log, nil)), func(c *Config) {
		c.Worlds = append(c.Worlds, WorldConfig{ID: "both", Ruleset: "classic", Channels: []ChannelBinding{{Network: "tw", Channel: "Ann2"}}})
	})
	if got := list(n); got != "default #home; both Ann2; ann ann" {
		t.Fatalf("with the config's claims = %q", got)
	}
	for _, want := range []string{"stored world skipped", "stored channel skipped"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log doesn't say %q:\n%s", want, log.String())
		}
	}
	must(t, n.AddWorld(ctx, slow("new"))) // a write now must keep what was skipped
	must(t, n.RemoveWorld(ctx, "new"))
	must(t, n.Close())

	n = open(quietLog())
	defer n.Close()
	if got := list(n); got != want {
		t.Fatalf("once the config let go = %q; want %q", got, want)
	}
}

// brokenStore fails reads or writes of the stored worlds.
type brokenStore struct {
	store.Store
	noRead, noWrite atomic.Bool
}

func (b *brokenStore) GetStr(ctx context.Context, key string) (string, error) {
	if key == worldsKey && b.noRead.Load() {
		return "", errors.New("disk on fire")
	}
	return b.Store.GetStr(ctx, key)
}

func (b *brokenStore) SetStr(ctx context.Context, key, value string) error {
	if key == worldsKey && b.noWrite.Load() {
		return errors.New("disk on fire")
	}
	return b.Store.SetStr(ctx, key, value)
}

func TestFailedSaveChangesNothing(t *testing.T) {
	st := &brokenStore{Store: store.NewMem()}
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	defer n.Close()
	ctx := t.Context()
	must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
	before, nudges := fmt.Sprint(n.Worlds()), n.tw.nudged()
	st.noWrite.Store(true)
	for name, err := range map[string]error{
		"add":    n.AddWorld(ctx, slow("bob", tw("bob")...)),
		"remove": n.RemoveWorld(ctx, "ann"),
		"bind":   n.Bind(ctx, "ann", tw("bob")[0]),
		"unbind": n.Unbind(ctx, "ann", "tw", "ann"),
	} {
		if err == nil || !strings.Contains(err.Error(), "disk on fire") {
			t.Errorf("%s = %v; want the store's error", name, err)
		}
	}
	if got := fmt.Sprint(n.Worlds()); got != before || n.tw.nudged() != nudges {
		t.Fatalf("a change that wasn't saved went live: %s", got)
	}
	if r := n.heartbeat.Beat(presence.Beat{World: "bob", Account: "a", Session: "s", Tab: "t"}); r.Reason != "unsupported" {
		t.Errorf("heartbeats know about a world that was never added: %+v", r)
	}
	st.noWrite.Store(false)
	must(t, n.AddWorld(ctx, slow("bob", tw("bob")...)))
}

func TestUnreadableWorldsStopTheStart(t *testing.T) {
	st := &brokenStore{Store: store.NewMem()}
	st.noRead.Store(true)
	if _, err := newNetwork(networkConfig(), quietLog(), st); err == nil || !strings.Contains(err.Error(), "stored worlds") {
		t.Errorf("unreadable: New = %v", err)
	}
	for _, blob := range []string{"{", `{"version":99}`} {
		mem := store.NewMem()
		must(t, mem.SetStr(t.Context(), worldsKey, blob))
		if _, err := newNetwork(networkConfig(), quietLog(), mem); err == nil || !strings.Contains(err.Error(), "stored worlds") {
			t.Errorf("%s: New = %v", blob, err)
		}
	}
}

// An adapter that can't rebind is run again, at once, and sees the new list.
func TestAdapterWithoutRebindRestarts(t *testing.T) {
	n := mustNetwork(t)
	n.restartBase = time.Hour // a restart that waited its backoff would never come
	startServer(t, n.Server)
	hubOf(t, n.net)
	hubOf(t, n.tw.fakeAdapter)
	must(t, n.AddWorld(t.Context(), slow("ann", ChannelSpec{Network: "net", Channel: "#ann"})))
	if got := strings.Join(hubOf(t, n.net).Channels(), " "); got != "#home #ann" {
		t.Errorf("channels on the new run = %q", got)
	}
	must(t, n.Unbind(t.Context(), "ann", "net", "#ann"))
	if got := strings.Join(hubOf(t, n.net).Channels(), " "); got != "#home" {
		t.Errorf("channels after unbinding = %q", got)
	}
	if n.tw.runs.Load() != 1 {
		t.Errorf("the other adapter ran %d times", n.tw.runs.Load())
	}
}

// Unbinding a channel takes the people who were only there offline, and leaves
// the ones another channel still has.
func TestUnbindClearsItsPeople(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	must(t, n.AddWorld(t.Context(), slow("w", tw("ann", "bob")...)))
	h, g := n.hub("tw"), n.World("w").Game
	goLive(n.Server, "ann", "bob")
	defer n.World("w").activity.Attach(n.World("w").chatSink())()
	ann, bob := h.Presence("ann"), h.Presence("bob")
	for _, who := range []string{"onlyann", "both", "talker"} {
		h.Deliver(line("ann", who, "!rpg"))
	}
	ann.Present("", "onlyann", "id-onlyann", "ann")
	ann.Present("", "both", "id-both", "ann")
	bob.Present("", "both", "id-both", "bob")
	if !n.World("w").watch.isLive() {
		t.Fatal("not live with ann on air")
	}

	must(t, n.Unbind(t.Context(), "w", "tw", "ann"))
	for who, want := range map[string]bool{"onlyann": false, "talker": false, "both": true} {
		if got := g.IsOnline("twitch|id-" + who); got != want {
			t.Errorf("%s online = %v; want %v", who, got, want)
		}
	}
	h.Live("bob", false)
	if n.World("w").watch.isLive() {
		t.Error("still live on a channel that's gone")
	}
	h.Live("bob", true)
	ann.Present("", "onlyann", "id-onlyann", "ann") // an adapter holding on to the old sink
	if g.IsOnline("twitch|id-onlyann") {
		t.Error("an unbound channel's sink still works")
	}
	bob.Present("", "onlyann", "id-onlyann", "bob")
	bob.Absent("", "onlyann", "", presence.Timeout)
	if g.IsOnline("twitch|id-onlyann") {
		t.Error("ann's channel still vouches for someone")
	}
}

// shared is one world with two streamers, ann and bob, each with a viewer.
func shared(t *testing.T, tweak func(*WorldSpec)) (*network, *World) {
	t.Helper()
	n := mustNetwork(t)
	t.Cleanup(func() { _ = n.Close() })
	spec := slow("shared", tw("ann", "bob")...)
	spec.Channels = append(spec.Channels, ChannelSpec{Network: "net", Channel: "#ann", Owner: "acct-ann"})
	if tweak != nil {
		tweak(&spec)
	}
	must(t, n.AddWorld(t.Context(), spec))
	n.hub("tw").Deliver(line("ann", "annfan", "!rpg"))
	n.hub("tw").Deliver(line("bob", "bobfan", "!rpg"))
	return n, n.World("shared")
}

// What happens on one streamer's channel is never talked about on the other's.
func TestSharedWorldKeepsStreamersApart(t *testing.T) {
	n, w := shared(t, nil)
	goLive(n.Server, "ann", "bob")
	n.hub("tw").Deliver(line("ann", "annfan", "!rpg"))
	n.hub("tw").Deliver(line("bob", "bobfan", "!rpg"))
	quiet := n.tw.saidTo("bob")
	h := n.hub("tw")
	for range 10 {
		h.StreamEvent(game.StreamEvent{Kind: game.Sub, Channel: "ann", Count: 1})
		h.StreamEvent(game.StreamEvent{Kind: game.Gift, Channel: "ann", Count: 5})
		h.StreamEvent(game.StreamEvent{Kind: game.Cheer, Channel: "ann", Amount: 500})
		h.StreamEvent(game.StreamEvent{Kind: game.Sub, Channel: "ann", Actor: "bobfan", Account: "id-bobfan", Count: 1})
	}
	h.StreamEvent(game.StreamEvent{Kind: game.Raid, Channel: "ann", Actor: "raider", Count: 10})
	if b, _ := game.ReadWorldBoss(t.Context(), w.Store); b == nil {
		t.Error("ann's raid raised no boss")
	}
	if got := strings.TrimPrefix(n.tw.saidTo("bob"), quiet); got != "" {
		t.Errorf("bob's chat heard about ann's stream:\n%s", got)
	}
	if !strings.Contains(n.tw.saidTo("ann"), "supply drop") {
		t.Error("ann's chat heard nothing")
	}
	// Ann's viewers on another platform are still ann's viewers.
	w.Game.Absent("tw", "annfan", "id-annfan", presence.Timeout)
	if h.s.World("shared").Game.StreamEvent(game.StreamEvent{Kind: game.Cheer, Network: "tw", Channel: "ann", Amount: 500}) {
		t.Error("with nobody of ann's here, her cheer still did something")
	}
	n.hub("net").Deliver(line("#ann", "ircfan", "!rpg"))
	if !w.Game.StreamEvent(game.StreamEvent{Kind: game.Cheer, Network: "tw", Channel: "ann", Amount: 500}) {
		t.Error("a cheer on ann's Twitch skipped her IRC viewer")
	}
	// Nor does the world speak where it doesn't play.
	boundSender{s: n.Server, w: w}.Say("net", "#home", "psst")
	if strings.Contains(n.net.saidTo("#home"), "psst") {
		t.Error("the shared world spoke in another world's channel")
	}
}

func TestSharedWorldLive(t *testing.T) {
	n, w := shared(t, nil)
	h := n.hub("tw")
	const viewer = "twitch|id-annfan"
	if why := w.gate(viewer); why != "offline" {
		t.Fatalf("nobody live: gate = %q", why)
	}
	h.Live("ann", true)
	if got := w.announceIn(viewer); got.channel != "ann" {
		t.Errorf("only ann is live, but news goes to %q", got.channel)
	}
	h.Live("bob", true)
	if got := w.announceIn(viewer); got.channel != "" {
		t.Errorf("both are live and we can't tell who they watch, but news goes to %q", got.channel)
	}
	h.Live("ann", false)
	if why := w.gate(viewer); why != "" {
		t.Errorf("ann stopped and bob is live: gate = %q", why)
	}
	if got := w.announceIn(viewer); got.channel != "bob" {
		t.Errorf("only bob is live, but news goes to %q", got.channel)
	}
	h.Live("bob", false)
	if why := w.gate(viewer); why != "offline" {
		t.Errorf("both over: gate = %q", why)
	}
}

// Strict in a shared world means being in the chat of someone who's live.
func TestSharedWorldStrict(t *testing.T) {
	n, w := shared(t, func(s *WorldSpec) { s.Strict = true })
	const viewer = "twitch|id-annfan"
	_, err := w.accounts.SignIn(t.Context(), viewer, "Ann Fan")
	must(t, err)
	h := n.hub("tw")
	if w.Game.IsOnline(viewer) {
		t.Fatal("chat alone put a viewer online in a strict world")
	}
	h.Presence("ann").Present("", "annfan", "id-annfan", "ann")
	h.Live("bob", true)
	if why := w.gate(viewer); why != "not_in_chat" {
		t.Errorf("in ann's chat with only bob live: gate = %q", why)
	}
	h.Live("ann", true)
	if why := w.gate(viewer); why != "" {
		t.Errorf("in ann's chat with ann live: gate = %q", why)
	}
	if got := w.announceIn(viewer); got.channel != "ann" {
		t.Errorf("both live and in ann's chat, but news goes to %q", got.channel)
	}
	must(t, n.Unbind(t.Context(), "shared", "tw", "ann"))
	if why := w.gate(viewer); why != "not_in_chat" {
		t.Errorf("ann left the world: gate = %q", why)
	}
}

// A runtime channel's grant is its own; a config world's old one still counts
// until there's a newer one.
func TestGrantsPerChannel(t *testing.T) {
	setConnEnv(t)
	srv := connServer(t, "memory", "https://unused.example")
	defer srv.Close()
	ctx := t.Context()
	h := &hub{s: srv, name: "tw", log: quietLog()}
	fresh := func(name string) connections.Token {
		return connections.Token{AccessToken: name, Expiry: time.Now().Add(time.Hour)}
	}
	grant := func(channel string) string {
		ts, err := h.ChannelGrant(ctx, channel)
		if err != nil {
			return err.Error()
		}
		tok, err := ts.Token()
		must(t, err)
		return tok.AccessToken
	}
	must(t, srv.PutChannelGrant(ctx, "tw", "ann", fresh("ann-1")))
	must(t, srv.AddWorld(ctx, slow("shared", tw("Ann", "bob")...)))
	must(t, srv.PutChannelGrant(ctx, "tw", "bob", fresh("bob-1")))
	if a, b := grant("ann"), grant("bob"); a != "ann-1" || b != "bob-1" {
		t.Fatalf("grants = %q, %q", a, b)
	}
	must(t, srv.DeleteChannelGrant(ctx, "tw", "ANN"))
	if got := grant("ann"); !strings.Contains(got, "needs reconnecting") {
		t.Errorf("a deleted grant = %q", got)
	}
	must(t, srv.vault.Put(ctx, connections.WorldKey("default", "tw"), fresh("old")))
	if got := grant("somestreamer"); got != "old" {
		t.Errorf("the per-world grant = %q", got)
	}
	must(t, srv.vault.Put(ctx, connections.ChannelKey("tw", "somestreamer"), fresh("newer")))
	if got := grant("somestreamer"); got != "newer" {
		t.Errorf("reconnected = %q", got)
	}
	// Deleting it doesn't dig up the old one, which another channel may be on.
	must(t, srv.DeleteChannelGrant(ctx, "tw", "SomeStreamer"))
	if got := grant("somestreamer"); !strings.Contains(got, "needs reconnecting") {
		t.Errorf("deleted, with an old per-world grant behind it = %q", got)
	}
	if _, ok, _ := srv.vault.Get(ctx, connections.WorldKey("default", "tw")); !ok {
		t.Error("the world's other channels lost the old grant")
	}
	must(t, srv.PutChannelGrant(ctx, "tw", "somestreamer", fresh("again")))
	if got := grant("somestreamer"); got != "again" {
		t.Errorf("connected again = %q", got)
	}
}

func TestChannelNames(t *testing.T) {
	s := &Server{platforms: map[string]string{"tw": "twitch", "k": "kick", "yt": "youtube", "dc": "discord", "net": "irc"}}
	for _, c := range []struct {
		network, channel string
		ok               bool
	}{
		{"tw", "Some_Streamer1", true}, {"tw", "bad!name", false}, {"tw", "#ann", false}, {"tw", "a-b", false},
		{"tw", strings.Repeat("a", 25), true}, {"tw", strings.Repeat("a", 26), false},
		{"k", "some-streamer_1", true}, {"k", "a/b", false}, {"k", "a?b", false},
		{"yt", "UCabcdefghijklmnopqrstu-", true}, {"yt", "@handle", false}, {"yt", "UCshort", false},
		{"dc", "123456789012345678", true}, {"dc", "general", false},
		{"net", "#ann", true}, {"net", "&local", true}, {"net", "+modeless", true}, {"net", "!12345safe", true},
		{"net", "0", false}, {"net", "ann", false}, {"net", "#", false}, {"net", "#a:b", false}, {"net", "#a\aQUIT", false},
	} {
		if err := s.checkChannel(ChannelSpec{Network: c.network, Channel: c.channel}); (err == nil) != c.ok {
			t.Errorf("%s %q: %v; ok should be %v", c.network, c.channel, err, c.ok)
		}
	}
}

// The store closes once Run returns, so a world removed just before still has to
// finish its tick first.
func TestRunWaitsForARemovedWorld(t *testing.T) {
	n := mustNetwork(t)
	must(t, n.AddWorld(t.Context(), slow("ann")))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ran, removed := make(chan struct{}), make(chan struct{})
	go func() { _ = n.Run(ctx); close(ran) }()
	hubOf(t, n.net)
	release, busy := make(chan struct{}), make(chan struct{})
	n.World("ann").running.Go(func() { close(busy); <-release }) // a tick in flight
	<-busy
	go func() { _ = n.RemoveWorld(context.Background(), "ann"); close(removed) }()
	waitFor(t, "ann's world to go", func() bool { return n.World("ann") == nil })
	cancel()
	select {
	case <-ran:
		t.Error("Run returned with a removed world still ticking")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	<-removed
	<-ran
}

// Everything at once: worlds and channels come and go while chat, stream
// events, presence, renames, private messages, heartbeats, pages, event
// streams, the public API and account links all carry on. It's for the race
// detector, and for deadlocks.
func TestEverythingAtOnce(t *testing.T) {
	n := mustNetwork(t, func(c *Config) { c.HTTP.PublicAPI = true })
	n.restartBase, n.restartMax = time.Millisecond, time.Millisecond
	startServer(t, n.Server)
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var wg sync.WaitGroup
	var changes, seen atomic.Int64
	forever := func(fn func(i int)) {
		wg.Go(func() {
			for i := 0; ctx.Err() == nil; i++ {
				fn(i)
			}
		})
	}
	drainHubs := func(f *fakeAdapter) { // restarted runs hand over a hub each
		wg.Go(func() {
			for {
				select {
				case <-f.hubs:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	drainHubs(n.net)
	drainHubs(n.tw.fakeAdapter)

	for _, id := range []string{"w0", "w1"} {
		spec := slow(id, ChannelSpec{Network: "tw", Channel: id + "_a", Owner: "a"}, ChannelSpec{Network: "net", Channel: "#" + id})
		spec.Interval, spec.BaseTTL = time.Second, time.Second
		extra := ChannelSpec{Network: "tw", Channel: id + "_b", Owner: "b"}
		forever(func(int) {
			for _, err := range []error{
				n.AddWorld(ctx, spec), n.Bind(ctx, id, extra),
				n.Unbind(ctx, id, "tw", id+"_a"), n.RemoveWorld(ctx, id),
			} {
				if err != nil && ctx.Err() == nil {
					t.Errorf("%s: %v", id, err)
				}
				changes.Add(1)
			}
		})
	}
	for _, id := range []string{"w0", "w1"} {
		for _, ch := range []string{id + "_a", id + "_b"} {
			h := n.hub("tw")
			forever(func(i int) {
				who := fmt.Sprintf("fan%d", i%7)
				h.Deliver(line(ch, who, "!rpg"))
				h.Deliver(line(ch, who, "hello"))
				h.Live(ch, i%3 != 0)
				h.StreamEvent(game.StreamEvent{Kind: game.Cheer, Channel: ch, Amount: 100})
				h.StreamEvent(game.StreamEvent{Kind: game.Raid, Channel: ch, Actor: "r", Count: 3})
				sink := h.Presence(ch)
				sink.Present("", who, "id-"+who, ch)
				sink.Absent("", who, "id-"+who, presence.AbsentReason(i%4))
				_ = h.Channels()
			})
		}
		forever(func(i int) {
			n.heartbeat.Beat(presence.Beat{World: id, Account: "twitch|id-fan1", Session: "s", Tab: fmt.Sprint(i)})
			n.heartbeat.Sweep()
		})
		forever(func(int) {
			for _, path := range []string{"/", "/api/world", "/api/boards"} {
				if n.get("/w/"+id+path) == http.StatusOK {
					seen.Add(1)
				}
			}
			if code := n.get("/api/v1/worlds/" + id); code != http.StatusOK && code != http.StatusNotFound && code != http.StatusTooManyRequests {
				t.Errorf("public API = %d", code)
			}
			n.get("/api/v1/worlds")
		})
		forever(func(int) { // an event stream that ends when its world does
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, web.URL+"/w/"+id+"/api/stream", nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
			}
			_ = resp.Body.Close()
		})
	}
	forever(func(i int) {
		n.hub("net").Deliver(chat.Message{Nick: "dave", Channel: "dave", Private: true, Text: "!whoami"})
		n.hub("net").Rename(fmt.Sprintf("n%d", i%3), fmt.Sprintf("n%d", (i+1)%3))
		n.hub("net").Deliver(line("#home", "homebody", "!rpg"))
		_, _ = worldHeroes{n.Server}.Heroes(ctx, "twitch|id-fan1")
		_ = worldHeroes{n.Server}.Retire(ctx, "twitch|id-fan2")
		_ = n.Worlds()
		_, _ = n.Channel("tw", "w0_a")
	})

	// Long enough to collide, and on a slow machine, until enough has happened.
	time.Sleep(2 * time.Second)
	for end := time.Now().Add(time.Minute); (changes.Load() < 20 || seen.Load() == 0) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("something is stuck")
	}
	if changes.Load() < 20 || seen.Load() == 0 {
		t.Errorf("only %d changes, and pages were up %d times: nothing was tested", changes.Load(), seen.Load())
	}
	t.Logf("%d changes, %d pages", changes.Load(), seen.Load())
	if n.World("default") == nil || n.get("/w/default/api/world") != http.StatusOK {
		t.Error("the config's world didn't make it")
	}
}
