package irc_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/adapter/irc"
	"github.com/castwright/questwright/internal/server"
)

// fakeIRCd is just enough of an IRC server for one client: CAP negotiation,
// registration, JOIN with NAMES, PING. Tests push lines with send and watch
// what the client sent with waitSent.
type fakeIRCd struct {
	t  *testing.T
	ln net.Listener

	mu     sync.Mutex
	conn   net.Conn
	nick   string
	lines  []string
	conns  int
	names  string // who NAMES says is in a channel, besides the client
	banned bool   // JOIN is refused

	adapter adapter.Adapter // the client, once startWorld has built it
}

func newFakeIRCd(t *testing.T) *fakeIRCd {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIRCd{t: t, ln: ln}
	go f.accept()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeIRCd) addr() string { return f.ln.Addr().String() }

func (f *fakeIRCd) accept() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conn = c
		f.conns++
		f.mu.Unlock()
		go f.serve(c)
	}
}

func (f *fakeIRCd) serve(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	for sc.Scan() {
		line := sc.Text()
		f.mu.Lock()
		f.lines = append(f.lines, line)
		f.mu.Unlock()
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "CAP":
			switch {
			case len(fields) > 1 && fields[1] == "LS":
				f.send(":srv CAP * LS :message-tags server-time account-tag extended-join")
			case len(fields) > 2 && fields[1] == "REQ":
				f.send(":srv CAP * ACK :" + strings.TrimPrefix(fields[2], ":"))
			case len(fields) > 1 && fields[1] == "END":
				f.send(":srv 001 " + f.currentNick() + " :Welcome")
				f.send(":srv 422 " + f.currentNick() + " :No MOTD")
			}
		case "NICK":
			f.mu.Lock()
			f.nick = fields[1]
			f.mu.Unlock()
		case "NAMES":
			f.mu.Lock()
			n, names := f.nick, f.names
			f.mu.Unlock()
			f.send(fmt.Sprintf(":srv 353 %s = %s :@%s %s", n, fields[1], n, names))
			f.send(fmt.Sprintf(":srv 366 %s %s :End of NAMES", n, fields[1]))
		case "JOIN":
			ch := fields[1]
			n := f.currentNick()
			f.mu.Lock()
			banned := f.banned
			f.mu.Unlock()
			if banned {
				f.send(fmt.Sprintf(":srv 474 %s %s :Cannot join channel (+b)", n, ch))
				continue
			}
			f.send(fmt.Sprintf(":%s!qw@host JOIN %s * :questwright", n, ch))
			f.send(fmt.Sprintf(":srv 353 %s = %s :@%s", n, ch, n))
			f.send(fmt.Sprintf(":srv 366 %s %s :End of NAMES", n, ch))
		case "QUIT":
			return // a real server closes the connection on QUIT
		case "PING":
			f.send(":srv PONG srv " + strings.Join(fields[1:], " "))
		}
	}
}

func (f *fakeIRCd) currentNick() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nick
}

func (f *fakeIRCd) send(line string) {
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	if c != nil {
		_, _ = io.WriteString(c, line+"\r\n")
	}
}

