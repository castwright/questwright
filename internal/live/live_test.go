package live

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/store"
)

type nopSender struct{}

func (nopSender) Say(_, _, _ string)    {}
func (nopSender) Action(_, _, _ string) {}

// testViewer signs a request in as the account in X-Test-Viewer, with the
// session in X-Test-Session (defaulting to the account).
func testViewer(r *http.Request) (Viewer, bool, error) {
	a := r.Header.Get("X-Test-Viewer")
	if a == "" {
		return Viewer{}, false, nil
	}
	s := r.Header.Get("X-Test-Session")
	if s == "" {
		s = a
	}
	return Viewer{Account: a, Session: s}, true, nil
}

type rig struct {
	g   *game.Manager
	api *API
	srv *httptest.Server
}

func newRig(t *testing.T, tweak func(*Config)) *rig {
	t.Helper()
	st := store.Scoped(store.NewMem(), store.DefaultWorld)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	// 1s tick and 1s base TTL: every tick levels every online hero.
	g := game.New(st, nopSender{}, nil, time.Second, time.Second, time.Hour, time.Hour, log)
	c := Config{Store: st, Game: g, Viewer: testViewer, Log: log}
	if tweak != nil {
		tweak(&c)
	}
	api := New(c)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = api.Run(ctx) }()
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(func() { srv.Close(); cancel() })
	return &rig{g: g, api: api, srv: srv}
}

func (r *rig) enroll(nick string) {
	r.g.Handle(chat.Message{Network: "net", Channel: "#chan", Nick: nick, Text: "!rpg"})
}

// id is what the API calls the hero under key.
func (r *rig) id(key string) string { return r.api.heroID(context.Background(), key) }

func (r *rig) get(t *testing.T, path, viewer string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, r.srv.URL+path, nil)
	if viewer != "" {
		req.Header.Set("X-Test-Viewer", viewer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

type sseFrame struct {
	id    uint64
	event string
	data  string
}

// stream opens /api/stream and returns its frames as they arrive.
func (r *rig) stream(t *testing.T, hdr map[string]string) (*http.Response, <-chan sseFrame) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, r.srv.URL+"/api/stream", nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan sseFrame, 256)
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		close(out)
		return resp, out
	}
	go func() {
		defer close(out)
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		var f sseFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if f.event != "" {
					out <- f
				}
				f = sseFrame{}
			case strings.HasPrefix(line, "id: "):
				f.id, _ = strconv.ParseUint(line[4:], 10, 64)
			case strings.HasPrefix(line, "event: "):
				f.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				f.data = line[6:]
			}
		}
	}()
	return resp, out
}

// waitFor returns the first frame of kind event, or fails after d.
func waitFor(t *testing.T, frames <-chan sseFrame, event string, d time.Duration) sseFrame {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("stream closed before a %q frame", event)
			}
			if f.event == event {
				return f
			}
		case <-deadline:
			t.Fatalf("no %q frame within %v", event, d)
		}
	}
}

// waitForText returns the first frame of kind event whose data contains text.
func waitForText(t *testing.T, frames <-chan sseFrame, event, text string, d time.Duration) sseFrame {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("stream closed before a %q frame with %q", event, text)
			}
			if f.event == event && strings.Contains(f.data, text) {
				return f
			}
		case <-deadline:
			t.Fatalf("no %q frame with %q within %v", event, text, d)
		}
	}
}

// subscribed waits until the API has n open streams.
func (r *rig) subscribed(t *testing.T, n int) {
	t.Helper()
	for range 200 {
		r.api.mu.Lock()
		got := len(r.api.subs)
		r.api.mu.Unlock()
		if got == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("want %d open streams", n)
}

// sheetless can't read any hero's sheet while it's on.
type sheetless struct {
	store.Store
	on atomic.Bool
}

func (s *sheetless) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if s.on.Load() {
		return nil, errors.New("disk on fire")
	}
	return s.Store.HGetAll(ctx, key)
}

// nthRead fails one read, counting down.
type nthRead struct {
	store.Store
	left atomic.Int64
}

