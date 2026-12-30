package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/oauth2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/server"
	"github.com/castwright/questwright/presence"
)

// fakeTwitch is id.twitch.tv, the Helix API and the EventSub WebSocket in one
// httptest server. Tokens are "bot-token" (login qwbot, ID 900) and
// "streamer-token" (login streamer, ID 100).
type fakeTwitch struct {
	t   *testing.T
	srv *httptest.Server

	mu           sync.Mutex
	sessions     map[string]*websocket.Conn // session ID → conn
	owner        map[string]string          // session ID → token that subscribed on it
	subs         []string                   // "type@token"
	sent         []string                   // "broadcaster sender text"
	chatters     []chatter
	chattersRead int      // times the list's been read
	live         []string // user IDs on air
	nextID       int
	deleted      []string // subscription IDs
	stuck        int      // how many unsubscribes fail
	usersOK      bool     // GET /users works
	revoked      map[string]bool
	made         map[string]string // session, type and broadcaster → subscription ID
	noApp        map[string]bool   // broadcaster ID → it won't take the app's token
	badged       []string          // lines sent with the app's token
	flaky        string            // event type whose next subscription fails
	closed       map[string]bool   // broadcaster ID → its chat takes a grant it hasn't given
	conduits     map[string]string // conduit ID → the session its shard sends to
	dropped      []string          // conduits deleted
	attached     []string          // "conduit session", every time a shard is attached
	noConduits   bool              // the app has five already
	noShards     bool              // shards are turned down
	slowShards   time.Duration     // how long attaching one takes
	busyShards   int               // attaching fails this many times
}

var identities = map[string]identity{
	"bot-token":      {ClientID: "cid", Login: "qwbot", UserID: "900"},
	"streamer-token": {ClientID: "cid", Login: "streamer", UserID: "100"},
	"app-token":      {ClientID: "cid"},
	"other-token":    {ClientID: "cid", Login: "somebodyelse", UserID: "555"},
	"second-token":   {ClientID: "cid", Login: "second", UserID: "200"},
}

