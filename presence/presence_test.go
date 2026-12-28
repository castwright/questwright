package presence

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
)

// recSink records every call as a line, in order.
type recSink struct {
	mu    sync.Mutex
	calls []string
}

func (s *recSink) Present(network, nick, account, channel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, fmt.Sprintf("present %s %s %s %s", network, nick, account, channel))
}

func (s *recSink) Absent(network, nick, _ string, reason AbsentReason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, fmt.Sprintf("absent %s %s %s", network, nick, reason))
}

func (s *recSink) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.calls
	s.calls = nil
	return c
}

func eq(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("calls = %q; want %q", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("calls = %q; want %q", got, want)
		}
	}
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func say(nick, text string) chat.Message {
	return chat.Message{Network: "net", Channel: "#chan", Nick: nick, Account: "acct-" + nick, Text: text}
}

func TestActivityPresentOnFirstMessageOnly(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	a := NewActivity(10*time.Minute, clk.now)
	sink := &recSink{}
	defer a.Attach(sink)()

	a.Observe(say("alice", "hi"))
	a.Observe(say("alice", "still here"))
	eq(t, sink.take(), "present net alice acct-alice #chan")
}

func TestActivityExpiresAfterWindowOfSilence(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	a := NewActivity(10*time.Minute, clk.now)
	sink := &recSink{}
	defer a.Attach(sink)()

	a.Observe(say("alice", "hi"))
	a.Observe(say("bob", "yo"))
	sink.take()

	clk.advance(6 * time.Minute)
	a.Observe(say("bob", "still talking")) // resets bob's window
	clk.advance(4*time.Minute - time.Second)
	a.Sweep()
	eq(t, sink.take(), "present net bob acct-bob #chan") // told again; alice at 9m59s: not yet

	clk.advance(time.Second)
	a.Sweep()
	eq(t, sink.take(), "absent net alice timeout") // alice at 10m; bob at 4m

	clk.advance(6 * time.Minute)
	a.Sweep()
	eq(t, sink.take(), "absent net bob timeout")

	// Speaking again after expiry makes you present again.
	a.Observe(say("alice", "back"))
	eq(t, sink.take(), "present net alice acct-alice #chan")
}

func TestActivityIgnoresPrivateAndEmpty(t *testing.T) {
	a := NewActivity(time.Minute, time.Now)
	sink := &recSink{}
	defer a.Attach(sink)()

	dm := say("alice", "psst")
	dm.Private = true
	a.Observe(dm)
	a.Observe(say("bob", ""))
	eq(t, sink.take())
}

func TestActivityNickCaseFolds(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	a := NewActivity(time.Minute, clk.now)
	sink := &recSink{}
	defer a.Attach(sink)()

	a.Observe(say("Alice", "hi"))
	a.Observe(say("alice", "hi again"))
	eq(t, sink.take(), "present net Alice acct-Alice #chan")
}

func TestActivityDetachStopsDelivery(t *testing.T) {
	a := NewActivity(time.Minute, time.Now)
	sink := &recSink{}
	a.Attach(sink)()
	a.Observe(say("alice", "hi"))
	eq(t, sink.take())
}

func TestActivityRunSweepsUntilCancelled(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(0, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	a := NewActivity(time.Minute, clock)
	a.sweepEvery = time.Millisecond
	sink := &recSink{}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, sink) }()

	// Wait for Run to attach, then make alice present and let her expire.
	deadline := time.Now().Add(2 * time.Second)
	for !a.attached() {
		if time.Now().After(deadline) {
			t.Fatal("Run never attached")
		}
		time.Sleep(time.Millisecond)
	}
	a.Observe(say("alice", "hi"))
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	for {
		calls := sink.take()
		if len(calls) > 0 && calls[len(calls)-1] == "absent net alice timeout" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run never swept alice")
		}
		time.Sleep(time.Millisecond)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v; want nil on cancel", err)
	}
}