func (s *nthRead) err() error {
	if s.left.Add(-1) == 0 {
		return errors.New("disk on fire")
	}
	return nil
}

func (s *nthRead) GetStr(ctx context.Context, key string) (string, error) {
	if err := s.err(); err != nil {
		return "", err
	}
	return s.Store.GetStr(ctx, key)
}

func (s *nthRead) ListRange(ctx context.Context, key string, n int) ([]string, error) {
	if err := s.err(); err != nil {
		return nil, err
	}
	return s.Store.ListRange(ctx, key, n)
}

// The page draws whatever the snapshot says, so it never has a hole in it. With
// no feed at all the page used to stop for good.
func TestWorldIsAllOrNothing(t *testing.T) {
	var st *nthRead
	r := newRig(t, func(c *Config) {
		st = &nthRead{Store: c.Store}
		c.Store = st
	})
	failed := 0
	for nth := int64(1); ; nth++ {
		st.left.Store(nth)
		resp := r.get(t, "/api/world", "")
		done := st.left.Load() > 0
		if resp.StatusCode != http.StatusOK {
			failed++
		} else {
			var v map[string]json.RawMessage
			if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || string(v["feed"]) == "null" {
				t.Errorf("read %d failed: feed %s (%v)", nth, v["feed"], err)
			}
		}
		if done {
			break
		}
	}
	if failed < 2 {
		t.Errorf("only %d reads made it say so", failed)
	}
}

// "No hero" has to be true: the page tells you to go and make one.
func TestMeWhenTheHeroCannotBeRead(t *testing.T) {
	var st *sheetless
	r := newRig(t, func(c *Config) {
		st = &sheetless{Store: c.Store}
		c.Store = st
	})
	r.enroll("alice")
	for _, step := range []struct {
		broken bool
		want   int
	}{{false, http.StatusOK}, {true, http.StatusServiceUnavailable}, {false, http.StatusOK}} {
		st.on.Store(step.broken)
		if resp := r.get(t, "/api/me", "net|alice"); resp.StatusCode != step.want {
			t.Errorf("broken %v: status %d, want %d", step.broken, resp.StatusCode, step.want)
		}
	}
	if resp := r.get(t, "/api/me", "net|nobody"); resp.StatusCode != http.StatusOK {
		t.Errorf("someone with no hero: status %d", resp.StatusCode)
	}
}

func TestMeSignedOut(t *testing.T) {
	r := newRig(t, nil)
	if resp := r.get(t, "/api/me", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
}

func TestMeNoLogin(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Viewer = nil })
	if resp := r.get(t, "/api/me", "net|alice"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 with no sign-in configured", resp.StatusCode)
	}
}

func TestMeSignedIn(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.g.Tick()
	resp := r.get(t, "/api/me", "net|alice")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var me struct {
		Account string `json:"account"`
		Hero    *struct {
			Key    string `json:"key"`
			Level  int64  `json:"level"`
			Online bool   `json:"online"`
		} `json:"hero"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		t.Fatal(err)
	}
	if me.Account != "net|alice" || me.Hero == nil || me.Hero.Key != r.id("net|alice") || !me.Hero.Online {
		t.Fatalf("me = %+v hero %+v", me, me.Hero)
	}

	// Signed in with no hero in this world yet: 200, hero null.
	resp = r.get(t, "/api/me", "net|nobody")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"hero":null`) {
		t.Fatalf("no-hero me = %d %s", resp.StatusCode, body)
	}
}

func TestSnapshots(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.g.Tick()
	if resp := r.get(t, "/api/hero/"+r.id("net|alice"), ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("hero status %d", resp.StatusCode)
	}
	if resp := r.get(t, "/api/hero/net%7Cnobody", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing hero status %d", resp.StatusCode)
	}
	resp := r.get(t, "/api/boards", "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"key":"`+r.id("net|alice")+`"`) {
		t.Fatalf("boards = %d %s", resp.StatusCode, body)
	}
	resp = r.get(t, "/api/world", "")
	var w worldView
	if err := json.NewDecoder(resp.Body).Decode(&w); err != nil {
		t.Fatal(err)
	}
	if len(w.Online) != 1 || w.Online[0].Key != r.id("net|alice") || len(w.Feed) == 0 || w.LastID == 0 {
		t.Fatalf("world = %+v", w)
	}
}

