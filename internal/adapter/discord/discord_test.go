package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/server"
)

func TestToMessageChannel(t *testing.T) {
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: "chan123",
		GuildID:   "guild999",
		Content:   "well hello there",
		Author:    &discordgo.User{ID: "u1", Username: "victim"},
	}}
	got := toMessage(m, "questwright", "self1")
	if got.Channel != "chan123" || got.Nick != "victim" || got.Text != "well hello there" ||
		got.Self != "questwright" || got.Account != "u1" || got.Private {
		t.Fatalf("toMessage = %+v", got)
	}
}

func TestToMessageRewritesMentions(t *testing.T) {
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: "c", GuildID: "g",
		Content: "<@self1> hello and <@!u2> too",
		Author:  &discordgo.User{ID: "u1", Username: "victim"},
		Mentions: []*discordgo.User{
			{ID: "self1", Username: "QuestBot"},
			{ID: "u2", Username: "friend"},
			nil,
		},
	}}
	if got := toMessage(m, "questwright", "self1"); got.Text != "questwright hello and friend too" {
		t.Fatalf("mention rewrite = %q", got.Text)
	}
}

func TestToMessageUsesServerNick(t *testing.T) {
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: "c", GuildID: "g", Content: "hi",
		Author: &discordgo.User{ID: "u1", Username: "victim"},
		Member: &discordgo.Member{Nick: "TheVictim"},
	}}
	if got := toMessage(m, "self", "selfID"); got.Nick != "TheVictim" || got.Account != "u1" {
		t.Fatalf("toMessage = %+v; want the server nick, account still the user ID", got)
	}
}

func TestToMessageDMIsPrivate(t *testing.T) {
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: "dm", Content: "psst",
		Author: &discordgo.User{ID: "u1", Username: "victim"},
	}}
	if got := toMessage(m, "self", "selfID"); !got.Private {
		t.Fatal("a DM should be private")
	}
}

// Lines repeat names players chose, and a guild can be called @everyone.
func TestNobodyIsPinged(t *testing.T) {
	var body struct {
		Content string `json:"content"`
		Allowed *struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	dg, err := discordgo.New("Bot x")
	if err != nil {
		t.Fatal(err)
	}
	dg.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}
	if _, err := (gateway{dg}).ChannelMessageSend("c1", "welcome to @everyone"); err != nil {
		t.Fatal(err)
	}
	if body.Content != "welcome to @everyone" || body.Allowed == nil || body.Allowed.Parse == nil || len(body.Allowed.Parse) != 0 {
		t.Errorf("sent %+v; want the text, and nothing it can ping", body)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClip(t *testing.T) {
	long := strings.Repeat("é", maxLen+10)
	if got := []rune(clip(long)); len(got) != maxLen || got[maxLen-1] != '…' {
		t.Fatalf("clip kept %d runes", len(got))
	}
	if clip("short") != "short" {
		t.Fatal("clip changed a short message")
	}
}

// fakeSession stands in for the gateway: the test fires messages at the
// registered handler and reads back what was sent.
type fakeSession struct {
	openErr error

	mu      sync.Mutex
	handler func(*discordgo.Session, *discordgo.MessageCreate)
	sent    []string
	closed  bool
}

func (f *fakeSession) Open() error { return f.openErr }

func (f *fakeSession) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeSession) ChannelMessageSend(channelID, content string, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, channelID+" "+content)
	return &discordgo.Message{}, nil
}

func (f *fakeSession) AddHandler(h any) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h.(func(*discordgo.Session, *discordgo.MessageCreate))
	return func() {}
}

func (f *fakeSession) Self() (string, string) { return "questwright", "bot1" }

func (f *fakeSession) post(channel, userID, user, text string, bot bool) {
	f.mu.Lock()
	h := f.handler
	f.mu.Unlock()
	h(nil, &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: channel, GuildID: "g", Content: text,
		Author: &discordgo.User{ID: userID, Username: user, Bot: bot},
	}})
}

func (f *fakeSession) sentText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sent, "\n")
}

func (f *fakeSession) ready() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.handler != nil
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

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func env(k string) string {
	if k == "DISCORD_TOKEN" {
		return "t0ken"
	}
	return ""
}

// A stream world bound to a Discord channel ID: !rpg answers in that channel,
// and other bots, the bot itself and unbound channels are ignored.
func TestStreamWorldOnDiscord(t *testing.T) {
	fake := &fakeSession{}
	var dialed string
	types := adapter.Types{"discord": newWith(env, func(token string) (session, error) {
		dialed = token
		return fake, nil
	})}
	cfg, err := server.Parse([]byte(`
store: memory
adapters:
  - {name: discord-main, type: discord, token_env: DISCORD_TOKEN}
worlds:
  - id: default
    ruleset: stream
    interval: 1h
    channels:
      - {network: discord-main, channel: "111"}
http:
  addr: "127.0.0.1:0"
`))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(cfg, types, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v", err)
		}
		_ = srv.Close()
		if !fake.closed {
			t.Error("the session wasn't closed on shutdown")
		}
	}()
	waitFor(t, "the adapter to connect", fake.ready)
	if dialed != "t0ken" {
		t.Errorf("dialed with token %q", dialed)
	}

	fake.post("222", "u2", "elsewhere", "!rpg", false)
	fake.post("111", "u3", "otherbot", "!rpg", true)
	fake.post("111", "bot1", "questwright", "!rpg", false)
	fake.post("111", "u1", "alice", "!rpg", false)
	waitFor(t, "alice's welcome", func() bool { return strings.Contains(fake.sentText(), "alice") })
	got := fake.sentText()
	if !strings.HasPrefix(got, "111 ") {
		t.Errorf("reply went to the wrong channel:\n%s", got)
	}
	for _, who := range []string{"elsewhere", "otherbot", "grind, questwright"} {
		if strings.Contains(got, who) {
			t.Errorf("answered %s:\n%s", who, got)
		}
	}
}

func TestConfigAndConnectErrors(t *testing.T) {
	newAdapter := func(settings func(any) error, dialer func(string) (session, error)) (adapter.Adapter, error) {
		return newWith(env, dialer)("d", settings, quietLog())
	}
	if _, err := newAdapter(func(any) error { return nil }, nil); err == nil || !strings.Contains(err.Error(), "token_env") {
		t.Fatalf("missing token_env: %v", err)
	}
	setEnv := func(name string) func(any) error {
		return func(v any) error { v.(*Config).TokenEnv = name; return nil }
	}

	a, err := newAdapter(setEnv("UNSET"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Run(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "UNSET") {
		t.Fatalf("empty token: Run = %v", err)
	}

	a, _ = newAdapter(setEnv("DISCORD_TOKEN"), func(string) (session, error) {
		return &fakeSession{openErr: errors.New("4004 authentication failed")}, nil
	})
	if err := a.Run(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "4004") {
		t.Fatalf("open failure: Run = %v", err)
	}
}
