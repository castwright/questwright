package presence

import "testing"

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
