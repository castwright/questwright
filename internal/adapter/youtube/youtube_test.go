package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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

// fakeYouTube is the Data API: channels, liveBroadcasts and liveChat/messages.
// Tokens: "streamer-token" owns UCstreamer, "bot-token" owns UCbot,
// "other-token" owns UCother.
type fakeYouTube struct {
	srv *httptest.Server

	mu        sync.Mutex
	live      bool
	ended     bool
	backlog   []map[string]any
	queue     []map[string]any
	said      []map[string]any // what's been in the chat since; a page token is a place in it
	expired   bool             // tokens don't work any more
	forgot    bool             // page tokens don't work, once
	served    int              // message pages served
	paid      []map[string]any // superChatEvents, newest first
	noPaid    bool             // superChatEvents fails
	paidAsked int
	discovers map[string]int
	inserted  []string // "token chatID text"
}

var owners = map[string]string{"streamer-token": "UCstreamer", "bot-token": "UCbot", "other-token": "UCother"}

func newFakeYouTube(t *testing.T) *fakeYouTube {
	f := &fakeYouTube{discovers: map[string]int{}}
	tokenOf := func(r *http.Request) string { return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /channels", func(w http.ResponseWriter, r *http.Request) {
		id, ok := owners[tokenOf(r)]
		if !ok || r.URL.Query().Get("mine") != "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]string{{"id": id}}})
	})
	mux.HandleFunc("GET /liveBroadcasts", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.discovers[tokenOf(r)]++
		if f.expired {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		items := []any{}
		if f.live && r.URL.Query().Get("broadcastStatus") == "active" {
			items = append(items, map[string]any{"snippet": map[string]string{"liveChatId": "chat1"}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	mux.HandleFunc("GET /liveChat/messages", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.expired {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if f.ended {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"message":"ended","errors":[{"reason":"liveChatEnded"}]}}`)
			return
		}
		f.said, f.queue = append(f.said, f.queue...), nil
		items := slices.Concat(f.backlog, f.said)
		if page := r.URL.Query().Get("pageToken"); page != "" {
			at, err := strconv.Atoi(page)
			if err != nil || f.forgot {
				f.forgot = false
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			items = f.said[at:]
		}
		f.served++
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "nextPageToken": strconv.Itoa(len(f.said)), "pollingIntervalMillis": 1})
	})
	mux.HandleFunc("GET /superChatEvents", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.paidAsked++
		if f.noPaid {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": f.paid})
	})
	mux.HandleFunc("POST /liveChat/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Snippet struct {
				LiveChatID         string `json:"liveChatId"`
				TextMessageDetails struct {
					MessageText string `json:"messageText"`
				} `json:"textMessageDetails"`
			} `json:"snippet"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.inserted = append(f.inserted, tokenOf(r)+" "+body.Snippet.LiveChatID+" "+body.Snippet.TextMessageDetails.MessageText)
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{}`)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeYouTube) set(fn func(f *fakeYouTube)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeYouTube) get(fn func(f *fakeYouTube) bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fn(f)
}

func item(typ, author, name string, snippet map[string]any) map[string]any {
	sn := map[string]any{"type": typ}
	for k, v := range snippet {
		sn[k] = v
	}
	return map[string]any{"snippet": sn, "authorDetails": map[string]string{"channelId": author, "displayName": name}}
}

func text(author, name, msg string) map[string]any {
	return item("textMessageEvent", author, name, map[string]any{"displayMessage": msg})
}

type fakeHub struct {
	channels []string
	grants   map[string]string
	bot      string
	botErr   error // BotGrant fails with it
	pageOnly bool

	mu       sync.Mutex
	grantErr error // what reading any channel's grant gives, if set
	asked    int   // times a channel's grant was read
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

func (h *fakeHub) everLive() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.live, func(s string) bool { return strings.HasSuffix(s, ":true") })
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

func (h *fakeHub) PageOnly(string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pageOnly
}

func (h *fakeHub) AppToken(context.Context) (oauth2.TokenSource, error) {
	return nil, errors.New("not used here")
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
	defer h.mu.Unlock()
	h.asked++
	if h.grantErr != nil {
		return nil, h.grantErr
	}
	tok, ok := h.grants[ch]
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

func start(t *testing.T, f *fakeYouTube, hub *fakeHub, tweaks ...func(*Config)) *Adapter {
	t.Helper()
	decode := func(v any) error {
		c := v.(*Config)
		c.APIURL = f.srv.URL
		c.DiscoverInterval = Duration(10 * time.Millisecond)
		c.MinPollInterval = Duration(5 * time.Millisecond)
		c.Rate = Rate{Burst: 100, PerSecond: 100}
		c.DailyQuota = 1e12 // no pacing, unless a test asks for it
		for _, tweak := range tweaks {
			tweak(c)
		}
		return nil
	}
	a, err := New()("youtube", decode, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, hub) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Run didn't return after cancel")
		}
	})
	return a.(*Adapter)
}

func streamerHub() *fakeHub {
	return &fakeHub{channels: []string{"UCstreamer"}, grants: map[string]string{"UCstreamer": "streamer-token"}, bot: "bot-token"}
}

// Offline until the broadcast starts; then chat and paid events come in, the
// backlog from before we arrived and our own lines don't.
func TestLiveChatIn(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.backlog = []map[string]any{text("UCold", "Old Timer", "from before")} })
	hub := streamerHub()
	start(t, f, hub)

	waitFor(t, "a few offline checks", func() bool { return f.get(func(f *fakeYouTube) bool { return f.discovers["streamer-token"] >= 2 }) })
	f.set(func(f *fakeYouTube) { f.live = true })
	waitFor(t, "the backlog page", func() bool { return f.get(func(f *fakeYouTube) bool { return f.served >= 1 }) })
	f.set(func(f *fakeYouTube) {
		f.queue = []map[string]any{
			text("UCviewer", "@Some Viewer", "!rpg"),
			text("UCbot", "questwright", "welcome to the grind"),
			item("superChatEvent", "UCfan", "Fan", map[string]any{"superChatDetails": map[string]any{"amountMicros": "5000000", "currency": "USD"}}),
			item("superStickerEvent", "UCfan", "Fan", map[string]any{"superStickerDetails": map[string]any{"amountMicros": "1000000000", "currency": "JPY", "tier": 3}}),
			item("newSponsorEvent", "UCnew", "Newbie", nil),
			item("membershipGiftingEvent", "UCgift", "Gifter", map[string]any{"membershipGiftingDetails": map[string]any{"giftMembershipsCount": 3}}),
			item("chatEndedEvent", "UCstreamer", "Streamer", nil),
		}
	})
	waitFor(t, "five events", func() bool { _, e := hub.snapshot(); return len(e) >= 4 })
	lines, events := hub.snapshot()
	if len(lines) != 1 {
		t.Fatalf("lines = %+v; want only the viewer's (backlog and own line skipped)", lines)
	}
	if m := lines[0]; m.Channel != "UCstreamer" || m.Nick != "Some_Viewer" || m.Account != "UCviewer" || m.Text != "!rpg" {
		t.Fatalf("line = %+v", m)
	}
	want := []game.StreamEvent{
		{Kind: game.SuperChat, Channel: "UCstreamer", Actor: "Fan", Account: "UCfan", Amount: 500, Count: 1},
		{Kind: game.SuperChat, Channel: "UCstreamer", Actor: "Fan", Account: "UCfan", Amount: 500, Count: 1},
		{Kind: game.Member, Channel: "UCstreamer", Actor: "Newbie", Account: "UCnew", Count: 1},
		{Kind: game.Gift, Channel: "UCstreamer", Actor: "Gifter", Account: "UCgift", Count: 3},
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

// Only dollars are taken at face value: 1,000 yen isn't $1,000.
func TestPaymentCents(t *testing.T) {
	for _, tt := range []struct {
		name string
		p    payment
		want int64
	}{
		{"dollars are exact", payment{7_500_000, "USD", 3}, 750},
		{"yen go by tier", payment{1_000_000_000, "JPY", 3}, 500},
		{"smallest tier", payment{90_000_000, "INR", 1}, 100},
		{"past the last tier", payment{50_000_000_000, "JPY", 11}, 10000},
		{"no tier", payment{1_000_000_000, "JPY", 0}, 100},
		{"no currency", payment{AmountMicros: 1_000_000_000}, 100},
		{"nothing paid", payment{0, "JPY", 3}, 0},
	} {
		if got := tt.p.cents(); got != tt.want {
			t.Errorf("%s: %+v = %d cents; want %d", tt.name, tt.p, got, tt.want)
		}
	}
}

// Replies go out as the bot to the live chat; with nothing live they're dropped.
func TestRepliesAsBotWhileLive(t *testing.T) {
	f := newFakeYouTube(t)
	a := start(t, f, streamerHub())
	a.Say("youtube", "UCstreamer", "too early")
	a.Say("youtube", "UCnobody", "next") // once this is picked up, the first one was dealt with
	waitFor(t, "the early reply to be dropped", func() bool { return len(a.out) == 0 })
	f.set(func(f *fakeYouTube) { f.live = true })
	waitFor(t, "live", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.live["UCstreamer"] != nil })
	a.Say("youtube", "UCstreamer", strings.Repeat("x", 250))
	waitFor(t, "a reply", func() bool { return f.get(func(f *fakeYouTube) bool { return len(f.inserted) > 0 }) })
	f.mu.Lock()
	got := f.inserted
	f.mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "bot-token chat1 xxx") || len([]rune(strings.TrimPrefix(got[0], "bot-token chat1 "))) != maxLen {
		t.Fatalf("inserted = %q; want one clipped reply as the bot (the offline one dropped)", got)
	}
}

// Without a bot account, the streamer's grant replies.
func TestRepliesAsStreamerWithoutBot(t *testing.T) {
	f := newFakeYouTube(t)
	hub := streamerHub()
	hub.bot = ""
	f.set(func(f *fakeYouTube) { f.live = true })
	a := start(t, f, hub)
	waitFor(t, "live", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.live["UCstreamer"] != nil })
	a.Say("youtube", "UCstreamer", "hi")
	waitFor(t, "a reply", func() bool { return f.get(func(f *fakeYouTube) bool { return len(f.inserted) > 0 }) })
	if got := f.inserted[0]; got != "streamer-token chat1 hi" {
		t.Fatalf("inserted = %q", got)
	}
}

// When the chat ends, the adapter goes back to waiting for the next broadcast.
func TestChatEndGoesBackToWaiting(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	a := start(t, f, streamerHub())
	waitFor(t, "live", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.live["UCstreamer"] != nil })
	f.set(func(f *fakeYouTube) { f.ended, f.live = true, false })
	waitFor(t, "offline again", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.live["UCstreamer"] == nil })
	n := 0
	f.set(func(f *fakeYouTube) { n = f.discovers["streamer-token"] })
	waitFor(t, "more offline checks", func() bool { return f.get(func(f *fakeYouTube) bool { return f.discovers["streamer-token"] > n }) })
}

// YouTube can list a broadcast after its chat has ended. That's no reason to ask
// any faster than usual.
func TestEndedChatStillListed(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live, f.ended = true, true })
	hub := streamerHub()
	start(t, f, hub) // asks every 10ms
	time.Sleep(300 * time.Millisecond)
	n := 0
	f.set(func(f *fakeYouTube) { n = f.discovers["streamer-token"] })
	if n < 2 || n > 31 {
		t.Errorf("asked %d times in 300ms; want about 30 at the most", n)
	}
	// Saying it's live would have the streamer's other channels looked at, and
	// two like this would wake each other for ever.
	if hub.everLive() {
		t.Error("it said it was live, with its chat over")
	}
}

// Once YouTube turns the grant down, the channel isn't live as far as we can tell,
// and its chat isn't asked for again until the grant works.
func TestDeadGrantIsNotLive(t *testing.T) {
	f := newFakeYouTube(t)
	hub := streamerHub()
	f.set(func(f *fakeYouTube) { f.live = true })
	start(t, f, hub)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	f.set(func(f *fakeYouTube) { f.expired = true })
	waitFor(t, "not live", func() bool { return hub.lastLive() == "UCstreamer:false" })
	f.set(func(f *fakeYouTube) { f.expired = false })
	waitFor(t, "live again", func() bool { return hub.lastLive() == "UCstreamer:true" })
}

// A channel connected with another YouTube account isn't watched; one with no
// grant is skipped.
func TestGrantMismatchAndMissing(t *testing.T) {
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := &fakeHub{channels: []string{"UCstreamer", "UCnobody"}, grants: map[string]string{"UCstreamer": "other-token"}}
	start(t, f, hub)
	time.Sleep(50 * time.Millisecond)
	if f.get(func(f *fakeYouTube) bool { return f.discovers["other-token"] > 0 }) {
		t.Fatal("watched a channel through another account's grant")
	}
}

func TestNickOfAndClip(t *testing.T) {
	for in, want := range map[string]string{"@Some Handle": "Some_Handle", "plain": "plain", "  spaced  out ": "spaced_out"} {
		if got := nickOf(in); got != want {
			t.Errorf("nickOf(%q) = %q; want %q", in, got, want)
		}
	}
	if got := []rune(nickOf(strings.Repeat("é", 50))); len(got) != maxNickLen {
		t.Errorf("long nick kept %d runes", len(got))
	}
	if clip("short") != "short" || len([]rune(clip(strings.Repeat("y", 300)))) != maxLen {
		t.Error("clip")
	}
}

func TestConfig(t *testing.T) {
	cfg, err := server.Parse([]byte("store: memory\nadapters:\n  - {name: yt, type: youtube, discover_interval: 2m, min_poll_interval: 10s}\nworlds: [{id: a}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	if err := cfg.Adapters[0].Decode(&c); err != nil {
		t.Fatal(err)
	}
	if err := c.defaults(); err != nil || time.Duration(c.DiscoverInterval) != 2*time.Minute || time.Duration(c.MinPollInterval) != 10*time.Second || c.APIURL != defaultAPIURL {
		t.Fatalf("config = %+v, %v", c, err)
	}
	bad := Config{MinPollInterval: -1}
	if bad.defaults() == nil {
		t.Fatal("negative interval accepted")
	}
}

// Broadcast state follows discovery: off, on, then off when the chat ends.
func TestLiveStatus(t *testing.T) {
	f := newFakeYouTube(t)
	hub := streamerHub()
	start(t, f, hub)
	waitFor(t, "offline", func() bool { return hub.lastLive() == "UCstreamer:false" })
	f.set(func(f *fakeYouTube) { f.live = true })
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	f.set(func(f *fakeYouTube) { f.live, f.ended = false, true })
	waitFor(t, "offline again", func() bool { return hub.lastLive() == "UCstreamer:false" })
}

// Channels come and go without the others' broadcasts being picked up again.
func TestRebind(t *testing.T) {
	f := newFakeYouTube(t)
	hub := streamerHub()
	hub.grants["UCother"] = "other-token"
	a := start(t, f, hub)
	checks := func(token string) (n int) {
		f.set(func(f *fakeYouTube) { n = f.discovers[token] })
		return n
	}
	f.set(func(f *fakeYouTube) { f.live = true })
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	first := checks("streamer-token")

	hub.setChannels("UCstreamer", "UCother")
	a.Rebind("UCother")
	waitFor(t, "the new channel live", func() bool { return hub.lastLive() == "UCother:true" })
	hub.setChannels("UCstreamer")
	a.Rebind("UCother")
	waitFor(t, "the new channel let go", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.live["UCother"] == nil })
	n := checks("other-token")
	time.Sleep(50 * time.Millisecond)
	if checks("other-token") != n {
		t.Error("still watching an unbound channel")
	}
	if got := checks("streamer-token"); got != first {
		t.Errorf("the first channel's broadcast was looked up again (%d → %d)", first, got)
	}
}

func (h *fakeHub) setGrantErr(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.grantErr = err
}

func (h *fakeHub) grantReads() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked
}

// quickRetries makes failed grant reads come round fast. Call it before start,
// so the adapter has stopped by the time it's put back.
func quickRetries(t *testing.T) {
	t.Helper()
	old := retryAfter
	retryAfter = 10 * time.Millisecond
	t.Cleanup(func() { retryAfter = old })
}

// Not being able to read a grant right now isn't the same as not having one.
func TestUnreadableGrantIsRetried(t *testing.T) {
	quickRetries(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	hub.grantErr = errors.New("the store is away")
	start(t, f, hub)
	waitFor(t, "a second try", func() bool { return hub.grantReads() >= 2 })
	hub.setGrantErr(nil)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
}

// A channel that needs a new sign-in is left alone until it's bound again.
func TestMissingGrantIsNotRetried(t *testing.T) {
	quickRetries(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	hub.grantErr = fmt.Errorf("no grant stored: %w", connections.ErrReconnect)
	a := start(t, f, hub)
	waitFor(t, "the grant to be read", func() bool { return hub.grantReads() == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := hub.grantReads(); n != 1 {
		t.Fatalf("the grant was read %d times; only a new sign-in will help", n)
	}
	hub.setGrantErr(nil)
	a.Rebind("UCstreamer")
	waitFor(t, "live once connected", func() bool { return hub.lastLive() == "UCstreamer:true" })
}

// Unbinding a channel stops the retries.
func TestUnbindStopsGrantRetries(t *testing.T) {
	quickRetries(t)
	hub := streamerHub()
	hub.grantErr = errors.New("the store is away")
	a := start(t, newFakeYouTube(t), hub)
	waitFor(t, "a second try", func() bool { return hub.grantReads() >= 2 })
	hub.setChannels()
	a.Rebind("UCstreamer")
	waitFor(t, "the retries to stop", func() bool {
		n := hub.grantReads()
		time.Sleep(100 * time.Millisecond)
		return hub.grantReads() == n
	})
}

func onlyWhenTold(c *Config) { c.DiscoverInterval = 0 }

// quickLooks speeds up the looking once a channel is going live. Call it before
// start, so the adapter has stopped by the time it's put back.
func quickLooks(t *testing.T, every, during time.Duration) {
	t.Helper()
	e, d := lookEvery, lookFor
	lookEvery, lookFor = every, during
	t.Cleanup(func() { lookEvery, lookFor = e, d })
}

func (f *fakeYouTube) looks() (n int) {
	f.set(func(f *fakeYouTube) { n = f.discovers["streamer-token"] })
	return n
}

// Off air it asks YouTube nothing, past the one look when it starts.
func TestOffAirCostsNothing(t *testing.T) {
	quickLooks(t, 5*time.Millisecond, 100*time.Millisecond)
	f, hub := newFakeYouTube(t), streamerHub()
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "the first look", func() bool { return hub.lastLive() == "UCstreamer:false" })
	time.Sleep(150 * time.Millisecond)
	if n := f.looks(); n != 1 {
		t.Fatalf("looked %d times off air; want once", n)
	}
	// Told, it looks for a while, and gives up if nothing comes of it.
	a.GoingLive("UCstreamer")
	waitFor(t, "a few looks", func() bool { return f.looks() > 3 })
	time.Sleep(2 * lookFor)
	n := f.looks()
	time.Sleep(lookFor)
	if got := f.looks(); got != n {
		t.Errorf("still looking long after it was told (%d → %d)", n, got)
	}
}

// Told it's going live, it finds the broadcast once YouTube has it, reads it to
// the end, and goes quiet. The next stream works the same.
func TestGoingLiveStartsReading(t *testing.T) {
	quickLooks(t, 5*time.Millisecond, 300*time.Millisecond)
	f, hub := newFakeYouTube(t), streamerHub()
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "the first look", func() bool { return hub.lastLive() == "UCstreamer:false" })
	for range 2 {
		n := f.looks()
		a.GoingLive("UCstreamer")
		waitFor(t, "a look before the broadcast is up", func() bool { return f.looks() > n })
		f.set(func(f *fakeYouTube) { f.live, f.ended = true, false })
		waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
		a.GoingLive("UCstreamer") // saying it again changes nothing
		f.set(func(f *fakeYouTube) { f.live, f.ended = false, true })
		waitFor(t, "off air", func() bool { return hub.lastLive() == "UCstreamer:false" })
		time.Sleep(2 * lookFor)
		n = f.looks()
		time.Sleep(50 * time.Millisecond)
		if got := f.looks(); got != n {
			t.Errorf("still looking after the stream (%d → %d)", n, got)
		}
	}
}

// Restarted in the middle of a stream, it carries on without being told.
func TestAlreadyLiveAtStart(t *testing.T) {
	f, hub := newFakeYouTube(t), streamerHub()
	f.set(func(f *fakeYouTube) { f.live = true })
	start(t, f, hub, onlyWhenTold)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
}

// A broadcast that drops and comes back is found again, without being told.
func TestRestartedBroadcastIsFound(t *testing.T) {
	quickLooks(t, 5*time.Millisecond, 2*time.Second)
	f, hub := newFakeYouTube(t), streamerHub()
	f.set(func(f *fakeYouTube) { f.live = true })
	start(t, f, hub, onlyWhenTold)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	f.set(func(f *fakeYouTube) { f.live, f.ended = false, true })
	waitFor(t, "off air", func() bool { return hub.lastLive() == "UCstreamer:false" })
	f.set(func(f *fakeYouTube) { f.live, f.ended = true, false })
	waitFor(t, "live again", func() bool { return hub.lastLive() == "UCstreamer:true" })
}

// Told it's going live while it waits out a failure, it looks then, but not
// twice in a hurry.
func TestToldDuringBackoff(t *testing.T) {
	gap := wakeGap
	wakeGap = 200 * time.Millisecond
	t.Cleanup(func() { wakeGap = gap })
	f, hub := newFakeYouTube(t), streamerHub()
	f.set(func(f *fakeYouTube) { f.expired = true })
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "a look that fails", func() bool { return f.looks() == 1 })
	for range 10 {
		a.GoingLive("UCstreamer")
		time.Sleep(5 * time.Millisecond)
	}
	if n := f.looks(); n != 1 {
		t.Errorf("%d looks within the gap; want 1", n)
	}
	f.set(func(f *fakeYouTube) { f.expired, f.live = false, true })
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
}
