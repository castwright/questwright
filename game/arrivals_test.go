package game

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/presence"
)

// places keeps what was said apart by channel.
type places map[string][]string

func (p places) Say(network, channel, text string) {
	p[network+channel] = append(p[network+channel], text)
}
func (p places) Action(network, channel, text string) { p.Say(network, channel, text) }

func (p places) arrivals(at string) []string {
	var out []string
	for _, l := range p[at] {
		if strings.Contains(l, "the realm.") && strings.HasPrefix(l, "🚪") {
			out = append(out, l)
		}
	}
	return out
}

// arrivalWorld has these heroes made and offline, long enough ago to be news.
func arrivalWorld(t *testing.T, level Announce, nicks ...string) (*Manager, places, *time.Time) {
	t.Helper()
	m, _, _ := newMgr()
	out, now := places{}, time.Unix(1_800_000_000, 0)
	m.out, m.now = out, func() time.Time { return now }
	m.SetAnnounce(level)
	for _, n := range nicks {
		m.Handle(chanMsg(n, "!rpg"))
		m.Absent("net", n, "", presence.Timeout)
	}
	now = now.Add(arrivalAgain)
	m.Tick()
	if got := out.arrivals("net#chan"); len(got) != 0 {
		t.Fatalf("nobody's here, but chat heard %q", got)
	}
	return m, out, &now
}

func TestArrivalsAreGrouped(t *testing.T) {
	all := []string{"ann", "bob", "cat", "dan", "eve"}
	for n, want := range map[int]string{
		1: "🚪 ann enters the realm.",
		2: "🚪 ann and bob enter the realm.",
		3: "🚪 ann, bob and cat enter the realm.",
		4: "🚪 ann, bob, cat and 1 other enter the realm.",
		5: "🚪 ann, bob, cat and 2 others enter the realm.",
	} {
		m, out, _ := arrivalWorld(t, AnnounceBig, all...)
		for _, nick := range all[:n] {
			m.Present("net", nick, "", "#chan")
		}
		m.Tick()
		m.Tick()
		if got := out.arrivals("net#chan"); len(got) != 1 || got[0] != want {
			t.Errorf("%d arrive: %q, want only %q", n, got, want)
		}
	}
}

func TestArrivalsWaitTheirTurn(t *testing.T) {
	m, out, now := arrivalWorld(t, AnnounceBig, "ann", "bob", "cat")
	m.Present("net", "ann", "", "#chan")
	m.Tick()
	m.Present("net", "bob", "", "#chan")
	m.Present("net", "cat", "", "#chan")
	m.Tick()
	if got := out.arrivals("net#chan"); len(got) != 1 {
		t.Fatalf("too soon for a second line: %q", got)
	}
	m.Absent("net", "cat", "", presence.Timeout)
	*now = now.Add(arrivalGap)
	m.Tick()
	if got := out.arrivals("net#chan"); len(got) != 2 || got[1] != "🚪 bob enters the realm." {
		t.Fatalf("want bob, and not cat who left: %q", got)
	}
}

// A dropped connection isn't news, even when the server restarts in between.
func TestAnArrivalIsNewsOnce(t *testing.T) {
	m, out, now := arrivalWorld(t, AnnounceBig, "ann")
	m.Present("net", "ann", "", "#chan")
	m.Tick()
	m.Absent("net", "ann", "", presence.Timeout)
	*now = now.Add(time.Hour)
	again, _, _ := newMgrOn(m.store)
	again.out, again.now = out, m.now
	again.SetAnnounce(AnnounceBig)
	again.Present("net", "ann", "", "#chan")
	again.Tick()
	if got := out.arrivals("net#chan"); len(got) != 1 {
		t.Fatalf("back within the hour: %q", got)
	}
	again.Absent("net", "ann", "", presence.Timeout)
	*now = now.Add(arrivalAgain)
	again.Present("net", "ann", "", "#chan")
	again.Tick()
	if got := out.arrivals("net#chan"); len(got) != 2 {
		t.Fatalf("back the next day should be news: %q", got)
	}
}

func TestArrivalsSkipTheWelcomedAndTheSilent(t *testing.T) {
	m, out, _ := arrivalWorld(t, AnnounceBig)
	m.Handle(chanMsg("new", "!rpg"))
	m.Tick()
	if got := out.arrivals("net#chan"); len(got) != 0 {
		t.Errorf("a new hero already got a welcome: %q", got)
	}
	m, out, _ = arrivalWorld(t, AnnounceNone, "ann")
	m.Present("net", "ann", "", "#chan")
	m.Tick()
	if got := out.arrivals("net#chan"); len(got) != 0 {
		t.Errorf("announce none: %q", got)
	}
}

// Each arrival is told in its own chat, once per hero, game tab included.
func TestArrivalsGoWhereTheHeroIs(t *testing.T) {
	m, out, _ := arrivalWorld(t, AnnounceBig, "ann", "bob")
	m.Present("net", "ann", "", "#chan")
	m.PresentHero("net|ann", "net", "#chan")
	m.PresentHero("net|bob", "net", "#two")
	m.Tick()
	if a, b := out.arrivals("net#chan"), out.arrivals("net#two"); len(a) != 1 || len(b) != 1 || !strings.Contains(a[0], "ann") || !strings.Contains(b[0], "bob") {
		t.Fatalf("#chan heard %q, #two heard %q", a, b)
	}
}

func TestResetIsToldInEveryChat(t *testing.T) {
	for level, elsewhere := range map[Announce]int{AnnounceBig: 1, AnnounceNone: 0} {
		m, _, st := newMgr()
		out := places{}
		m.out = out
		m.SetAnnounce(level)
		m.SetAuthz(func(msg chat.Message) bool { return msg.Nick == "boss" })
		for _, ch := range []string{"#chan", "#two", "#two"} {
			for _, n := range []string{"ann", "bob"} {
				m.Handle(chat.Message{Network: "net", Channel: ch, Nick: n + ch, Text: "!rpg"})
			}
		}
		m.Handle(chanMsg("boss", "!rpg reset all yes"))
		count := func(at string) (n int) {
			for _, l := range out[at] {
				if strings.Contains(l, "wiped clean — 4 characters") {
					n++
				}
			}
			return n
		}
		if a, b := count("net#chan"), count("net#two"); a != 1 || b != elsewhere {
			t.Errorf("level %d: #chan heard it %d times, #two %d", level, a, b)
		}
		if feed, _ := ReadFeed(context.Background(), st, 1); len(feed) != 1 || !strings.Contains(feed[0].Text, "wiped clean") {
			t.Errorf("level %d: feed is %v", level, feed)
		}
	}
}