func decode[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var v T
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The page's command reference is whatever !rpg help lists.
func TestHelp(t *testing.T) {
	h := decode[helpView](t, newRig(t, nil).get(t, "/api/help", ""))
	if !reflect.DeepEqual(h.Groups, game.CommandHelp()) || !reflect.DeepEqual(h.Admin, game.AdminHelp()) {
		t.Errorf("commands differ from the game's: %+v", h)
	}
	if !reflect.DeepEqual(h.Classes, game.Classes()) || !reflect.DeepEqual(h.Races, game.Races()) ||
		!reflect.DeepEqual(h.Pets, game.Pets()) || !reflect.DeepEqual(h.Alignments, game.Alignments()) ||
		!reflect.DeepEqual(h.Affixes, game.Affixes()) {
		t.Errorf("character options differ from the game's: %+v", h)
	}
}

func TestHall(t *testing.T) {
	r := newRig(t, nil)
	resp := r.get(t, "/api/hall", "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "null") {
		t.Fatalf("empty hall = %d %s; want empty lists", resp.StatusCode, body)
	}
	r.enroll("alice")
	r.g.Tick()
	h := decode[hallView](t, r.get(t, "/api/hall", ""))
	if len(h.Boards) != 5 || h.Boards[0].Title != "Level" || len(h.Boards[0].Rows) != 1 || h.Boards[0].Rows[0].ID != r.id("net|alice") {
		t.Fatalf("hall = %+v", h)
	}
}

// Foes nobody has slain stay a surprise, in the JSON too.
func TestBestiary(t *testing.T) {
	st := store.Scoped(store.NewMem(), store.DefaultWorld)
	r := newRig(t, func(c *Config) { c.Store = st })
	all, err := game.ReadBestiary(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	met := all[0].Name
	if _, err := st.HIncr(context.Background(), "rpg:bt:realm", met, 3); err != nil {
		t.Fatal(err)
	}
	b := decode[bestiaryView](t, r.get(t, "/api/bestiary", ""))
	if b.Seen != 1 || b.Total != len(all) || len(b.Entries) != len(all) {
		t.Fatalf("seen %d of %d, %d entries; want 1 of %d", b.Seen, b.Total, len(b.Entries), len(all))
	}
	for i, e := range b.Entries {
		if i == 0 && (e.Name != met || e.Kills != 3) {
			t.Errorf("met foe = %+v; want %s, 3 kills", e, met)
		}
		if i > 0 && e.Name != "" {
			t.Errorf("unmet foe is named: %+v", e)
		}
	}
}

func TestStreamDeliversFeedFast(t *testing.T) {
	r := newRig(t, nil)
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	start := time.Now()
	r.api.enqueue(game.Event{Kind: game.EventFeed, Text: "✨ alice has attained level 1!", Ts: 1}) // as record publishes it
	f := waitForText(t, frames, "feed", "level 1", time.Second)
	if f.id == 0 {
		t.Fatalf("feed frame has no id: %+v", f)
	}
	t.Logf("feed arrived in %v", time.Since(start))
}

func TestPrivateEventsStayPrivate(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.enroll("bob")
	_, bob := r.stream(t, map[string]string{"X-Test-Viewer": "net|bob"})
	_, anon := r.stream(t, nil)
	r.subscribed(t, 2)

	r.g.Tick() // both sheets move: a hero event for each
	r.g.Tick()
	r.api.enqueue(game.Event{Kind: game.EventFeed, Text: "marker"}) // after every tick event

	collect := func(frames <-chan sseFrame) []sseFrame {
		var got []sseFrame
		deadline := time.After(time.Second)
		for {
			select {
			case f, ok := <-frames:
				if !ok {
					t.Fatal("stream closed")
				}
				if f.event == "feed" && strings.Contains(f.data, "marker") {
					return got
				}
				got = append(got, f)
			case <-deadline:
				t.Fatal("no marker")
			}
		}
	}
	heroes := 0
	for _, f := range collect(bob) {
		if f.event == "hero" {
			heroes++
			if !strings.Contains(f.data, `"key":"`+r.id("net|bob")+`"`) {
				t.Fatalf("bob got someone else's sheet: %s", f.data)
			}
		}
	}
	if heroes < 3 { // the opening sheet plus one per tick
		t.Fatalf("bob got %d sheets, want 3", heroes)
	}
	for _, f := range collect(anon) {
		if f.event == "hero" {
			t.Fatalf("signed-out stream got a private frame: %s", f.data)
		}
	}
}

func TestResumeReplaysMissed(t *testing.T) {
	r := newRig(t, nil)
	r.api.public("feed", feedData{Text: "one"})
	r.api.mu.Lock()
	mark := r.api.seq
	r.api.mu.Unlock()
	r.api.public("feed", feedData{Text: "two"}) // missed while disconnected
	r.api.public("feed", feedData{Text: "three"})

	_, frames := r.stream(t, map[string]string{"Last-Event-ID": strconv.FormatUint(mark, 10)})
	two := waitFor(t, frames, "feed", time.Second)
	three := waitFor(t, frames, "feed", time.Second)
	if !strings.Contains(two.data, "two") || !strings.Contains(three.data, "three") || two.id != mark+1 {
		t.Fatalf("replayed %+v then %+v after id %d", two, three, mark)
	}
}

func TestResumeTooOldResets(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Ring = 2 })
	for range 5 {
		r.api.public("feed", feedData{Text: "x"})
	}
	_, frames := r.stream(t, map[string]string{"Last-Event-ID": "1"})
	waitFor(t, frames, "reset", time.Second)
}