func TestChannelMapsMembershipEvents(t *testing.T) {
	d := event.New()
	c := NewChannel(d)
	sink := &recSink{}
	detach := c.Attach(sink)

	d.Emit(event.Event{Kind: event.Join, Network: "net", Channel: "#chan", Nick: "alice", Account: "a1"})
	d.Emit(event.Event{Kind: event.Present, Network: "net", Channel: "#chan", Nick: "bob"})
	d.Emit(event.Event{Kind: event.Part, Network: "net", Channel: "#chan", Nick: "alice"})
	d.Emit(event.Event{Kind: event.Quit, Network: "net", Nick: "bob"})
	d.Emit(event.Event{Kind: event.Kick, Network: "net", Channel: "#chan", Nick: "carol", Actor: "op"})
	d.Emit(event.Event{Kind: event.Nick, Network: "net", Nick: "dave", Text: "dave2"}) // not presence
	d.Emit(event.Event{Kind: event.Message, Network: "net", Nick: "erin", Text: "hi"}) // not presence
	eq(t, sink.take(),
		"present net alice a1 #chan",
		"present net bob  #chan",
		"absent net alice part",
		"absent net bob quit",
		"absent net carol kick",
	)

	detach()
	d.Emit(event.Event{Kind: event.Join, Network: "net", Channel: "#chan", Nick: "alice"})
	eq(t, sink.take())
}

func TestChannelRunDetachesOnCancel(t *testing.T) {
	d := event.New()
	c := NewChannel(d)
	sink := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Run(ctx, sink); err != nil {
		t.Fatalf("Run = %v; want nil", err)
	}
	d.Emit(event.Event{Kind: event.Join, Network: "net", Channel: "#chan", Nick: "alice"})
	eq(t, sink.take())
}

func TestAbsentReasonString(t *testing.T) {
	for r, want := range map[AbsentReason]string{Part: "part", Quit: "quit", Kick: "kick", Timeout: "timeout", AbsentReason(99): "unknown"} {
		if r.String() != want {
			t.Errorf("%d.String() = %q; want %q", r, r.String(), want)
		}
	}
}

func TestActivityTellsSharedNicksApart(t *testing.T) {
	rec, clock := &recSink{}, &fakeClock{t: time.Unix(0, 0)}
	a := NewActivity(10*time.Minute, clock.now)
	a.Shared = func(network string) bool { return network == "net" }
	u := NewUnion(rec)
	u.Shared = a.Shared
	a.Attach(u.From("chat"))
	bob := func(id, nick string) chat.Message {
		return chat.Message{Network: "net", Channel: "#chan", Nick: nick, Account: id, Text: "hi"}
	}
	a.Observe(bob("1", "Bob"))
	clock.advance(6 * time.Minute)
	a.Observe(bob("2", "Bob"))
	eq(t, rec.take(), "present net Bob 1 #chan", "present net Bob 2 #chan")

	clock.advance(5 * time.Minute) // only the first has been quiet for a window
	a.Sweep()
	eq(t, rec.take(), "absent net Bob timeout")
	if len(u.held) != 1 {
		t.Fatalf("held = %v; want the second Bob", u.held)
	}

	a.Observe(bob("2", "Robert")) // a new nickname is news, not a new person
	eq(t, rec.take(), "present net Robert 2 #chan")
	clock.advance(10 * time.Minute)
	a.Sweep()
	eq(t, rec.take(), "absent net Robert timeout")
	if len(u.held) != 0 {
		t.Fatalf("left behind: %v", u.held)
	}
}

