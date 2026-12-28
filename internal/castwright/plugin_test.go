package castwright

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	engineToken = "engine-token-0123456789"
	worldToken  = "world-token-0123456789"
)

type object = map[string]any

// fakeEngine is Castwright's side of the plugin API: /ws, plugin.hello and
// stream-events.get.
type fakeEngine struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	conn     *websocket.Conn
	granted  []string
	refuse   int      // answer hello with this code
	recorded []object // what stream-events.get returns
	calls    []object // every frame the plugin sent
	hellos   int
	live     bool // what live.get says
}

func newFakeEngine(t *testing.T) *fakeEngine {
	e := &fakeEngine{t: t, granted: []string{"events:read", "state:read"}}
	e.srv = httptest.NewServer(http.HandlerFunc(e.serve))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *fakeEngine) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/ws" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+engineToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	for {
		var f object
		if c.ReadJSON(&f) != nil {
			return
		}
		e.mu.Lock()
		e.calls = append(e.calls, f)
		reply := object{"id": f["id"]}
		switch f["method"] {
		case "plugin.hello":
			if e.refuse != 0 {
				reply["error"] = object{"code": e.refuse, "message": "no thanks"}
				break
			}
			e.hellos++
			e.conn = c
			reply["result"] = object{"api": "1", "api_versions": []string{"1"}, "granted": e.granted, "providing": []string{}}
		case "stream-events.get":
			reply["result"] = object{"events": e.recorded, "totals": nil}
		case "live.get":
			reply["result"] = object{"live": e.live, "since_unix": nil}
		default:
			reply["error"] = object{"code": 403, "message": "not yours"}
		}
		_ = c.WriteJSON(reply)
		e.mu.Unlock()
	}
}

func (e *fakeEngine) emit(event string, data any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.conn.WriteJSON(object{"event": event, "data": data}); err != nil {
		e.t.Errorf("emit: %v", err)
	}
}

func (e *fakeEngine) hangUp() {
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = e.conn.Close()
}

func (e *fakeEngine) record(events ...object) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.recorded = events
}

func (e *fakeEngine) helloCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.hellos
}

// fakeWorld is a Questwright world's tips endpoint.
type fakeWorld struct {
	srv *httptest.Server

	mu      sync.Mutex
	answers []int // statuses to give first, then 200
	posts   int
	tips    []object // the ones answered with a 200
	lives   []int    // what each word of going live was answered with
	liveIs  []int    // statuses to give those first, then 200
}

func newFakeWorld(t *testing.T) *fakeWorld {
	w := &fakeWorld{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /w/default/api/overlay", func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+worldToken {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(rw, `{"heroes":[]}`)
	})
	mux.HandleFunc("POST /w/default/api/tips", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.posts++
		if r.Header.Get("Authorization") != "Bearer "+worldToken {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		if len(w.answers) > 0 {
			code := w.answers[0]
			w.answers = w.answers[1:]
			rw.WriteHeader(code)
			return
		}
		var tip object
		_ = json.NewDecoder(r.Body).Decode(&tip)
		w.tips = append(w.tips, tip)
		_, _ = io.WriteString(rw, `{"accepted":true}`)
	})
	mux.HandleFunc("POST /w/default/api/live", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		code := http.StatusOK
		if r.Header.Get("Authorization") != "Bearer "+worldToken {
			code = http.StatusUnauthorized
		} else if len(w.liveIs) > 0 {
			code, w.liveIs = w.liveIs[0], w.liveIs[1:]
		}
		w.lives = append(w.lives, code)
		rw.WriteHeader(code)
	})
	w.srv = httptest.NewServer(mux)
	t.Cleanup(w.srv.Close)
	return w
}

func (w *fakeWorld) url() string { return w.srv.URL + "/w/default" }

func (w *fakeWorld) got() []object {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.tips)
}

func (w *fakeWorld) postCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.posts
}

// logBuffer is a log both the plugin and the test can touch.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type running struct {
	log  *logBuffer
	done chan error
	stop context.CancelFunc
}

