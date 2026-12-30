package kick

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/server"
	"github.com/castwright/questwright/presence"
)

var (
	keyOnce sync.Once
	testKey *rsa.PrivateKey
)

func signingKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKey = k
	})
	return testKey
}

func publicPEM(t *testing.T) string {
	der, err := x509.MarshalPKIXPublicKey(&signingKey(t).PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// fakeKick is Kick's public API.
type fakeKick struct {
	srv *httptest.Server

	mu         sync.Mutex
	subscribed []string                 // event names POSTed, with the token
	sent       []string                 // "token broadcaster content"
	hold       map[string]chan struct{} // token → GET /users waits for this
	down       map[string]bool          // token → GET /users fails
	offAir     bool
	dropped    bool // Kick has unsubscribed us from everything
}

var userIDs = map[string]int64{"streamer-token": 100, "bot-token": 900, "other-token": 555, "second-token": 200}

func newFakeKick(t *testing.T) *fakeKick {
	f := &fakeKick{}
	tok := func(r *http.Request) string { return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /public-key", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"public_key": publicPEM(t)}})
	})
	mux.HandleFunc("GET /users", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		hold, down := f.hold[tok(r)], f.down[tok(r)]
		f.mu.Unlock()
		if hold != nil {
			<-hold
		}
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		id, ok := userIDs[tok(r)]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"user_id": id}}})
	})
	mux.HandleFunc("GET /channels", func(w http.ResponseWriter, r *http.Request) {
		data := []map[string]any{}
		slug := r.URL.Query().Get("slug")
		if id := map[string]int64{"streamer": 100, "renamed": 100, "second": 200}[slug]; id != 0 {
			data = append(data, map[string]any{"broadcaster_user_id": id, "slug": slug, "stream": map[string]any{"is_live": f.onAir()}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	mux.HandleFunc("GET /events/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		dropped := f.dropped
		f.mu.Unlock()
		if dropped {
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"event": "chat.message.sent", "version": 1}}})
	})
	mux.HandleFunc("POST /events/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Events []struct {
				Name string `json:"name"`
			} `json:"events"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		for _, e := range body.Events {
			f.subscribed = append(f.subscribed, e.Name+"@"+tok(r)+"/"+body.Method)
		}
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"data":[]}`)
	})
	mux.HandleFunc("POST /chat", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			BroadcasterUserID int64  `json:"broadcaster_user_id"`
			Content           string `json:"content"`
			Type              string `json:"type"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.sent = append(f.sent, tok(r)+" "+body.Type+" "+strings.TrimSpace(strings.Join([]string{itoa(body.BroadcasterUserID), body.Content}, " ")))
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"data":{"is_sent":true}}`)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeKick) onAir() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.offAir
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

type fakeHub struct {
	bot    string
	botErr error // BotGrant fails with it

	mu       sync.Mutex
	channels []string
	grants   map[string]string
	lines    []chat.Message
	events   []game.StreamEvent
	live     []string // "channel:true" as reported
}

func (h *fakeHub) Deliver(m chat.Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lines = append(h.lines, m)
}

func (h *fakeHub) Live(channel string, live bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.live = append(h.live, fmt.Sprintf("%s:%v", channel, live))
}

func (h *fakeHub) lastLive() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.live) == 0 {
		return ""
	}
	return h.live[len(h.live)-1]
}

func (h *fakeHub) StreamEvent(ev game.StreamEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, ev)
}

func (h *fakeHub) Presence(string) presence.Sink { return nil }
func (h *fakeHub) Rename(string, string)         {}

func (h *fakeHub) Channels() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.channels)
}

func (h *fakeHub) setChannels(cs ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.channels = cs
}

func (h *fakeHub) setGrant(ch, token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.grants[ch] = token
}

func (h *fakeHub) PageOnly(string) bool { return false }

func (h *fakeHub) AppToken(context.Context) (oauth2.TokenSource, error) {
	return nil, fmt.Errorf("not used here")
}

func (h *fakeHub) BotGrant(context.Context) (oauth2.TokenSource, error) {
	if h.botErr != nil {
		return nil, h.botErr
	}
	if h.bot == "" {
		return nil, fmt.Errorf("not connected: %w", connections.ErrReconnect)
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: h.bot}), nil
}

func (h *fakeHub) ChannelGrant(_ context.Context, ch string) (oauth2.TokenSource, error) {
	h.mu.Lock()
	tok, ok := h.grants[ch]
	h.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("not connected: %w", connections.ErrReconnect)
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: tok}), nil
}

func (h *fakeHub) snapshot() ([]chat.Message, []game.StreamEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]chat.Message(nil), h.lines...), append([]game.StreamEvent(nil), h.events...)
}

var _ adapter.Hub = (*fakeHub)(nil)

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