// A client that slept through a restart comes back with an id from the last run.
// It missed something, however many events either run had.
func TestResumeAcrossRestartResets(t *testing.T) {
	before := newRig(t, nil)
	for range 5 {
		before.api.public("feed", feedData{Text: "x"})
	}
	id := decode[worldView](t, before.get(t, "/api/world", "")).LastID
	time.Sleep(10 * time.Millisecond) // a very quick restart

	after := newRig(t, nil)
	for _, last := range []uint64{id, id + 1_000_000_000} { // and one from a clock that ran ahead
		_, frames := after.stream(t, map[string]string{"Last-Event-ID": strconv.FormatUint(last, 10)})
		waitFor(t, frames, "reset", time.Second)
	}
	for range 10 {
		after.api.public("feed", feedData{Text: "y"})
	}
	_, frames := after.stream(t, map[string]string{"Last-Event-ID": strconv.FormatUint(id, 10)})
	waitFor(t, frames, "reset", time.Second)
}

func TestFirstConnectResumesFromWorld(t *testing.T) {
	r := newRig(t, nil)
	r.api.public("feed", feedData{Text: "old"})
	last := decode[worldView](t, r.get(t, "/api/world", "")).LastID
	r.api.public("feed", feedData{Text: "new"})
	resp, err := http.Get(fmt.Sprintf("%s/api/stream?last_id=%d", r.srv.URL, last))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, "new") {
				t.Fatalf("first replayed frame = %q, want the one after last_id", line)
			}
			return
		}
	}
}

func TestPerSessionCap(t *testing.T) {
	r := newRig(t, func(c *Config) { c.MaxPerSession = 2 })
	hdr := map[string]string{"X-Test-Viewer": "net|alice", "X-Test-Session": "s1"}
	r.stream(t, hdr)
	r.stream(t, hdr)
	r.subscribed(t, 2)
	if resp, _ := r.stream(t, hdr); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third stream status %d, want 429", resp.StatusCode)
	}
	// Another session for the same account is its own budget.
	other := map[string]string{"X-Test-Viewer": "net|alice", "X-Test-Session": "s2"}
	if resp, _ := r.stream(t, other); resp.StatusCode != http.StatusOK {
		t.Fatalf("other session status %d", resp.StatusCode)
	}
}