func start(t *testing.T, e *fakeEngine, cfg Config, tweak ...func(*Plugin)) *running {
	t.Helper()
	r := &running{log: &logBuffer{}, done: make(chan error, 1)}
	p, err := New(e.srv.URL, engineToken, "1.2.3", cfg, slog.New(slog.NewTextHandler(r.log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	p.backoff, p.giveUp, p.out.backoff = 5*time.Millisecond, 5*time.Second, 5*time.Millisecond
	for _, f := range tweak {
		f(p)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	ended := make(chan struct{})
	go func() { r.done <- p.Run(ctx); close(ended) }()
	t.Cleanup(func() {
		cancel()
		<-ended
		for _, secret := range []string{engineToken, worldToken, "Generous"} {
			if strings.Contains(r.log.String(), secret) {
				t.Errorf("log has %q in it:\n%s", secret, r.log)
			}
		}
	})
	return r
}

func (r *running) result(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("still running; log:\n%s", r.log)
		return nil
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func donation(id string, age time.Duration) object {
	return object{
		"id": 7, "platform_id": id, "at": time.Now().Add(-age).UTC().Format(time.RFC3339),
		"platform": "external", "kind": "donation", "usd_cents": 500,
		"user":   object{"display": "Generous Gail"},
		"amount": object{"micros": 5000000, "currency": "USD"},
	}
}

func with(o object, k string, v any) object {
	o[k] = v
	return o
}

func ids(tips []object) []string {
	var out []string
	for _, t := range tips {
		out = append(out, t["id"].(string))
	}
	return out
}

func TestTipIsForwardedOnce(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })

	d := donation("sl:1", 0)
	e.emit("stream.event", d)
	e.emit("stream.event", d)
	e.emit("stream.event", donation("sl:2", 0))
	eventually(t, "both tips", func() bool { return len(w.got()) == 2 })

	got := w.got()
	if s := ids(got); !slices.Equal(s, []string{"sl:1", "sl:2"}) {
		t.Errorf("ids = %v", s)
	}
	// Exactly these: the endpoint refuses anything else, the donor's name above all.
	want := object{"id": "sl:1", "at": d["at"], "cents": 500.0}
	if len(got[0]) != 3 || got[0]["id"] != want["id"] || got[0]["at"] != want["at"] || got[0]["cents"] != want["cents"] {
		t.Errorf("tip = %v, want %v", got[0], want)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	hello := e.calls[0]
	params := hello["params"].(object)
	if hello["method"] != "plugin.hello" || params["id"] != "questwright" || params["version"] != "1.2.3" || params["api"] != "1" {
		t.Errorf("first call = %v", hello)
	}
}

func TestOnlyRealTipsAreForwarded(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })

	e.emit("stream.event", with(donation("test", 0), "test", true))
	e.emit("stream.event", with(donation("refund", 0), "refund", true))
	e.emit("stream.event", with(donation("hidden", 0), "hidden", true))
	e.emit("stream.event", with(donation("purchase", 0), "kind", "purchase"))
	e.emit("stream.event", with(donation("superchat", 0), "platform", "youtube"))
	e.emit("stream.event", donation("old", 11*time.Minute))
	e.emit("stream.event", with(donation("bad-time", 0), "at", "yesterday"))
	e.emit("stream.event", "not even an object")
	e.emit("something.new", object{"id": "whatever"})
	e.emit("stream.event", donation("real", 0))

	eventually(t, "the real one", func() bool { return len(w.got()) > 0 })
	if s := ids(w.got()); !slices.Equal(s, []string{"real"}) {
		t.Errorf("forwarded %v, want only the real one", s)
	}
}

func TestTipWithoutAPlatformID(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })

	d := donation("", 0)
	delete(d, "platform_id")
	delete(d, "usd_cents") // no exchange rate either
	e.emit("stream.event", d)
	e.emit("stream.event", donation(strings.Repeat("é", 200), 0)) // 400 bytes
	eventually(t, "both tips", func() bool { return len(w.got()) == 2 })

	got := w.got()
	if want := "castwright:7@" + d["at"].(string); got[0]["id"] != want || got[0]["cents"] != 0.0 {
		t.Errorf("tip = %v, want id %q and 0 cents", got[0], want)
	}
	if id := got[1]["id"].(string); len(id) == 0 || len(id) > 200 {
		t.Errorf("long id became %d bytes", len(id))
	}
}

func TestReconnectCatchesUp(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	first, missed := donation("sl:1", 0), donation("sl:2", 0)
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	e.emit("stream.event", first)
	eventually(t, "the first tip", func() bool { return len(w.got()) == 1 })

	e.record(donation("sl:0", time.Hour), first, missed)
	e.hangUp()
	eventually(t, "the missed tip", func() bool { return len(w.got()) == 2 })
	if s := ids(w.got()); !slices.Equal(s, []string{"sl:1", "sl:2"}) {
		t.Errorf("ids = %v", s)
	}
}

func TestStartCatchesUp(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	e.record(donation("sl:1", time.Minute))
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "the earlier tip", func() bool { return len(w.got()) == 1 })
}

func TestBusyWorldIsRetried(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	w.answers = []int{429, 502, 503}
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	e.emit("stream.event", donation("sl:1", 0))
	eventually(t, "the tip", func() bool { return len(w.got()) == 1 })
	if n := w.postCount(); n != 4 {
		t.Errorf("%d posts, want 4", n)
	}
}

func TestTipGoesStaleInTheQueue(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	w.answers = slices.Repeat([]int{503}, 100000)
	r := start(t, e, Config{URL: w.url(), Token: worldToken}, func(p *Plugin) { p.out.maxAge = 1500 * time.Millisecond })
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	e.emit("stream.event", donation("sl:1", 0))
	eventually(t, "giving up on it", func() bool { return strings.Contains(r.log.String(), "too old") })
}

