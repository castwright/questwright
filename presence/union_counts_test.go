package presence

import (
	"slices"
	"testing"
)

type callLog []string

func (l *callLog) Present(_, nick, _, channel string) { *l = append(*l, "+"+nick+"@"+channel) }
func (l *callLog) Absent(_, nick, _ string, r AbsentReason) {
	*l = append(*l, "-"+nick+":"+r.String())
}

func TestUnionCounts(t *testing.T) {
	var log, met callLog
	live := map[string]bool{}
	u := NewUnion(&log)
	u.Follow = true
	u.Counts = func(_, channel string) bool { return live[channel] }
	u.Met = met.Present
	want := func(when string, calls ...string) {
		t.Helper()
		if !slices.Equal([]string(log), calls) {
			t.Errorf("%s: %v; want %v", when, log, calls)
		}
		log = nil
	}
	a, b := u.From("a"), u.From("b")
	a.Present("n", "v", "", "a")
	want("in a chat that doesn't count")
	if !slices.Equal([]string(met), []string{"+v@a"}) {
		t.Errorf("met = %v", met)
	}
	if len(u.Where("n")) != 0 || u.Present("n", "v", "") {
		t.Error("they're somewhere, and nowhere counts")
	}
	a.Absent("n", "v", "", Part)
	want("left without ever being present")
	a.Present("n", "v", "", "a")
	live["a"] = true
	u.Recheck()
	want("it starts to count", "+v@a")
	u.Recheck()
	want("nothing changed")
	b.Present("n", "v", "", "b")
	want("also in one that doesn't", "+v@a")
	live["a"], live["b"] = false, true
	u.Recheck()
	want("the other one counts instead", "+v@b")
	b.Absent("n", "v", "", Part)
	want("left the one that counts", "-v:timeout")
	live["a"] = true
	u.Recheck()
	want("the one they stayed in", "+v@a")
	live["a"] = false
	u.Recheck()
	want("nothing counts", "-v:timeout")
	u.Release("a")
	want("the channel goes, and they'd gone")
}