func TestSharedNicksKey(t *testing.T) {
	s := SharedNicks(func(network string) bool { return network == "discord" })
	for _, c := range []struct {
		what string
		a, b string
		same bool
	}{
		{"two accounts, one nick", s.Key("discord", "Bob", "1"), s.Key("discord", "Bob", "2"), false},
		{"one account, two nicks", s.Key("discord", "Bob", "1"), s.Key("discord", "Al", "1"), true},
		{"a nick that looks like an account", s.Key("discord", "1", ""), s.Key("discord", "Bob", "1"), false},
		{"unique nicks, account unknown once", s.Key("irc", "Bob", "bob"), s.Key("irc", "bob", ""), true},
		{"nothing shares", SharedNicks(nil).Key("discord", "Bob", "1"), SharedNicks(nil).Key("discord", "bob", "2"), true},
	} {
		if (c.a == c.b) != c.same {
			t.Errorf("%s: %q and %q; same should be %v", c.what, c.a, c.b, c.same)
		}
	}
}

// Follow reports a speaker again when they turn up in another channel; Forget
// drops the ones last heard from in a channel, and nobody else.
func TestActivityFollowAndForget(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	a := NewActivity(10*time.Minute, clk.now)
	a.Follow = true
	sink := &recSink{}
	defer a.Attach(sink)()
	in := func(nick, channel string) {
		m := say(nick, "hi")
		m.Channel = channel
		a.Observe(m)
	}
	in("alice", "#a")
	in("alice", "#A")
	in("bob", "#a")
	in("alice", "#b")
	eq(t, sink.take(), "present net alice acct-alice #a", "present net bob acct-bob #a", "present net alice acct-alice #b")
	a.Forget("net", "#A")
	eq(t, sink.take(), "absent net bob timeout")
	in("bob", "#a") // not remembered as still here
	eq(t, sink.take(), "present net bob acct-bob #a")
}

// Someone who spoke in two channels is still here when one goes away, or when
// they leave it, and gets the other's name as it's spelled there. What they said
// in the one that's gone doesn't keep them any longer.
func TestActivityRemembersEveryChannel(t *testing.T) {
	for name, leave := range map[string]func(*Activity){
		"forget": func(a *Activity) { a.Forget("net", "#a") },
		"left":   func(a *Activity) { a.Left("net", "alice", "", "#a") },
	} {
		t.Run(name, func(t *testing.T) {
			clk := &fakeClock{t: time.Unix(0, 0)}
			a := NewActivity(10*time.Minute, clk.now)
			a.Follow = true
			sink := &recSink{}
			defer a.Attach(sink)()
			in := func(channel string) {
				m := say("alice", "hi")
				m.Channel = channel
				a.Observe(m)
			}
			in("#Bob")
			clk.advance(6 * time.Minute)
			in("#a")
			sink.take()
			leave(a)
			eq(t, sink.take(), "present net alice acct-alice #Bob")
			clk.advance(4 * time.Minute)
			a.Sweep()
			eq(t, sink.take(), "absent net alice timeout")

			in("#Bob")
			in("#a")
			clk.advance(1 * time.Minute)
			in("#Bob")
			sink.take()
			leave(a) // not where they spoke last: nothing to say
			eq(t, sink.take())

			in("#a")
			clk.advance(9*time.Minute + time.Second)
			in("#a")
			clk.advance(time.Minute)
			sink.take()
			leave(a) // too long since #Bob
			eq(t, sink.take(), "absent net alice timeout")
		})
	}
}

// Someone who goes on talking is reported again now and then, for a sink that
// missed the first one.
func TestActivityTellsAgain(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	a := NewActivity(10*time.Minute, clk.now)
	sink := &recSink{}
	defer a.Attach(sink)()
	present := "present net bob acct-bob #chan"
	a.Observe(say("bob", "hi"))
	eq(t, sink.take(), present)
	for range 3 {
		for range 5 { // 50 seconds of chatter
			clk.advance(10 * time.Second)
			a.Observe(say("bob", "still here"))
		}
		eq(t, sink.take())
		clk.advance(10 * time.Second)
		a.Observe(say("bob", "a minute on"))
		eq(t, sink.take(), present)
	}
}