func newAdapter(t *testing.T, f *fakeKick, pin bool) *Adapter {
	t.Helper()
	decode := func(v any) error {
		c := v.(*Config)
		c.APIURL = f.srv.URL
		c.Rate = Rate{Burst: 100, PerSecond: 100}
		if pin {
			c.PublicKey = publicPEM(t)
		}
		return nil
	}
	a, err := New()("kick", decode, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return a.(*Adapter)
}

// running starts Run and waits until webhooks are accepted.
func running(t *testing.T, a *Adapter, hub *fakeHub) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, hub) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
	})
	waitFor(t, "the adapter to start", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.hub != nil })
}

func streamerHub() *fakeHub {
	return &fakeHub{channels: []string{"Streamer"}, grants: map[string]string{"streamer": "streamer-token"}, bot: "bot-token"}
}

// post signs and sends a webhook; tamper changes the body after signing.
func post(t *testing.T, h http.Handler, id, typ string, ts time.Time, payload any, tamper bool) int {
	t.Helper()
	body, _ := json.Marshal(payload)
	stamp := ts.UTC().Format(time.RFC3339)
	sum := sha256.Sum256([]byte(id + "." + stamp + "." + string(body)))
	sig, err := rsa.SignPKCS1v15(rand.Reader, signingKey(t), crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	if tamper {
		body = bytes.Replace(body, []byte("!rpg"), []byte("!rpG"), 1)
	}
	req := httptest.NewRequest(http.MethodPost, "/hooks/kick", bytes.NewReader(body))
	req.Header.Set("Kick-Event-Message-Id", id)
	req.Header.Set("Kick-Event-Message-Timestamp", stamp)
	req.Header.Set("Kick-Event-Signature", base64.StdEncoding.EncodeToString(sig))
	req.Header.Set("Kick-Event-Type", typ)
	req.Header.Set("Kick-Event-Version", "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func chatMsg(senderID int64, sender, text string) map[string]any {
	return map[string]any{
		"message_id":  "x",
		"broadcaster": map[string]any{"user_id": 100, "username": "Streamer", "channel_slug": "streamer"},
		"sender":      map[string]any{"user_id": senderID, "username": sender, "channel_slug": strings.ToLower(sender)},
		"content":     text,
	}
}

// Signed webhooks become chat lines; bad signatures, stale ones and retries
// don't get through twice (or at all).
func TestWebhookChat(t *testing.T) {
	f := newFakeKick(t)
	a := newAdapter(t, f, false) // key fetched from the API
	hook := a.Webhook()
	if code := post(t, hook, "early", "chat.message.sent", time.Now(), chatMsg(42, "viewer", "!rpg"), false); code != http.StatusServiceUnavailable {
		t.Fatalf("before Run = %d; want 503 so Kick retries", code)
	}
	hub := streamerHub()
	running(t, a, hub)

	now := time.Now()
	cases := []struct {
		id      string
		payload any
		at      time.Time
		tamper  bool
		want    int
	}{
		{"m1", chatMsg(42, "viewer", "!rpg"), now, false, 200},
		{"m1", chatMsg(42, "viewer", "!rpg"), now, false, 200},                 // a retry: accepted, not delivered again
		{"m2", chatMsg(42, "viewer", "!rpg"), now, true, 401},                  // tampered
		{"m3", chatMsg(42, "viewer", "!rpg"), now.Add(-time.Hour), false, 400}, // stale
		{"m4", chatMsg(900, "questwright", "welcome"), now, false, 200},        // the bot's own line
	}
	for _, c := range cases {
		if code := post(t, hook, c.id, "chat.message.sent", c.at, c.payload, c.tamper); code != c.want {
			t.Errorf("webhook %s = %d; want %d", c.id, code, c.want)
		}
	}
	other := chatMsg(42, "viewer", "hi")
	other["broadcaster"] = map[string]any{"user_id": 777}
	post(t, hook, "m5", "chat.message.sent", now, other, false)

	lines, _ := hub.snapshot()
	if len(lines) != 1 {
		t.Fatalf("lines = %+v; want just the one", lines)
	}
	if m := lines[0]; m.Channel != "streamer" || m.Nick != "viewer" || m.Account != "42" || m.Text != "!rpg" {
		t.Fatalf("line = %+v", m)
	}
	req := httptest.NewRequest(http.MethodGet, "/hooks/kick", nil)
	rec := httptest.NewRecorder()
	hook.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d", rec.Code)
	}
}

func TestWebhookEvents(t *testing.T) {
	f := newFakeKick(t)
	a := newAdapter(t, f, true)
	hub := streamerHub()
	running(t, a, hub)
	hook := a.Webhook()
	bc := map[string]any{"user_id": 100}
	now := time.Now()
	post(t, hook, "e1", "channel.followed", now, map[string]any{"broadcaster": bc, "follower": map[string]any{"user_id": 1, "username": "fol"}}, false)
	post(t, hook, "e2", "channel.subscription.new", now, map[string]any{"broadcaster": bc, "subscriber": map[string]any{"user_id": 2, "username": "sub"}}, false)
	post(t, hook, "e3", "channel.subscription.renewal", now, map[string]any{"broadcaster": bc, "subscriber": map[string]any{"user_id": 2, "username": "sub"}}, false)
	post(t, hook, "e4", "channel.subscription.gifts", now, map[string]any{"broadcaster": bc,
		"gifter": map[string]any{"is_anonymous": true}, "giftees": []any{map[string]any{"user_id": 5}, map[string]any{"user_id": 6}, map[string]any{"user_id": 7}}}, false)
	post(t, hook, "e5", "kicks.gifted", now, map[string]any{"broadcaster": bc, "sender": map[string]any{"user_id": 3, "username": "fan"}, "gift": map[string]any{"amount": 250}}, false)
	if got := hub.lastLive(); got != "streamer:true" {
		t.Fatalf("live at start = %q", got)
	}
	post(t, hook, "e6", "livestream.status.updated", now, map[string]any{"broadcaster": bc, "is_live": false}, false)
	if got := hub.lastLive(); got != "streamer:false" {
		t.Fatalf("after the stream ended = %q", got)
	}
	post(t, hook, "e7", "livestream.status.updated", now, map[string]any{"broadcaster": bc, "is_live": true}, false)
	if got := hub.lastLive(); got != "streamer:true" {
		t.Fatalf("after going live = %q", got)
	}

	_, events := hub.snapshot()
	want := []game.StreamEvent{
		{Kind: game.Follow, Channel: "streamer", Actor: "fol", Account: "1", Count: 1},
		{Kind: game.Sub, Channel: "streamer", Actor: "sub", Account: "2", Count: 1},
		{Kind: game.Resub, Channel: "streamer", Actor: "sub", Account: "2", Count: 1},
		{Kind: game.Gift, Channel: "streamer", Count: 3},
		{Kind: game.Cheer, Channel: "streamer", Actor: "fan", Account: "3", Amount: 250, Count: 1},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %+v", events)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Errorf("event %d = %+v; want %+v", i, events[i], want[i])
		}
	}
}

