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

// A rename that drops the source the sink heard from last moves the person to
// one they still have: the same channel if they can. With Follow, it says so.
func TestUnionRenameDropsTheLastSource(t *testing.T) {
	for _, follow := range []bool{true, false} {
		for name, merge := range map[string]bool{"new nick": false, "nick already here": true} {
			rec := &recSink{}
			u := NewUnion(rec)
			u.Follow = follow
			if merge {
				u.From("#c").Present("irc", "bobby", "", "#c")
			}
			u.From("#a").Present("irc", "bob", "", "#a")
			u.From("#b").Present("irc", "bob", "", "#b")
			u.From("chat").Present("irc", "bob", "", "#b")
			rec.take()
			u.Rename("irc", "bob", "bobby", "chat")
			if got := u.Where("irc"); len(got) != 1 || got["irc|bobby"] != "#b" {
				t.Errorf("%s: Where = %v; want bobby in #b", name, got)
			}
			if !follow {
				eq(t, rec.take())
				continue
			}
			eq(t, rec.take(), "present irc bobby  #b")
			u.From("#b").Absent("irc", "bobby", "", Part)
			eq(t, rec.take(), "present irc bobby  #a")
		}
	}
}

// Someone only chat had, renamed to a nick a list has, is where the list says.
func TestUnionRenameOntoAnother(t *testing.T) {
	rec := &recSink{}
	u := NewUnion(rec)
	u.Follow = true
	u.From("#c").Present("irc", "bobby", "", "#c")
	u.From("chat").Present("irc", "bob", "", "#a")
	rec.take()
	u.Rename("irc", "bob", "bobby", "chat")
	eq(t, rec.take(), "present irc bobby  #c")
}

func TestUnionKnowsEveryChannelSomeoneIsIn(t *testing.T) {
	u := NewUnion(&recSink{})
	u.From("list:a").Present("tw", "Fan", "1", "ann")
	u.From("list:b").Present("tw", "fan", "1", "bob")
	u.From("chat").Present("tw", "fan", "1", "bob")
	u.From("chat").Present("yt", "fan", "2", "tube")
	if got := u.In("tw"); len(got) != 1 || !slices.Equal(got["tw|fan"], []string{"ann", "bob"}) {
		t.Errorf("in %v", got)
	}
	u.From("list:a").Absent("tw", "fan", "1", Timeout)
	if got := u.In("tw")["tw|fan"]; !slices.Equal(got, []string{"bob"}) {
		t.Errorf("after leaving ann, in %v", got)
	}
}

// Hearing about someone again from a source that already has them there doesn't
// move them back to it.
func TestUnionToldAgainStaysPut(t *testing.T) {
	sink := &recSink{}
	u := NewUnion(sink)
	u.Follow = true
	u.From("list:#a").Present("net", "bob", "7", "#a")
	u.From("chat").Present("net", "bob", "7", "#b")
	sink.take()
	u.From("list:#a").Present("net", "bob", "7", "#a")
	eq(t, sink.take(), "present net bob 7 #b")
	u.From("chat").Absent("net", "bob", "7", Timeout)
	eq(t, sink.take(), "present net bob 7 #a")
	u.From("list:#a").Absent("net", "bob", "7", Timeout)
	eq(t, sink.take(), "absent net bob timeout")
}

// Chat letting go of someone the chatters list still has leaves them where the
// list has them, whether or not the sink follows people about.
func TestUnionToldAgainAfterChatLetsGo(t *testing.T) {
	sink := &recSink{}
	u := NewUnion(sink)
	u.From("list").Present("tw", "bob", "7", "ann")
	u.From("chat").Present("tw", "bob", "7", "ann")
	u.From("chat").Absent("tw", "bob", "7", Timeout)
	sink.take()
	u.From("list").Present("tw", "bob", "7", "ann")
	eq(t, sink.take(), "present tw bob 7 ann")
}