func TestPerIPCap(t *testing.T) {
	r := newRig(t, func(c *Config) { c.MaxPerIP = 1 })
	r.stream(t, nil)
	r.subscribed(t, 1)
	if resp, _ := r.stream(t, nil); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second stream from one address: %d, want 429", resp.StatusCode)
	}
}

func TestSlowStreamDropped(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Buffer = 1 })
	s := &sub{ip: "x", ch: make(chan frame, 1), gone: make(chan struct{})}
	if _, _, err := r.api.subscribe(s, 0, false); err != nil {
		t.Fatal(err)
	}
	r.api.public("feed", feedData{Text: "one"}) // fills the buffer
	r.api.public("feed", feedData{Text: "two"}) // can't fit: dropped
	select {
	case <-s.gone:
	default:
		t.Fatal("slow stream not dropped")
	}
	r.api.mu.Lock()
	_, still := r.api.subs[s]
	r.api.mu.Unlock()
	if still {
		t.Fatal("dropped stream still subscribed")
	}
}

func TestForwardedFor(t *testing.T) {
	a := &API{c: Config{TrustForwarded: true}}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 1.2.3.4")
	if got := a.clientIP(r); got != "1.2.3.4" {
		t.Fatalf("clientIP = %q, want the proxy-added address", got)
	}
	a.c.TrustForwarded = false
	if got := a.clientIP(r); got != "192.0.2.1" {
		t.Fatalf("untrusted clientIP = %q, want the peer", got)
	}
}

// Closing ends the open streams and refuses new ones.
func TestCloseEndsStreams(t *testing.T) {
	r := newRig(t, nil)
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	r.api.Close()
	r.api.Close() // twice is fine
	for deadline := time.After(5 * time.Second); ; {
		select {
		case _, open := <-frames:
			if open {
				continue
			}
		case <-deadline:
			t.Fatal("the stream outlived its world")
		}
		break
	}
	if resp, _ := r.stream(t, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a stream on a closed world = %d; want 404", resp.StatusCode)
	}
}

// Drop cuts off one hero's streams and leaves everyone else's open.
func TestDropEndsOneHerosStreams(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.enroll("bob")
	_, alice := r.stream(t, map[string]string{"X-Test-Viewer": "net|alice"})
	_, bob := r.stream(t, map[string]string{"X-Test-Viewer": "net|bob"})
	r.subscribed(t, 2)
	r.api.Drop("net|alice")
	timeout := time.After(2 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-alice:
		case <-timeout:
			t.Fatal("alice's stream is still open")
		}
	}
	r.subscribed(t, 1)
	r.api.enqueue(game.Event{Kind: game.EventFeed, Text: "still here"})
	waitForText(t, bob, "feed", "still here", 2*time.Second)
}

// Everyone hears about a fight as it happens, under the hero's public name, and
// nobody gets an old one on resume.
func TestStreamFight(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	// Events are numbered in order, so past this one there's none left from alice
	// joining.
	r.api.enqueue(game.Event{Kind: game.EventFeed, Text: "caught up"})
	before := waitForText(t, frames, "feed", "caught up", 2*time.Second).id
	r.api.enqueue(game.Event{Kind: game.EventFight, Hero: "net|alice", Fight: &game.Fight{
		Foe: "a goblin", HP: 10, MaxHP: 10, FoeHP: 7, Result: game.FightWon,
		Rounds: []game.Round{{Dealt: 7, HP: 10}},
	}})
	f := waitFor(t, frames, "fight", 2*time.Second)
	var got struct {
		Key, Name, Foe, Result string
		Rounds                 []game.Round
	}
	if err := json.Unmarshal([]byte(f.data), &got); err != nil {
		t.Fatal(err)
	}
	if got.Key != r.id("net|alice") || got.Name != "alice" || got.Foe != "a goblin" || got.Result != "won" || len(got.Rounds) != 1 {
		t.Errorf("fight = %s", f.data)
	}
	if strings.Contains(f.data, "net|alice") {
		t.Error("the hero's key is private")
	}
	r.api.mu.Lock()
	defer r.api.mu.Unlock()
	if r.api.seq != before || f.id != before {
		t.Errorf("a fight took number %d; it should pass at %d", f.id, before)
	}
	for _, k := range r.api.ring {
		if k.event == "fight" {
			t.Error("a fight was kept for resume")
		}
	}
}