func TestRefusedWorldTokenDoesNotSpin(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	r := start(t, e, Config{URL: w.url(), Token: "the-wrong-token-entirely"})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	eventually(t, "a warning before any tip", func() bool { return strings.Contains(r.log.String(), "refused the token") })
	e.emit("stream.event", donation("sl:1", 0))
	eventually(t, "one post", func() bool { return w.postCount() == 1 })
	time.Sleep(50 * time.Millisecond) // ten backoffs
	if n := w.postCount(); n != 1 {
		t.Errorf("%d posts, want 1", n)
	}
}

func TestQueueIsBounded(t *testing.T) {
	log := &logBuffer{}
	s := newSender(Config{URL: "http://127.0.0.1:1", Token: worldToken}, slog.New(slog.NewTextHandler(log, nil)))
	for i := range queueSize + 5 {
		s.add(tip{ID: string(rune('a' + i)), At: time.Now()})
	}
	if len(s.queue) != queueSize || !strings.Contains(log.String(), "queue is full") {
		t.Errorf("queued %d; log:\n%s", len(s.queue), log)
	}
}

func TestShutdownIsClean(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	r := start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	e.emit("plugin.shutdown", object{"reason": "engine-exit", "grace_ms": 2000})
	if err := r.result(t); err != nil {
		t.Errorf("err = %v, want a clean exit", err)
	}
}

func TestSignalIsClean(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	r := start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	r.stop()
	if err := r.result(t); err != nil {
		t.Errorf("err = %v, want a clean exit", err)
	}
}

func TestCastwrightSaysNo(t *testing.T) {
	t.Run("hello refused", func(t *testing.T) {
		e, w := newFakeEngine(t), newFakeWorld(t)
		e.refuse = 409
		r := start(t, e, Config{URL: w.url(), Token: worldToken})
		if err := r.result(t); err == nil || !strings.Contains(err.Error(), "no thanks") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("nothing granted", func(t *testing.T) {
		e, w := newFakeEngine(t), newFakeWorld(t)
		e.granted = []string{}
		r := start(t, e, Config{URL: w.url(), Token: worldToken})
		if err := r.result(t); err == nil || !strings.Contains(err.Error(), "events:read") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("gone for good", func(t *testing.T) {
		e, w := newFakeEngine(t), newFakeWorld(t)
		r := start(t, e, Config{URL: w.url(), Token: worldToken}, func(p *Plugin) { p.giveUp = 50 * time.Millisecond })
		eventually(t, "hello", func() bool { return e.helloCount() == 1 })
		go e.srv.Close()
		e.hangUp()
		if err := r.result(t); err == nil {
			t.Error("no error, want one: a plugin whose engine died has to exit")
		}
	})
}

func TestBadEngineToken(t *testing.T) {
	e := newFakeEngine(t)
	p, err := New(e.srv.URL, "revoked", "1.2.3", Config{URL: "http://127.0.0.1:1", Token: worldToken}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "token") {
		t.Errorf("err = %v", err)
	}
}

func (w *fakeWorld) livesGot() []int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.lives)
}

// The world hears when the stream starts, and not when it stops.
func TestGoingLiveIsPassedOn(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	w.liveIs = []int{503, 429}
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "hello", func() bool { return e.helloCount() == 1 })
	e.emit("live", object{"live": false, "recording": true})
	e.emit("live", "nonsense")
	e.emit("live", object{"live": true, "since_unix": 1})
	eventually(t, "the world to hear", func() bool { return slices.Equal(w.livesGot(), []int{503, 429, 200}) })
	e.emit("live", object{"live": false})
	e.emit("stream.event", donation("sl:1", 0))
	eventually(t, "the tip", func() bool { return len(w.got()) == 1 })
	if got := w.livesGot(); len(got) != 3 {
		t.Errorf("told %d times; want nothing after it worked", len(got))
	}
}

// Started in the middle of a stream, it says so.
func TestAlreadyLiveIsPassedOn(t *testing.T) {
	e, w := newFakeEngine(t), newFakeWorld(t)
	e.live = true
	start(t, e, Config{URL: w.url(), Token: worldToken})
	eventually(t, "the world to hear", func() bool { return len(w.livesGot()) == 1 })
}

// Tips don't need the newer permission, or a world that knows about going live.
func TestTipsWorkWithoutGoingLive(t *testing.T) {
	for name, tweak := range map[string]func(*fakeEngine, *fakeWorld){
		"not granted": func(e *fakeEngine, _ *fakeWorld) { e.granted = []string{"events:read"} },
		"old world":   func(e *fakeEngine, w *fakeWorld) { e.live, w.liveIs = true, []int{404} },
	} {
		t.Run(name, func(t *testing.T) {
			e, w := newFakeEngine(t), newFakeWorld(t)
			tweak(e, w)
			start(t, e, Config{URL: w.url(), Token: worldToken})
			eventually(t, "hello", func() bool { return e.helloCount() == 1 })
			e.emit("stream.event", donation("sl:1", 0))
			eventually(t, "the tip", func() bool { return len(w.got()) == 1 })
			e.mu.Lock()
			defer e.mu.Unlock()
			for _, c := range e.calls {
				if name == "not granted" && c["method"] == "live.get" {
					t.Error("asked for what it wasn't granted")
				}
			}
		})
	}
}