// Run subscribes the channel to what it's missing, and replies go out as the
// bot to the broadcaster's chat.
func TestSubscribeAndReply(t *testing.T) {
	f := newFakeKick(t)
	a := newAdapter(t, f, true)
	running(t, a, streamerHub())
	f.mu.Lock()
	subs := strings.Join(f.subscribed, " ")
	f.mu.Unlock()
	if strings.Contains(subs, "chat.message.sent") || !strings.Contains(subs, "channel.subscription.gifts@streamer-token/webhook") || strings.Count(subs, "@") != len(subscribedEvents)-1 {
		t.Fatalf("subscribed = %s; want every event but the one already there, as the streamer", subs)
	}
	a.Say("kick", "Streamer", "welcome to the grind")
	a.Say("kick", "nowhere", "dropped")
	waitFor(t, "a reply", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sent) > 0 })
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) != 1 || f.sent[0] != "bot-token user 100 welcome to the grind" {
		t.Fatalf("sent = %q", f.sent)
	}
}

// A channel connected with someone else's account isn't played.
func TestGrantMismatch(t *testing.T) {
	f := newFakeKick(t)
	a := newAdapter(t, f, true)
	hub := &fakeHub{channels: []string{"streamer"}, grants: map[string]string{"streamer": "other-token"}}
	running(t, a, hub)
	if code := post(t, a.Webhook(), "m1", "chat.message.sent", time.Now(), chatMsg(42, "viewer", "!rpg"), false); code != 200 {
		t.Fatalf("webhook = %d", code)
	}
	if lines, _ := hub.snapshot(); len(lines) != 0 {
		t.Fatalf("played a channel granted by another account: %+v", lines)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.subscribed) != 0 {
		t.Fatalf("subscribed through the wrong account: %v", f.subscribed)
	}
}

func TestConfig(t *testing.T) {
	cfg, err := server.Parse([]byte("store: memory\nadapters:\n  - {name: k, type: kick, max_age: 2m}\nworlds: [{id: a}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	if err := cfg.Adapters[0].Decode(&c); err != nil {
		t.Fatal(err)
	}
	if err := c.defaults(); err != nil || time.Duration(c.MaxAge) != 2*time.Minute || c.APIURL != defaultAPIURL {
		t.Fatalf("config = %+v, %v", c, err)
	}
	bad := func(v any) error { v.(*Config).PublicKey = "not pem"; return nil }
	if _, err := New()("k", bad, slog.Default()); err == nil {
		t.Fatal("a bad public_key was accepted")
	}
	if clip("ok") != "ok" || len([]rune(clip(strings.Repeat("z", 600)))) != maxLen {
		t.Fatal("clip")
	}
}