// Rooms and town visits go to everyone too, under the hero's public name.
func TestStreamPlaces(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	for _, c := range []struct {
		e    game.Event
		want string
	}{
		{game.Event{Kind: game.EventDelve, Delve: &game.Delve{Dungeon: "the Test Cellar", Room: game.RoomChest, Left: 2, Gold: 40, HP: 9, MaxHP: 10}},
			`"dungeon":"the Test Cellar","room":"chest","left":2,"rooms":0,"gold":40,"hp":9,"max_hp":10}`},
		{game.Event{Kind: game.EventTown, Visit: &game.Visit{Town: "Idlecrest", Service: "inn", Did: game.DidRest}},
			`"town":"Idlecrest","service":"inn","did":"rest"}`},
	} {
		c.e.Hero = "net|alice"
		r.api.enqueue(c.e)
		got := waitFor(t, frames, c.e.Kind, 2*time.Second).data
		if want := `{"key":"` + r.id("net|alice") + `","name":"alice",` + c.want; got != want {
			t.Errorf("%s = %s\nwant %s", c.e.Kind, got, want)
		}
	}
}

// A duel names both heroes, by their public names and IDs.
func TestStreamDuel(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.enroll("bob")
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	r.api.enqueue(game.Event{Kind: game.EventDuel, Hero: "net|alice", Duel: &game.Duel{
		Rival: "net|bob", Power: 80, RivalPower: 74, Rounds: []bool{true, false, true}, Won: true,
	}})
	want := `{"key":"` + r.id("net|alice") + `","name":"alice","power":80,"rounds":[true,false,true],"won":true,` +
		`"rival":{"key":"` + r.id("net|bob") + `","name":"bob","power":74}}`
	if got := waitFor(t, frames, "duel", 2*time.Second).data; got != want {
		t.Errorf("duel = %s\nwant %s", got, want)
	}
}

// A quiet stream says it's still there in a way a page can hear: comments never
// reach its scripts. With no id, it doesn't move where the page resumes from.
func TestQuietStreamPings(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Ping = 20 * time.Millisecond })
	_, frames := r.stream(t, nil)
	if f := waitFor(t, frames, "ping", 2*time.Second); f.data == "" || f.id != 0 {
		t.Errorf("ping = %+v; want some data, or browsers drop it, and no id", f)
	}
}

// /api/me has your own news in it, under the ID the stream uses, and never the key
// a hero is kept under.
func TestMeHasYourFeed(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.enroll("bob")
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	r.g.Handle(chat.Message{Network: "net", Channel: "#chan", Nick: "alice", Text: "!rpg duel bob"})
	var line struct {
		Text string   `json:"text"`
		Who  []string `json:"who"`
	}
	if err := json.Unmarshal([]byte(waitFor(t, frames, "feed", 2*time.Second).data), &line); err != nil {
		t.Fatal(err)
	}
	if want := []string{r.id("net|alice"), r.id("net|bob")}; len(line.Who) < 2 || !slices.Contains(line.Who, want[0]) || !slices.Contains(line.Who, want[1]) {
		t.Errorf("the duel is %v's news, want %v", line.Who, want)
	}
	for _, name := range []string{"alice", "bob"} {
		body, _ := io.ReadAll(r.get(t, "/api/me", "net|"+name).Body)
		var me struct{ Feed []game.FeedEvent }
		if err := json.Unmarshal(body, &me); err != nil || len(me.Feed) == 0 || me.Feed[0].Text != line.Text {
			t.Errorf("%s's feed = %+v (%v); want the duel on top", name, me.Feed, err)
		}
	}
}
