package irc

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ergochat/irc-go/ircmsg"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/presence"
)

func TestFold(t *testing.T) {
	if fold("Nick[Away]\\") != "nick{away}|" {
		t.Fatalf("fold = %q", fold("Nick[Away]\\"))
	}
}

func TestStripPrefixes(t *testing.T) {
	for raw, want := range map[string]string{"@op": "op", "+%voice": "voice", "plain": "plain", "~&x": "x"} {
		if got := stripPrefixes(raw); got != want {
			t.Errorf("stripPrefixes(%q) = %q", raw, got)
		}
	}
}

func TestJoinAccount(t *testing.T) {
	for line, want := range map[string]string{
		"@account=alice :a!u@h JOIN #c":     "alice",
		":a!u@h JOIN #c acct :Real Name":    "acct",
		":a!u@h JOIN #c * :Real Name":       "",
		":a!u@h JOIN #c":                    "",
		"@account=* :a!u@h JOIN #c * :Real": "",
	} {
		m, err := ircmsg.ParseLine(line)
		if err != nil {
			t.Fatal(err)
		}
		if got := joinAccount(m); got != want {
			t.Errorf("joinAccount(%q) = %q; want %q", line, got, want)
		}
	}
}

func TestIsChannel(t *testing.T) {
	for target, want := range map[string]bool{"#c": true, "&local": true, "nick": false, "": false} {
		if isChannel(target) != want {
			t.Errorf("isChannel(%q) = %v", target, !want)
		}
	}
}

func TestLimiterBurstThenPace(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(2, 0.5, func() time.Time { return now })
	for i := range 2 {
		if d := l.reserve(); d != 0 {
			t.Fatalf("burst line %d waits %v; want 0", i, d)
		}
	}
	if d := l.reserve(); d != 2*time.Second {
		t.Fatalf("third line waits %v; want 2s", d)
	}
	now = now.Add(10 * time.Second)
	if d := l.reserve(); d != 0 {
		t.Fatalf("after a long pause, wait %v; want 0", d)
	}
}

// nopHub ignores everything; methods it doesn't define panic if called.
type nopHub struct{ adapter.Hub }

func (nopHub) Deliver(chat.Message)          {}
func (nopHub) StreamEvent(game.StreamEvent)  {}
func (nopHub) Presence(string) presence.Sink { return nil }
func (nopHub) Rename(string, string)         {}
func (nopHub) Channels() []string            { return nil }

// A network that refuses the connection is an error, so the server retries it
// with backoff.
func TestRunReturnsConnectError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens there now
	a := &Adapter{
		name: "n", cfg: Config{Server: addr, Nick: "qw", User: "qw", RealName: "qw"},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), getenv: func(string) string { return "" },
		out: make(chan outMsg, 1),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.Run(ctx, nopHub{}); err == nil || !strings.Contains(err.Error(), addr) {
		t.Fatalf("Run = %v; want a connect error naming %s", err, addr)
	}
}
