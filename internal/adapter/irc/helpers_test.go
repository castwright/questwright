package irc

import (
	"context"
	"io"
	"log/slog"
	"net"
	"slices"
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

// nopHub ignores everything; methods it doesn't define panic if called.
type nopHub struct{ adapter.Hub }

func (nopHub) Deliver(chat.Message)          {}
func (nopHub) StreamEvent(game.StreamEvent)  {}
func (nopHub) Presence(string) presence.Sink { return nil }
func (nopHub) Rename(string, string)         {}
func (nopHub) Live(string, bool)             {}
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

func TestWrap(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("word ", 40)) // 199 bytes
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"short", "hello", []string{"hello"}},
		{"empty", "", []string{""}},
		{"at a space", long, []string{long[:99], long[100:]}},
		{"no spaces", strings.Repeat("x", 150), []string{strings.Repeat("x", 100), strings.Repeat("x", 50)}},
		{"never inside a letter", strings.Repeat("é", 51) + "xé", []string{strings.Repeat("é", 50), "éxé"}},
		{"not letters at all", strings.Repeat("\x80", 150), []string{strings.Repeat("\x80", 97), strings.Repeat("\x80", 53)}},
		{"cut off at three", strings.Repeat("x", 400), []string{strings.Repeat("x", 100), strings.Repeat("x", 100), strings.Repeat("x", 97) + "…"}},
	} {
		if got := wrap(tc.text, 100); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q; want %q", tc.name, got, tc.want)
		}
	}
}
