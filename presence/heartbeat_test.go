package presence

import (
	"fmt"
	"testing"
	"time"
)

type hbRig struct {
	*Heartbeat
	clk  *fakeClock
	a, b *recSink
	why  string // world a's gate
}

func newHB() *hbRig {
	r := &hbRig{clk: &fakeClock{t: time.Unix(0, 0)}, a: &recSink{}, b: &recSink{}}
	r.Heartbeat = NewHeartbeat(r.clk.now)
	r.AddWorld("a", r.a, func(string) string { return r.why })
	r.AddWorld("b", r.b, func(string) string { return "" })
	return r
}

func (r *hbRig) beat(world, tab string) BeatResult {
	return r.Beat(Beat{World: world, Account: "acct", Session: "s", Tab: tab})
}

const here, gone = "present  acct acct ", "absent  acct timeout"

func TestHeartbeatKeepsAndTimesOut(t *testing.T) {
	r := newHB()
	for range 5 {
		if res := r.beat("a", "t1"); !res.Present {
			t.Fatalf("beat = %+v", res)
		}
		r.clk.advance(BeatEvery)
		r.Sweep()
	}
	eq(t, r.a.take(), here, here, here, here, here)
	r.clk.advance(BeatWindow - BeatEvery - time.Second)
	r.Sweep()
	eq(t, r.a.take()) // one second short of the window
	r.clk.advance(time.Second)
	r.Sweep()
	eq(t, r.a.take(), gone)
}

func TestHeartbeatOneWorldAtATime(t *testing.T) {
	r := newHB()
	r.beat("a", "t1")
	r.clk.advance(5 * time.Second) // well inside the min gap: a new world still counts
	if res := r.beat("b", "t2"); !res.Present {
		t.Fatalf("beat in b = %+v", res)
	}
	eq(t, r.a.take(), here, gone)
	eq(t, r.b.take(), here)
}

func TestHeartbeatNewerTabSupersedes(t *testing.T) {
	r := newHB()
	r.beat("a", "t1")
	r.clk.advance(time.Second)
	if res := r.beat("a", "t2"); !res.Present || res.Superseded {
		t.Fatalf("newer tab = %+v", res)
	}
	r.clk.advance(BeatEvery)
	if res := r.beat("a", "t1"); !res.Superseded {
		t.Fatalf("older tab = %+v; want superseded", res)
	}
	// The older tab's beats don't keep the account here.
	r.clk.advance(BeatWindow - BeatEvery)
	r.Sweep()
	eq(t, r.a.take(), here, here, gone)
	if res := r.beat("a", "t1"); !res.Present || res.Superseded {
		t.Fatalf("the old tab after the newer one died = %+v; want it to take over", res)
	}
}

func TestHeartbeatIgnoresFastBeatsAndCaps(t *testing.T) {
	r := newHB()
	r.beat("a", "t1")
	for i := range 9 {
		r.clk.advance(2 * time.Second)
		if res := r.beat("a", "t1"); !res.Present || res.Limited {
			t.Fatalf("fast beat %d = %+v; want acknowledged", i, res)
		}
	}
	eq(t, r.a.take(), here) // 18s in: only the first counted
	if res := r.beat("a", "t1"); !res.Limited {
		t.Fatalf("11th beat in a minute = %+v; want limited", res)
	}
	r.clk.advance(beatRateSpan)
	if res := r.beat("a", "t1"); res.Limited || !res.Present {
		t.Fatalf("a minute later = %+v", res)
	}
}

func TestHeartbeatGateDoesntExtend(t *testing.T) {
	r := newHB()
	r.why = "offline"
	if res := r.beat("a", "t1"); res.Present || res.Reason != "offline" {
		t.Fatalf("gated beat = %+v", res)
	}
	eq(t, r.a.take())

	r.why = ""
	r.beat("a", "t1")
	r.why = "offline" // the stream ends
	for range 2 {
		r.clk.advance(BeatEvery)
		if res := r.beat("a", "t1"); !res.Present || res.Reason != "offline" {
			t.Fatalf("beat inside the window = %+v", res)
		}
	}
	r.clk.advance(BeatEvery)
	if res := r.beat("a", "t1"); res.Present {
		t.Fatalf("beat past the window = %+v", res)
	}
	eq(t, r.a.take(), here, gone)
}

func TestHeartbeatUnknownWorldAndCleanup(t *testing.T) {
	r := newHB()
	if res := r.beat("nope", "t1"); res.Present || res.Reason != "unsupported" {
		t.Fatalf("unknown world = %+v", res)
	}
	for i := range 20 {
		r.Beat(Beat{World: "b", Account: fmt.Sprint(i), Session: fmt.Sprint(i), Tab: "t"})
	}
	r.clk.advance(BeatWindow)
	r.Sweep()
	if len(r.seen) != 0 || len(r.sessions) != 0 {
		t.Fatalf("left behind: %d accounts, %d sessions", len(r.seen), len(r.sessions))
	}
}

func TestHeartbeatRemoveWorld(t *testing.T) {
	r := newHB()
	r.beat("a", "t1")
	r.RemoveWorld("a")
	r.a.take()
	r.clk.advance(BeatWindow)
	r.Sweep()
	if res := r.beat("a", "t1"); res.Present || res.Reason != "unsupported" {
		t.Fatalf("beat in a removed world = %+v", res)
	}
	eq(t, r.a.take())

	// Removed, and even added back, while a beat is being judged.
	r.AddWorld("a", r.a, func(string) string {
		r.RemoveWorld("a")
		r.AddWorld("a", r.a, func(string) string { return "" })
		return ""
	})
	if res := r.beat("a", "t1"); res.Present {
		t.Fatalf("a beat outlived its world: %+v", res)
	}
	eq(t, r.a.take())
	if res := r.beat("a", "t1"); !res.Present {
		t.Fatalf("beat after adding it back = %+v", res)
	}
}