// waitSent waits until the client has sent a line containing all of parts.
func (f *fakeIRCd) waitSent(parts ...string) string {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		for _, l := range f.lines {
			ok := true
			for _, p := range parts {
				ok = ok && strings.Contains(l, p)
			}
			if ok {
				f.mu.Unlock()
				return l
			}
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	f.t.Fatalf("client never sent a line with %q; sent:\n%s", parts, f.sent())
	return ""
}

// forget clears what's been sent so far, so a later waitSent sees only new lines.
func (f *fakeIRCd) forget() {
	f.mu.Lock()
	f.lines = nil
	f.mu.Unlock()
}

func (f *fakeIRCd) sent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.lines, "\n")
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// startWorld runs a questwright server with one world of ruleset bound to
// #idle on a fake IRC network.
func startWorld(t *testing.T, ruleset string) (*fakeIRCd, *server.Server) {
	t.Helper()
	ircd := newFakeIRCd(t)
	cfg, err := server.Parse(fmt.Appendf(nil, `
store: memory
adapters:
  - name: testnet
    type: irc
    server: %q
    nick: questwright
    rate: {burst: 100, per_second: 100}
worlds:
  - id: default
    ruleset: %s
    interval: 1h
    base_ttl: 1h
    channels:
      - {network: testnet, channel: "#idle"}
http:
  addr: "127.0.0.1:0"
`, ircd.addr(), ruleset))
	if err != nil {
		t.Fatal(err)
	}
	build := irc.New(func(string) string { return "" })
	srv, err := server.New(cfg, adapter.Types{"irc": func(name string, decode func(any) error, log *slog.Logger) (adapter.Adapter, error) {
		a, err := build(name, decode, log)
		ircd.adapter = a
		return a, err
	}}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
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
	ircd.waitSent("JOIN", "#idle")
	return ircd, srv
}

func ttlOf(t *testing.T, srv *server.Server, name string) int64 {
	t.Helper()
	board, err := game.ReadLeaderboard(context.Background(), srv.World("default").Store, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range board {
		if c.Name == name {
			return c.TTL
		}
	}
	t.Fatalf("%s isn't on the leaderboard", name)
	return 0
}

// waitTTLUp waits for name's time-to-level to grow past before: a penalty.
func waitTTLUp(t *testing.T, srv *server.Server, name string, before int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for ttlOf(t, srv, name) <= before {
		if time.Now().After(deadline) {
			t.Fatalf("%s wasn't penalized (ttl still %d)", name, ttlOf(t, srv, name))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// whoSays asks the world who's online and returns the reply line.
func whoSays(ircd *fakeIRCd) string {
	ircd.forget()
	ircd.send(":carol!c@h PRIVMSG #idle :!rpg who")
	return ircd.waitSent("PRIVMSG #idle")
}

// Classic IdleRPG on IRC: !rpg answers in the channel, membership is presence,
// and leaving costs time.
func TestClassicWorldOnIRC(t *testing.T) {
	ircd, srv := startWorld(t, "classic")

	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	ircd.waitSent("PRIVMSG #idle", "alice")
	if got := whoSays(ircd); !strings.Contains(got, "alice") {
		t.Fatalf("after !rpg, who = %q; want alice online", got)
	}

	before := ttlOf(t, srv, "alice")
	ircd.send(":alice!a@h QUIT :gone")
	waitTTLUp(t, srv, "alice", before)
	if got := whoSays(ircd); strings.Contains(got, "alice") {
		t.Fatalf("after QUIT, who = %q; alice should be offline", got)
	}

	// Coming back puts her online without typing anything.
	ircd.send(":alice!a@h JOIN #idle alice :Alice")
	if got := whoSays(ircd); !strings.Contains(got, "alice") {
		t.Fatalf("after JOIN, who = %q; want alice online", got)
	}

	before = ttlOf(t, srv, "alice")
	ircd.send(":alice!a@h PART #idle :brb")
	waitTTLUp(t, srv, "alice", before)

	// NAMES (after the bot reconnects, say) seeds presence too.
	ircd.send(":srv 353 questwright = #idle :@questwright +alice")
	if got := whoSays(ircd); !strings.Contains(got, "alice") {
		t.Fatalf("after NAMES, who = %q; want alice online", got)
	}

	before = ttlOf(t, srv, "alice")
	ircd.send(":op!o@h KICK #idle alice :out")
	waitTTLUp(t, srv, "alice", before)
}

func TestClassicRenameFollowsAndCosts(t *testing.T) {
	ircd, srv := startWorld(t, "classic")
	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	ircd.waitSent("PRIVMSG #idle", "alice")

	before := ttlOf(t, srv, "alice")
	ircd.send(":alice!a@h NICK alicia")
	waitTTLUp(t, srv, "alice", before)
	if got := whoSays(ircd); !strings.Contains(got, "alicia") {
		t.Fatalf("after NICK, who = %q; want alicia online", got)
	}
}

// In a stream world, talking and leaving are free.
func TestStreamWorldOnIRCDoesNotPenalize(t *testing.T) {
	ircd, srv := startWorld(t, "stream")
	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	ircd.waitSent("PRIVMSG #idle", "alice")
	before := ttlOf(t, srv, "alice")
	ircd.send(":alice!a@h PRIVMSG #idle :just chatting")
	ircd.send(":alice!a@h QUIT :gone")
	if got := whoSays(ircd); strings.Contains(got, "alice") {
		t.Fatalf("after QUIT, who = %q; alice should be offline", got)
	}
	if after := ttlOf(t, srv, "alice"); after != before {
		t.Fatalf("stream world penalized alice: ttl %d → %d", before, after)
	}
}

// Notices go out as NOTICE, and the client ignores lines from channels no
// world binds.
func TestNoticeAndUnboundChannel(t *testing.T) {
	ircd, _ := startWorld(t, "classic")
	ircd.send(":alice!a@h PRIVMSG #elsewhere :!rpg")
	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	ircd.waitSent("PRIVMSG #idle", "alice")
	if strings.Contains(ircd.sent(), "#elsewhere") {
		t.Fatalf("the adapter answered an unbound channel:\n%s", ircd.sent())
	}
	// A classic talker gets a NOTICE about the penalty.
	ircd.send(":alice!a@h PRIVMSG #idle :hello everyone")
	ircd.waitSent("NOTICE alice")
}

func TestConfigValidation(t *testing.T) {
	cases := map[string]string{
		"no server":             "adapters:\n  - {name: n, type: irc}\n",
		"sasl without password": "adapters:\n  - {name: n, type: irc, server: \"x:6667\", sasl_user: me}\n",
		"unknown field":         "adapters:\n  - {name: n, type: irc, server: \"x:6667\", colour: red}\n",
		"negative rate":         "adapters:\n  - {name: n, type: irc, server: \"x:6667\", rate: {burst: -1}}\n",
	}
	for name, adapters := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := server.Parse([]byte("store: memory\n" + adapters + "worlds:\n  - id: default\n"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := server.New(cfg, adapter.Types{"irc": irc.New(func(string) string { return "" })}, quietLog()); err == nil {
				t.Fatal("New accepted a bad irc config")
			}
		})
	}
}

// Channels are joined and parted on the connection that's already up.
func TestChannelsChangeWhileConnected(t *testing.T) {
	ircd, srv := startWorld(t, "stream")
	ctx := t.Context()
	online := func(world, key string) func() bool {
		return func() bool { w := srv.World(world); return w != nil && w.Game.IsOnline(key) }
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	add := func(world string) {
		t.Helper()
		err := srv.AddWorld(ctx, server.WorldSpec{ID: world, Interval: time.Hour, BaseTTL: time.Hour,
			Channels: []server.ChannelSpec{{Network: "testnet", Channel: "#New"}}})
		if err != nil {
			t.Fatal(err)
		}
	}

	add("one")
	ircd.waitSent("JOIN", "#New")
	ircd.send(":alice!a@h PRIVMSG #new :!rpg")
	until("alice in world one", online("one", "testnet|alice"))

	ircd.forget()
	if err := srv.RemoveWorld(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	ircd.waitSent("PART", "#new") // IRC channel names ignore case
	ircd.forget()
	add("two") // before the server has confirmed the PART
	ircd.waitSent("JOIN", "#New")
	ircd.send(":questwright!qw@host PART #New")

	ircd.send(":alice!a@h PRIVMSG #new :!rpg")
	until("alice in world two", online("two", "testnet|alice"))
	if strings.Contains(ircd.sent(), "#idle") {
		t.Errorf("the other channel was touched:\n%s", ircd.sent())
	}
	ircd.mu.Lock()
	defer ircd.mu.Unlock()
	if ircd.conns != 1 {
		t.Errorf("%d connections; want 1", ircd.conns)
	}
}

// A channel that left and came back before the adapter got to it is one we're
// still in, so there's no JOIN to bring NAMES: it has to ask.
func TestRebindingAJoinedChannelAsksWhosThere(t *testing.T) {
	ircd, srv := startWorld(t, "stream")
	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	ircd.waitSent("PRIVMSG #idle", "welcome")
	ircd.forget()
	ircd.adapter.(adapter.Rebinder).Rebind("#IDLE")
	ircd.waitSent("NAMES #idle")
	if strings.Contains(ircd.sent(), "JOIN") || !srv.World("default").Game.IsOnline("testnet|alice") {
		t.Errorf("rebinding a joined channel disturbed it:\n%s", ircd.sent())
	}
}

// "JOIN 0" means leave every channel, so no channel can be called that.
func TestChannelZeroNeverReachesTheServer(t *testing.T) {
	ircd, srv := startWorld(t, "stream")
	ircd.forget()
	if err := srv.AddWorld(t.Context(), server.WorldSpec{ID: "z", Interval: time.Hour, Channels: []server.ChannelSpec{{Network: "testnet", Channel: "0"}}}); !errors.Is(err, server.ErrBadWorld) {
		t.Fatalf("binding channel 0 = %v; sent %q", err, ircd.waitSent("JOIN", "0"))
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

// IRC takes bob[afk] and bob{afk} for the same nick. The game doesn't, so it has
// to be told about the one it knows.
func TestBracketedNickGoesOfflineToo(t *testing.T) {
	defer irc.SetRejoin(time.Hour, time.Hour)()
	for name, lose := range map[string]func(*fakeIRCd){
		"dropped": func(f *fakeIRCd) { f.mu.Lock(); defer f.mu.Unlock(); _ = f.conn.Close() },
		"kicked":  func(f *fakeIRCd) { f.send(":op!o@h KICK #idle questwright :out") },
	} {
		t.Run(name, func(t *testing.T) {
			ircd, srv := startWorld(t, "classic")
			g := srv.World("default").Game
			for _, n := range []string{"alice", "bob[afk]"} {
				ircd.send(":" + n + "!a@h JOIN #idle * :x")
				ircd.send(":" + n + "!a@h PRIVMSG #idle :!rpg")
			}
			waitUntil(t, "both online", func() bool { return len(g.Online()) == 2 })
			lose(ircd)
			waitUntil(t, "both offline", func() bool { return len(g.Online()) == 0 })
		})
	}
}

// A reply that doesn't fit one line goes out as more of them.
func TestLongReplyIsSent(t *testing.T) {
	ircd, srv := startWorld(t, "classic")
	for i := range 30 {
		ircd.send(fmt.Sprintf(":idler_nr_%02d!a@h PRIVMSG #idle :!rpg", i))
	}
	waitUntil(t, "everyone online", func() bool { return len(srv.World("default").Game.Online()) == 30 })
	ircd.waitSent("idler_nr_29")
	ircd.forget()
	ircd.send(":idler_nr_00!a@h PRIVMSG #idle :!rpg who")
	waitUntil(t, "all thirty names", func() bool {
		all := ircd.sent()
		for i := range 30 {
			if !strings.Contains(all, fmt.Sprintf("idler_nr_%02d", i)) {
				return false
			}
		}
		return true
	})
	for _, l := range strings.Split(ircd.sent(), "\n") {
		if len(l) > 510 {
			t.Errorf("a line of %d bytes", len(l))
		}
	}
}

// Kicked again during the cooldown, it waits that out and comes back.
func TestKickedTwiceStillComesBack(t *testing.T) {
	const cooldown = time.Second
	defer irc.SetRejoin(10*time.Millisecond, cooldown)()
	ircd, _ := startWorld(t, "classic")
	kick := func() time.Duration {
		ircd.forget()
		start := time.Now()
		ircd.send(":op!o@h KICK #idle questwright :out")
		ircd.waitSent("JOIN", "#idle")
		return time.Since(start)
	}
	kick()
	time.Sleep(50 * time.Millisecond) // for the join to be confirmed
	if took := kick(); took < cooldown/2 {
		t.Errorf("back %v after the second kick; want it to wait out the cooldown", took)
	}
}

// Someone it never heard join is found at the next look, without a word.
func TestMissedLurkerIsFound(t *testing.T) {
	t.Cleanup(irc.SetRecheck(20 * time.Millisecond))
	ircd, srv := startWorld(t, "classic")
	g := srv.World("default").Game
	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	waitUntil(t, "alice online", func() bool { return g.IsOnline("testnet|alice") })
	ircd.send(":alice!a@h PART #idle")
	waitUntil(t, "alice offline", func() bool { return !g.IsOnline("testnet|alice") })
	ircd.mu.Lock()
	ircd.names = "+alice"
	ircd.mu.Unlock()
	waitUntil(t, "alice online again", func() bool { return g.IsOnline("testnet|alice") })
}

// Kicked and banned, it's back once the ban is lifted.
func TestBannedComesBackLater(t *testing.T) {
	t.Cleanup(irc.SetRejoin(time.Millisecond, time.Millisecond))
	t.Cleanup(irc.SetRecheck(20 * time.Millisecond))
	ircd, _ := startWorld(t, "classic")
	ircd.mu.Lock()
	ircd.banned = true
	ircd.mu.Unlock()
	ircd.forget()
	ircd.send(":op!o@h KICK #idle questwright :out")
	waitUntil(t, "a few tries", func() bool { return strings.Count(ircd.sent(), "JOIN #idle") > 2 })
	ircd.mu.Lock()
	ircd.banned = false
	ircd.mu.Unlock()
	ircd.forget()
	ircd.waitSent("NAMES #idle") // which it only asks from inside
}

// NAMES gives bare nicks. Whoever came online with an account, or has changed
// nick since, keeps the hero they came with, even if the nick has one too.
func TestLookingAgainKeepsTheHero(t *testing.T) {
	t.Cleanup(irc.SetRecheck(20 * time.Millisecond))
	for name, c := range map[string]struct {
		arrive []string
		hero   string
	}{
		"account": {[]string{":bob!b@h JOIN #idle acc :x", "@account=acc :bob!b@h PRIVMSG #idle :!rpg"}, "testnet|acc"},
		"renamed": {[]string{":alice!a@h JOIN #idle * :x", ":alice!a@h PRIVMSG #idle :!rpg", ":alice!a@h NICK bob"}, "testnet|alice"},
	} {
		t.Run(name, func(t *testing.T) {
			ircd, srv := startWorld(t, "classic")
			g := srv.World("default").Game
			ircd.send(":bob!b@h PRIVMSG #idle :!rpg")
			waitUntil(t, "the nick's own hero", func() bool { return g.IsOnline("testnet|bob") })
			ircd.send(":bob!b@h PART #idle")
			waitUntil(t, "nobody online", func() bool { return len(g.Online()) == 0 })
			for _, l := range c.arrive {
				ircd.send(l)
			}
			waitUntil(t, "the hero online", func() bool { return g.IsOnline(c.hero) })
			if name == "renamed" {
				waitUntil(t, "the new nick", func() bool { return strings.Contains(whoSays(ircd), "bob") })
			}
			ircd.mu.Lock()
			ircd.names = "bob"
			ircd.mu.Unlock()
			ircd.forget()
			waitUntil(t, "a few looks", func() bool { return strings.Count(ircd.sent(), "NAMES") > 3 })
			if got := g.Online(); len(got) != 1 || got[0] != c.hero {
				t.Errorf("online = %v, want only %s", got, c.hero)
			}
		})
	}
}

// Bytes that aren't letters come back in a reply, and don't take the server down.
func TestReplyThatIsNotText(t *testing.T) {
	ircd, _ := startWorld(t, "classic")
	ircd.forget()
	ircd.send(":x!x@h PRIVMSG #idle :!rpg status " + strings.Repeat("\x80", 420))
	ircd.waitSent("PRIVMSG #idle", "\x80")
	ircd.send(":alice!a@h PRIVMSG #idle :!rpg")
	ircd.waitSent("PRIVMSG #idle", "alice")
}