func newFakeTwitch(t *testing.T) *fakeTwitch {
	f := &fakeTwitch{t: t, sessions: map[string]*websocket.Conn{}, owner: map[string]string{}, usersOK: true, revoked: map[string]bool{},
		made: map[string]string{}, conduits: map[string]string{}, closed: map[string]bool{}, noApp: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /oauth2/validate", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "OAuth ")
		id, ok := identities[tok]
		f.mu.Lock()
		revoked := f.revoked[tok]
		f.mu.Unlock()
		if !ok || revoked {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(id)
	})
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") == "client_credentials" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "app-token", "expires_in": 5000000, "token_type": "bearer"})
			return
		}
		tok := map[string]string{"bot-code": "bot-token", "streamer-code": "streamer-token", "second-code": "second-token"}[r.PostForm.Get("code")]
		if tok == "" || r.PostForm.Get("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "refresh_token": "r", "expires_in": 14400, "token_type": "bearer"})
	})
	mux.HandleFunc("POST /oauth2/revoke", func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("client_id") != "cid" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.revoked[r.PostFormValue("token")] = true
		f.mu.Unlock()
	})
	mux.HandleFunc("GET /helix/users", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		working := f.usersOK
		f.mu.Unlock()
		if !working {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var data []user
		if !r.URL.Query().Has("login") { // whose token is this?
			id := identities[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			data = append(data, user{ID: id.UserID, Login: id.Login})
		}
		for _, l := range r.URL.Query()["login"] {
			if strings.Contains(l, "!") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"status":400,"message":"Invalid login names, emails or IDs in request"}`)
				return
			}
			for _, id := range identities {
				if id.Login == l {
					data = append(data, user{ID: id.UserID, Login: l})
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	mux.HandleFunc("GET /helix/streams", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		data := []map[string]string{}
		for _, id := range r.URL.Query()["user_id"] {
			if slices.Contains(f.live, id) {
				data = append(data, map[string]string{"user_id": id})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	mux.HandleFunc("POST /helix/eventsub/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Type      string            `json:"type"`
			Condition map[string]string `json:"condition"`
			Transport struct {
				SessionID string `json:"session_id"`
				ConduitID string `json:"conduit_id"`
			} `json:"transport"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Header.Get("Client-Id") != "cid" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		who := body.Condition["broadcaster_user_id"]
		to := body.Transport.SessionID + body.Transport.ConduitID
		key := to + " " + body.Type + " " + who
		f.mu.Lock()
		status := 0
		_, open := f.conduits[body.Transport.ConduitID]
		switch {
		case (tok == "app-token") != (body.Transport.ConduitID != ""):
			status = http.StatusBadRequest // sessions are for people's tokens, conduits for the app's
		case tok == "app-token" && !open:
			status = http.StatusNotFound
		case f.made[key] != "":
			status = http.StatusConflict
		case body.Type == "channel.chat.message" && f.closed[who]:
			status = http.StatusForbidden
		case f.flaky == body.Type:
			f.flaky = ""
			status = http.StatusServiceUnavailable
		}
		if status != 0 {
			f.mu.Unlock()
			w.WriteHeader(status)
			return
		}
		f.made[key] = body.Type + "/" + who
		f.subs = append(f.subs, body.Type+"@"+tok)
		f.owner[to] = tok
		f.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		if who != "100" { // Twitch always answers with an ID; the first channel checks we cope without
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": body.Type + "/" + who}}})
		}
	})
	mux.HandleFunc("POST /helix/eventsub/conduits", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Header.Get("Authorization") != "Bearer app-token":
			w.WriteHeader(http.StatusUnauthorized)
			return
		case f.noConduits:
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		f.nextID++
		id := fmt.Sprintf("conduit%d", f.nextID)
		f.conduits[id] = ""
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": id, "shard_count": 1}}})
	})
	mux.HandleFunc("PATCH /helix/eventsub/conduits/shards", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ConduitID string `json:"conduit_id"`
			Shards    []struct {
				ID        string            `json:"id"`
				Transport map[string]string `json:"transport"`
			} `json:"shards"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		slow := f.slowShards
		f.mu.Unlock()
		time.Sleep(slow)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.busyShards > 0 {
			f.busyShards--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if _, ok := f.conduits[body.ConduitID]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		session := body.Shards[0].Transport["session_id"]
		if f.noShards || body.Shards[0].ID != "0" || f.sessions[session] == nil {
			_, _ = io.WriteString(w, `{"data":[],"errors":[{"id":"0","message":"session does not exist","code":"invalid_parameter"}]}`)
			return
		}
		f.conduits[body.ConduitID] = session
		f.attached = append(f.attached, body.ConduitID+" "+session)
		_, _ = io.WriteString(w, `{"data":[{"id":"0"}],"errors":[]}`)
	})
	mux.HandleFunc("DELETE /helix/eventsub/conduits", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.URL.Query().Get("id")
		delete(f.conduits, id)
		f.dropped = append(f.dropped, id)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /helix/eventsub/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if f.stuck > 0 {
			f.stuck--
			f.mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		f.deleted = append(f.deleted, r.URL.Query().Get("id"))
		maps.DeleteFunc(f.made, func(_, id string) bool { return id == r.URL.Query().Get("id") })
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /helix/chat/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		line := body["broadcaster_id"] + " " + body["sender_id"] + " " + body["message"]
		if r.Header.Get("Authorization") == "Bearer app-token" {
			if f.noApp[body["broadcaster_id"]] {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.badged = append(f.badged, line)
		}
		f.sent = append(f.sent, line)
		_, _ = io.WriteString(w, `{"data":[{"is_sent":true}]}`)
	})
	mux.HandleFunc("GET /helix/chat/chatters", func(w http.ResponseWriter, r *http.Request) {
		if m := r.URL.Query().Get("moderator_id"); m != "100" && m != "200" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.mu.Lock()
		f.chattersRead++
		list := append([]chatter(nil), f.chatters...)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"data": list, "pagination": map[string]string{}})
	})
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.nextID++
		id := fmt.Sprintf("s%d", f.nextID)
		f.sessions[id] = conn
		if old := r.URL.Query().Get("from"); old != "" {
			f.owner[id] = f.owner[old] // a reconnect keeps its subscriptions
		}
		f.mu.Unlock()
		f.write(conn, map[string]any{
			"metadata": map[string]string{"message_type": "session_welcome", "message_id": "w-" + id},
			"payload":  map[string]any{"session": map[string]any{"id": id, "keepalive_timeout_seconds": 10}},
		})
		for { // drain until the client goes
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeTwitch) write(conn *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = conn.WriteMessage(websocket.TextMessage, b)
}

// sessionOf waits for the session the given token subscribed on.
func (f *fakeTwitch) sessionOf(token string) string {
	f.t.Helper()
	var id string
	waitFor(f.t, "a session subscribed with "+token, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		best := 0
		for sid, tok := range f.owner {
			var n int
			_, _ = fmt.Sscanf(sid, "s%d", &n)
			if tok == token && n > best && f.sessions[sid] != nil {
				id, best = sid, n
			}
		}
		return id != ""
	})
	return id
}

func (f *fakeTwitch) notify(session, msgID, typ string, event any) {
	f.mu.Lock()
	conn := f.sessions[session]
	f.mu.Unlock()
	f.write(conn, map[string]any{
		"metadata": map[string]string{"message_type": "notification", "message_id": msgID, "subscription_type": typ},
		"payload":  map[string]any{"subscription": map[string]string{"type": typ}, "event": event},
	})
}

func (f *fakeTwitch) subscriptions() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.subs, " ")
}

func (f *fakeTwitch) sentLines() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sent, "\n")
}

func (f *fakeTwitch) setChatters(cs ...chatter) {
	f.mu.Lock()
	f.chatters = cs
	f.mu.Unlock()
}

// fakeHub records what the adapter hands over.
type fakeHub struct {
	channels []string
	grants   map[string]string // channel → token
	botToken string
	noApp    bool  // AppToken fails
	grantErr error // ChannelGrant fails with it

	mu       sync.Mutex
	lines    []chat.Message
	events   []game.StreamEvent
	live     []string // "channel:true" as reported
	presence []string
	pageOnly map[string]bool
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

func (h *fakeHub) Presence(channel string) presence.Sink { return hubSink{h, channel} }
func (h *fakeHub) Rename(string, string)                 {}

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

func (h *fakeHub) PageOnly(channel string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pageOnly[strings.ToLower(channel)]
}

func (h *fakeHub) setPageOnly(channel string, on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pageOnly = map[string]bool{channel: on}
}

func (h *fakeHub) AppToken(context.Context) (oauth2.TokenSource, error) {
	if h.noApp {
		return nil, errors.New("no provider")
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "app-token"}), nil
}

func (h *fakeHub) BotGrant(context.Context) (oauth2.TokenSource, error) {
	if h.botToken == "" {
		return nil, errors.New("no grant: needs reconnecting")
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: h.botToken}), nil
}

func (h *fakeHub) ChannelGrant(_ context.Context, channel string) (oauth2.TokenSource, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.grantErr != nil {
		return nil, h.grantErr
	}
	tok, ok := h.grants[channel]
	if !ok {
		return nil, fmt.Errorf("no grant: %w", connections.ErrReconnect)
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: tok}), nil
}

type hubSink struct {
	h       *fakeHub
	channel string
}

func (s hubSink) Present(_, nick, account, _ string) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	s.h.presence = append(s.h.presence, "+"+s.channel+":"+nick+"/"+account)
}

func (s hubSink) Absent(_, nick, _ string, reason presence.AbsentReason) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	s.h.presence = append(s.h.presence, "-"+s.channel+":"+nick+"/"+reason.String())
}

func (h *fakeHub) snapshot() ([]chat.Message, []game.StreamEvent, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]chat.Message(nil), h.lines...), append([]game.StreamEvent(nil), h.events...), strings.Join(h.presence, " ")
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

func newTestAdapter(t *testing.T, f *fakeTwitch) *Adapter {
	t.Helper()
	decode := func(v any) error {
		c := v.(*Config)
		c.APIURL, c.IDURL = f.srv.URL+"/helix", f.srv.URL
		c.EventSubURL = "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws"
		c.ChattersInterval = Duration(20 * time.Millisecond)
		c.Rate = Rate{Burst: 100, PerSecond: 100}
		return nil
	}
	a, err := New()("twitch-main", decode, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return a.(*Adapter)
}

func run(t *testing.T, a *Adapter, hub adapter.Hub) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, hub) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() {
			cancel()
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				err = errors.New("Run didn't return after cancel")
			}
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func connectedHub() *fakeHub {
	return &fakeHub{channels: []string{"Streamer"}, botToken: "bot-token", grants: map[string]string{"Streamer": "streamer-token", "streamer": "streamer-token"}}
}

// Chat in over EventSub, out through Helix as the bot.
func TestChatInAndOut(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	a := newTestAdapter(t, f)
	stop := run(t, a, hub)

	bot := f.sessionOf("bot-token")
	if !strings.Contains(f.subscriptions(), "channel.chat.message@bot-token") {
		t.Fatalf("subscriptions = %s", f.subscriptions())
	}
	msg := map[string]any{
		"broadcaster_user_login": "streamer", "chatter_user_id": "42", "chatter_user_login": "viewer",
		"message": map[string]string{"text": "!rpg"},
	}
	f.notify(bot, "m1", "channel.chat.message", msg)
	f.notify(bot, "m1", "channel.chat.message", msg) // Twitch may deliver one twice
	f.notify(bot, "m2", "channel.chat.message", map[string]any{
		"broadcaster_user_login": "streamer", "chatter_user_id": "900", "chatter_user_login": "qwbot",
		"message": map[string]string{"text": "my own line"},
	})
	f.notify(bot, "m3", "channel.chat.message", map[string]any{
		"broadcaster_user_login": "streamer", "chatter_user_id": "43", "chatter_user_login": "other",
		"message": map[string]string{"text": "hi"},
	})
	waitFor(t, "two chat lines", func() bool { l, _, _ := hub.snapshot(); return len(l) >= 2 })
	lines, _, _ := hub.snapshot()
	if len(lines) != 2 {
		t.Fatalf("delivered %d lines; want 2 (duplicate and own line dropped): %+v", len(lines), lines)
	}
	if m := lines[0]; m.Channel != "streamer" || m.Nick != "viewer" || m.Account != "42" || m.Text != "!rpg" || m.Self != "qwbot" {
		t.Fatalf("line = %+v", m)
	}

	a.Say("twitch-main", "Streamer", "welcome to the grind, viewer.")
	a.Action("twitch-main", "streamer", "waves")
	waitFor(t, "two sends", func() bool { return strings.Count(f.sentLines(), "\n") >= 1 })
	if got := f.sentLines(); got != "100 900 welcome to the grind, viewer.\n100 900 * waves" {
		t.Fatalf("sent =\n%s", got)
	}
	if err := stop(); err != nil {
		t.Fatalf("Run = %v; want nil on cancel", err)
	}
}

// The streamer's grant reads subs, gifts, cheers, raids and follows.
func TestStreamEvents(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)

	ev := f.sessionOf("streamer-token")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	for _, typ := range []string{"channel.subscribe", "channel.subscription.message", "channel.subscription.gift", "channel.cheer", "channel.raid", "channel.follow"} {
		if !strings.Contains(f.subscriptions(), typ+"@streamer-token") {
			t.Fatalf("missing %s; subscriptions = %s", typ, f.subscriptions())
		}
	}
	f.notify(ev, "e1", "channel.subscribe", map[string]any{"user_id": "42", "user_login": "viewer", "is_gift": false})
	f.notify(ev, "e2", "channel.subscribe", map[string]any{"user_id": "44", "user_login": "giftee", "is_gift": true})
	f.notify(ev, "e3", "channel.subscription.gift", map[string]any{"user_id": "43", "user_login": "gifter", "total": 5})
	f.notify(ev, "e4", "channel.cheer", map[string]any{"is_anonymous": true, "bits": 500})
	f.notify(ev, "e5", "channel.raid", map[string]any{"from_broadcaster_user_id": "77", "from_broadcaster_user_login": "raider", "viewers": 30})
	f.notify(ev, "e6", "channel.follow", map[string]any{"user_id": "45", "user_login": "follower"})
	waitFor(t, "five stream events", func() bool { _, e, _ := hub.snapshot(); return len(e) >= 5 })
	_, events, _ := hub.snapshot()
	want := []game.StreamEvent{
		{Kind: game.Sub, Channel: "streamer", Actor: "viewer", Account: "42", Count: 1},
		{Kind: game.Gift, Channel: "streamer", Actor: "gifter", Account: "43", Count: 5},
		{Kind: game.Cheer, Channel: "streamer", Amount: 500, Count: 1},
		{Kind: game.Raid, Channel: "streamer", Actor: "raider", Account: "77", Count: 30},
		{Kind: game.Follow, Channel: "streamer", Actor: "follower", Account: "45", Count: 1},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %+v; want %d (a gifted sub's own event is skipped)", events, len(want))
	}
	for i := range want {
		if events[i] != want[i] {
			t.Errorf("event %d = %+v; want %+v", i, events[i], want[i])
		}
	}
}

// The chatters list counts lurkers: arrivals are present, departures time out.
func TestChattersPresence(t *testing.T) {
	f := newFakeTwitch(t)
	f.setChatters(chatter{UserID: "42", UserLogin: "lurker"}, chatter{UserID: "900", UserLogin: "qwbot"}, chatter{UserID: "43", UserLogin: "leaver"})
	hub := connectedHub()
	stop := run(t, newTestAdapter(t, f), hub)

	waitFor(t, "both chatters present", func() bool {
		_, _, p := hub.snapshot()
		return strings.Contains(p, "+streamer:lurker/42") && strings.Contains(p, "+streamer:leaver/43")
	})
	f.setChatters(chatter{UserID: "42", UserLogin: "lurker"})
	waitFor(t, "the leaver timing out", func() bool { _, _, p := hub.snapshot(); return strings.Contains(p, "-streamer:leaver/timeout") })
	waitFor(t, "the lurker being mentioned again", func() bool { _, _, p := hub.snapshot(); return strings.Count(p, "+streamer:lurker") > 1 })
	_ = stop()
	_, _, p := hub.snapshot()
	f.mu.Lock()
	polls := f.chattersRead
	f.mu.Unlock()
	if strings.Contains(p, "qwbot") {
		t.Errorf("the bot counted itself present: %s", p)
	}
	if n := strings.Count(p, "+streamer:lurker"); n > 2+polls/retellEvery {
		t.Errorf("a steady chatter was marked present %d times in %d polls: %s", n, polls, p)
	}
	if !strings.Contains(p, "-streamer:lurker/timeout") {
		t.Errorf("stopping didn't take the lurker offline: %s", p)
	}
}

// A session_reconnect moves to the new URL; its subscriptions carry over.
func TestSessionReconnect(t *testing.T) {
	f := newFakeTwitch(t)
	hub := connectedHub()
	run(t, newTestAdapter(t, f), hub)
	old := f.sessionOf("bot-token")
	waitFor(t, "every subscription", func() bool { return strings.Count(f.subscriptions(), "@") == 9 })
	before := f.subscriptions()

	f.mu.Lock()
	conn := f.sessions[old]
	f.mu.Unlock()
	f.write(conn, map[string]any{
		"metadata": map[string]string{"message_type": "session_reconnect", "message_id": "r1"},
		"payload": map[string]any{"session": map[string]any{
			"id": old, "reconnect_url": "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws?from=" + old,
		}},
	})
	var moved string
	waitFor(t, "the new session", func() bool { moved = f.sessionOf("bot-token"); return moved != old })
	f.notify(moved, "m9", "channel.chat.message", map[string]any{
		"broadcaster_user_login": "streamer", "chatter_user_id": "42", "chatter_user_login": "viewer",
		"message": map[string]string{"text": "still here"},
	})
	waitFor(t, "a line on the new connection", func() bool { l, _, _ := hub.snapshot(); return len(l) == 1 })
	if f.subscriptions() != before {
		t.Errorf("a reconnect re-subscribed: %s → %s", before, f.subscriptions())
	}
}

// A silent connection is dead: Run fails, so the server restarts it.
func TestKeepaliveTimeoutFailsRun(t *testing.T) {
	old := keepaliveSlack
	keepaliveSlack = -9800 * time.Millisecond // 10s keepalive → 200ms
	defer func() { keepaliveSlack = old }()
	f := newFakeTwitch(t)
	a := newTestAdapter(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.Run(ctx, connectedHub()); err == nil || ctx.Err() != nil {
		t.Fatalf("Run = %v (ctx %v); want a read timeout before the deadline", err, ctx.Err())
	}
}

func TestGrantProblems(t *testing.T) {
	f := newFakeTwitch(t)

	noBot := connectedHub()
	noBot.botToken = ""
	if err := newTestAdapter(t, f).Run(context.Background(), noBot); err == nil || !strings.Contains(err.Error(), "bot account") {
		t.Fatalf("no bot grant: Run = %v", err)
	}

	// A channel connected with someone else's account gets no event
	// subscriptions, but chat still runs.
	wrong := connectedHub()
	wrong.grants = map[string]string{"streamer": "other-token"}
	run(t, newTestAdapter(t, f), wrong)
	f.sessionOf("bot-token")
	time.Sleep(50 * time.Millisecond)
	if subs := f.subscriptions(); strings.Contains(subs, "other-token") || strings.Contains(subs, "channel.subscribe") {
		t.Fatalf("subscribed with the wrong account: %s", subs)
	}
}

func TestToStreamEventIgnoresUnknown(t *testing.T) {
	if _, ok := toStreamEvent("c", "channel.ban", json.RawMessage(`{}`)); ok {
		t.Fatal("an unknown event type mapped to a stream event")
	}
	ev, ok := toStreamEvent("c", "channel.subscription.gift", json.RawMessage(`{"is_anonymous":true,"user_login":"ghost","total":0}`))
	if !ok || ev.Actor != "" || ev.Count != 1 {
		t.Fatalf("anonymous gift = %+v", ev)
	}
}

func TestRecentForgetsOldest(t *testing.T) {
	r := newRecent(2)
	if !r.add("a") || !r.add("b") || r.add("a") {
		t.Fatal("recent should remember a and b")
	}
	r.add("c") // evicts a
	if !r.add("a") {
		t.Fatal("a should have been forgotten")
	}
}

func TestClipAndConfig(t *testing.T) {
	if got := []rune(clip(strings.Repeat("x", 600))); len(got) != maxLen {
		t.Fatalf("clip kept %d runes", len(got))
	}
	c := Config{ChattersInterval: -1}
	if err := c.defaults(); err == nil {
		t.Fatal("negative interval accepted")
	}
	c = Config{}
	if err := c.defaults(); err != nil || c.APIURL != defaultAPIURL || time.Duration(c.ChattersInterval) != time.Minute {
		t.Fatalf("defaults = %+v, %v", c, err)
	}
}

// The adapter's settings decode from questwright.yaml strictly.
func TestConfigFromYAML(t *testing.T) {
	cfg, err := server.Parse([]byte("store: memory\nadapters:\n  - {name: tw, type: twitch, chatters_interval: 30s, rate: {burst: 5}}\nworlds: [{id: a}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	if err := cfg.Adapters[0].Decode(&c); err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.ChattersInterval) != 30*time.Second || c.Rate.Burst != 5 {
		t.Fatalf("decoded = %+v", c)
	}
	bad, _ := server.Parse([]byte("store: memory\nadapters:\n  - {name: tw, type: twitch, chatters_interval: soon}\nworlds: [{id: a}]\n"))
	if err := bad.Adapters[0].Decode(&c); err == nil || !strings.Contains(err.Error(), "soon") {
		t.Fatalf("bad duration: %v", err)
	}
}
