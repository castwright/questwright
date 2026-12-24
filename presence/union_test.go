package presence

import (
	"slices"
	"testing"
)

func TestUnionHoldsUntilTheLastSourceLetsGo(t *testing.T) {
	for _, order := range [][2]string{{"chat", "list"}, {"list", "chat"}} {
		rec := &recSink{}
		u := NewUnion(rec)
		u.From("chat").Present("tw", "Bob", "42", "c")
		u.From("list").Present("tw", "bob", "42", "c")
		rec.take()
		u.From(order[0]).Absent("tw", "bob", "", Timeout)
		eq(t, rec.take())
		u.From(order[1]).Absent("tw", "bob", "", Timeout)
		eq(t, rec.take(), "absent tw bob timeout")
		if len(u.held) != 0 {
			t.Fatalf("left behind: %v", u.held)
		}
	}
}

// Leaving on purpose isn't one source's opinion: it counts at once.
func TestUnionLeavingEndsEverySource(t *testing.T) {
	for _, reason := range []AbsentReason{Part, Quit, Kick} {
		rec := &recSink{}
		u := NewUnion(rec)
		u.From("chat").Present("irc", "bob", "", "#c")
		u.From("#c").Present("irc", "bob", "", "#c")
		rec.take()
		u.From("#c").Absent("irc", "bob", "", reason)
		eq(t, rec.take(), "absent irc bob "+reason.String())
	}
}

// Channel membership follows a new nick. Chat activity doesn't: its timeout
// comes under the nick that spoke, so it must not hold the new one forever.
func TestUnionRename(t *testing.T) {
	rec := &recSink{}
	u := NewUnion(rec)
	chat, list := u.From("chat"), u.From("#c")
	chat.Present("irc", "bob", "", "#c")
	list.Present("irc", "bob", "", "#c")
	u.Rename("irc", "bob", "bobby", "chat")
	rec.take()
	chat.Absent("irc", "bob", "", Timeout)
	rec.take()
	list.Absent("irc", "bobby", "", Timeout)
	eq(t, rec.take(), "absent irc bobby timeout")
}

// When a source goes away for good, everyone only it had goes with it.
func TestUnionRelease(t *testing.T) {
	rec := &recSink{}
	u := NewUnion(rec)
	u.Follow = true
	a, b := u.From("#a"), u.From("#b")
	a.Present("tw", "ann", "1", "#a")
	b.Present("tw", "bob", "2", "#b")
	b.Present("tw", "cat", "3", "#b")
	a.Present("tw", "cat", "3", "#a") // in both, last heard from in #a
	rec.take()
	u.Release("#a")
	got := rec.take()
	slices.Sort(got)
	eq(t, got, "absent tw ann timeout", "present tw cat 3 #b")
	u.Release("#b")
	got = rec.take()
	slices.Sort(got)
	eq(t, got, "absent tw bob timeout", "absent tw cat timeout")
	if len(u.held) != 0 {
		t.Fatalf("left behind: %v", u.held)
	}
}

// Follow moves people to a channel that still has them. Without it, a source
// letting go says nothing while another holds on.
func TestUnionFollow(t *testing.T) {
	for _, follow := range []bool{true, false} {
		rec := &recSink{}
		u := NewUnion(rec)
		u.Follow = follow
		a, b := u.From("#a"), u.From("#b")
		b.Present("tw", "ann", "1", "#b")
		a.Present("tw", "ann", "1", "#a")
		rec.take()
		a.Absent("tw", "ann", "", Timeout)
		if follow {
			eq(t, rec.take(), "present tw ann 1 #b")
		} else {
			eq(t, rec.take())
		}
	}
}

// With Follow, a part or a kick is about one channel. Quitting is about all of
// them.
func TestUnionFollowLeavingOneChannel(t *testing.T) {
	for _, reason := range []AbsentReason{Part, Kick, Quit} {
		rec := &recSink{}
		u := NewUnion(rec)
		u.Follow = true
		a, b := u.From("#a"), u.From("#b")
		a.Present("irc", "bob", "", "#a")
		b.Present("irc", "bob", "", "#b")
		rec.take()
		a.Absent("irc", "bob", "", reason)
		if reason == Quit {
			eq(t, rec.take(), "absent irc bob quit")
			continue
		}
		eq(t, rec.take())
		if got := u.Where("irc"); len(got) != 1 || got["irc|bob"] != "#b" || len(u.Where("tw")) != 0 {
			t.Errorf("Where = %v", got)
		}
		b.Absent("irc", "bob", "", reason)
		eq(t, rec.take(), "absent irc bob "+reason.String())
	}
}
