package game

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
)

type hunters struct {
	*Manager
	t   *testing.T
	r   *recorder
	now time.Time
}

// newHunters is a stream world with ann, bob, cat, dan and eve online, on a clock the
// test moves.
func newHunters(t *testing.T) *hunters {
	t.Helper()
	m, r, _ := newMgr()
	m.SetRuleset(&Stream{})
	m.interval = 10 * time.Second
	h := &hunters{Manager: m, t: t, r: r, now: time.Unix(1_800_000_000, 0)}
	m.now = func() time.Time { return h.now }
	for _, n := range []string{"ann", "bob", "cat", "dan", "eve"} {
		enrollOnline(m, n)
		_ = m.store.HSet(context.Background(), sheetKey("net|"+n), "ttl", 100_000)
	}
	r.lines = nil
	return h
}

func (h *hunters) id(n string) string { return HeroID(context.Background(), h.store, "net|"+n) }

// does has n's hero do that from the page.
func (h *hunters) does(n, what string) string {
	h.t.Helper()
	said, ok := h.Act("net|"+n, ActParty, what)
	if !ok || said == "" {
		h.t.Fatalf("%s: %q said %q, %v", n, what, said, ok)
	}
	return said
}

func (h *hunters) wants(said, want string) {
	h.t.Helper()
	if !strings.Contains(said, want) {
		h.t.Errorf("said %q; want %q", said, want)
	}
}

func (h *hunters) sheet(n string) map[string]int64 {
	s, _ := h.store.HGetAll(context.Background(), sheetKey("net|"+n))
	return s
}

func (h *hunters) news() string {
	feed, _ := ReadFeed(context.Background(), h.store, 1)
	if len(feed) == 0 {
		return ""
	}
	return feed[0].Text
}

func TestAPartyHuntsTogether(t *testing.T) {
	h, ctx := newHunters(t), context.Background()
	h.wants(h.does("ann", ""), "isn't in a hunting party")
	h.wants(h.does("ann", "go"), "isn't in a hunting party")
	h.wants(h.does("bob", "join "+h.id("ann")), "aren't in a party")
	h.wants(h.does("ann", "open"), "getting a hunting party together")
	h.wants(h.does("ann", "open"), "in a party already")
	h.wants(h.does("ann", "go"), "at least 2")
	h.wants(h.does("ann", "join "+h.id("ann")), "that's you")
	h.wants(h.does("bob", "join "+h.id("ann")), "ann, bob")
	h.wants(h.does("cat", "join "+h.id("bob")), "ann, bob, cat") // by anyone in it
	h.wants(h.does("dan", "join "+h.id("ann")), "dan")
	h.wants(h.does("eve", "join "+h.id("ann")), "full")
	h.does("dan", "leave")
	h.wants(h.does("bob", "go"), "ann leads")
	h.wants(h.does("ann", "go"), "set off on a hunt: 72 monsters")
	h.wants(h.does("eve", "join "+h.id("ann")), "set off already")
	h.wants(h.does("ann", "go"), "set off already")

	// ann and bob are there throughout; cat only turns up at the end.
	h.dropHero("net|cat")
	for range 10 {
		h.now = h.now.Add(h.interval)
		h.partyTick(ctx)
	}
	enrollOnline(h.Manager, "cat")
	_ = h.store.HSet(ctx, sheetKey("net|cat"), "ttl", 100_000)
	before := map[string]map[string]int64{"ann": h.sheet("ann"), "bob": h.sheet("bob"), "cat": h.sheet("cat")}
	for i := range 72 {
		h.questKillCredit(ctx, "net|"+[]string{"ann", "bob"}[i%2])
		h.questKillCredit(ctx, "net|eve") // hers are her own
	}
	h.r.lines = h.r.lines[1:] // what cat typed to come back
	h.wants(h.news(), "ann, bob, cat felled 72 monsters together")
	for n, was := range before {
		now := h.sheet(n)
		gold, sooner := now["gold"]-was["gold"], was["ttl"]-now["ttl"]
		if n == "cat" && (gold != 0 || sooner != 0) {
			t.Errorf("cat wasn't there, and got %dg and %ds", gold, sooner)
		}
		if n != "cat" && (gold != huntGold(0) || sooner < streamSpan/5 || sooner > streamSpan/4) {
			t.Errorf("%s got %dg and %ds", n, gold, sooner)
		}
	}
	if len(h.r.lines) != 0 {
		t.Errorf("chat heard %q", h.r.lines)
	}

	// They're still together, and rested in two hours from when they set off.
	h.wants(h.does("ann", "go"), "ann has to rest another 1 hour")
	h.now = h.now.Add(huntRest * time.Second)
	h.wants(h.does("ann", "go"), "set off on a hunt")
}

func TestAHuntRunsOut(t *testing.T) {
	h, ctx := newHunters(t), context.Background()
	h.does("ann", "open")
	h.does("bob", "join "+h.id("ann"))
	h.does("ann", "go")
	h.questKillCredit(ctx, "net|bob")
	was := h.sheet("bob")
	h.partyTick(ctx)
	h.now = h.now.Add(huntSecs * time.Second)
	h.partyTick(ctx)
	h.wants(h.news(), "ann, bob felled 1 of 48")
	if now := h.sheet("bob"); now["ttl"] != was["ttl"] || now["gold"] != was["gold"] {
		t.Errorf("a hunt that ran out changed bob from %v to %v", was, now)
	}
	h.does("ann", "leave") // rest goes with the hero, not the party
	h.does("ann", "open")
	h.does("cat", "join "+h.id("ann"))
	h.wants(h.does("ann", "go"), "ann has to rest")
}

func TestAskingSomeoneAlong(t *testing.T) {
	h, ctx := newHunters(t), context.Background()
	h.wants(h.does("ann", "ask "+h.id("bob")), "asks bob along") // which opens a party
	h.wants(h.news(), "ann asks bob along")
	h.wants(h.does("ann", "ask "+h.id("bob")), "just asked bob")
	h.does("ann", "leave") // and starting over doesn't get round that
	h.wants(h.does("ann", "ask "+h.id("bob")), "just asked bob")
	h.now = h.now.Add(askAgain)
	h.does("ann", "ask "+h.id("bob"))
	if n := h.PartyNote("net|bob"); n == nil || n.By != "ann" {
		t.Errorf("bob's told %+v", n)
	}
	h.does("cat", "open")
	h.wants(h.does("ann", "ask "+h.id("cat")), "in a party already")
	mine, open := h.Parties("net|bob")
	if mine != nil || len(open) != 2 || !open[0].Asked || open[0].Members[0].Name != "ann" || open[1].Asked {
		t.Errorf("bob could join %+v", open)
	}
	h.dropHero("net|dan")
	h.wants(h.does("ann", "ask "+h.id("dan")), "isn't around")
	h.wants(h.does("dan", "open"), "has to be online")
	h.does("bob", "join "+h.id("ann"))
	if mine, open = h.Parties("net|bob"); mine == nil || len(mine.Members) != 2 || mine.Asked || len(open) != 1 {
		t.Errorf("bob's in %+v, and could join %+v", mine, open)
	}
	for _, bad := range []string{"join", "ask", "nonsense"} {
		h.wants(h.does("eve", bad), "usage")
	}
	h.wants(h.does("eve", "join nobody"), "aren't playing")
	if said, _ := h.Act("net|nobody", ActParty, "open"); !strings.Contains(said, "not playing") {
		t.Errorf("nobody opened one: %q", said)
	}
	_ = ctx
}

// Chat has the same, by name, and answers whoever asked.
func TestPartiesInChat(t *testing.T) {
	h := newHunters(t)
	say := func(n, text string) string {
		h.r.lines = nil
		h.Handle(chat.Message{Network: "net", Channel: "#chan", Nick: n, Text: text})
		return strings.Join(h.r.lines, "\n")
	}
	h.wants(say("ann", "!rpg party"), "!rpg party open")
	h.wants(say("ann", "!rpg party open"), "!rpg party join ann")
	h.wants(say("bob", "!rpg party join ann"), "ann, bob")
	h.wants(say("ann", "!rpg party ask cat"), "!rpg party join ann")
	h.wants(say("ann", "!rpg party ask nobody"), "nobody isn't playing")
	h.wants(say("ann", "!rpg party go"), "set off on a hunt")
	h.wants(say("bob", "!rpg party"), "felled 0 of 48, with 30 minutes")
	h.wants(say("bob", "!rpg party leave"), "bob leaves")
	h.SetRuleset(Classic{})
	h.wants(say("cat", "!rpg party open"), "no hunting parties in this world")
}

// People wander off while a party gathers, or are wiped. The next one leads.
func TestPartiesLoseWhoLeft(t *testing.T) {
	h, ctx := newHunters(t), context.Background()
	h.does("ann", "open")
	h.does("bob", "join "+h.id("ann"))
	h.does("cat", "join "+h.id("ann"))
	h.partyTick(ctx)
	h.dropHero("net|ann")
	h.now = h.now.Add((partyIdle - 1) * time.Second)
	h.partyTick(ctx)
	if mine, _ := h.Parties("net|bob"); mine.Members[0].Name != "ann" || mine.Members[0].Online {
		t.Errorf("a short break: %+v", mine)
	}
	h.dropHero("net|cat") // gone as they set off, so not going
	h.now = h.now.Add(time.Second)
	h.partyTick(ctx)
	h.wants(h.does("bob", ""), "in the party: bob, cat")
	h.does("dan", "join "+h.id("bob"))
	h.wants(h.does("bob", "go"), "bob, dan set off")
	h.wipeChar(ctx, "net|bob")
	if mine, _ := h.Parties("net|dan"); mine == nil || len(mine.Members) != 1 {
		t.Errorf("after bob was wiped, dan's in %+v", mine)
	}
	h.does("dan", "leave")
	if blob, _ := h.store.GetStr(ctx, partiesKey()); blob != "" {
		t.Errorf("nobody's left, and there's still %s", blob)
	}
}

// A restart in the middle of a hunt costs nothing but the kills since the last tick.
func TestAHuntOutlivesARestart(t *testing.T) {
	h, ctx := newHunters(t), context.Background()
	h.does("ann", "open")
	h.does("bob", "join "+h.id("ann"))
	h.does("ann", "go")
	for range 5 {
		h.questKillCredit(ctx, "net|ann")
	}
	h.partyTick(ctx)
	h.parties = nil
	if err := h.loadParties(ctx); err != nil {
		t.Fatal(err)
	}
	h.wants(h.does("bob", ""), "felled 5 of 48")
}

// A hunt has to be worth going on and possible to lose, at every level.
func TestHuntSharesFitEveryLevel(t *testing.T) {
	last := int64(1 << 30)
	for _, l := range []int64{0, 10, 30, 60, 81, 200} {
		n := huntShare(l)
		if n < 1 || n > last {
			t.Errorf("level %d: %d, after %d", l, n, last)
		}
		last = n
	}
	if s := fmt.Sprint(huntShare(0), huntShare(30), huntShare(60), huntShare(81)); s != "24 15 6 3" {
		t.Errorf("shares are %s; if that's meant, simulate it again", s)
	}
}

// Someone who's just hunted can't hold up a party that hasn't.
func TestTheRestedDontWaitForTheTired(t *testing.T) {
	h := newHunters(t)
	h.does("ann", "open")
	h.does("bob", "join "+h.id("ann"))
	h.does("ann", "go")
	h.does("bob", "leave")
	h.does("cat", "open")
	h.wants(h.does("bob", "join "+h.id("cat")), "bob has to rest another 2 hours")
	h.does("dan", "join "+h.id("cat"))
	h.wants(h.does("cat", "go"), "set off")
}

// A pause stops a hunt's clock too.
func TestAPauseWaitsForTheHunt(t *testing.T) {
	h := newHunters(t)
	h.does("ann", "open")
	h.does("bob", "join "+h.id("ann"))
	h.does("ann", "go")
	h.putOff(context.Background(), huntSecs)
	h.now = h.now.Add(huntSecs * time.Second)
	h.partyTick(context.Background())
	h.wants(h.does("ann", ""), "with 30 minutes left")
}

// Opening and leaving over and over is told once, and nobody's asked for ever.
func TestPartiesDontFillTheFeed(t *testing.T) {
	h, ctx := newHunters(t), context.Background()
	for range 5 {
		h.does("ann", "open")
		h.does("ann", "leave")
	}
	feed, _ := ReadFeed(ctx, h.store, 50)
	n := 0
	for _, l := range feed {
		if strings.Contains(l.Text, "getting a hunting party together") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("told %d times", n)
	}
	for i := range askMost {
		enrollOnline(h.Manager, fmt.Sprintf("x%d", i))
		h.wants(h.does("ann", "ask "+h.id(fmt.Sprintf("x%d", i))), "along")
	}
	h.wants(h.does("ann", "ask "+h.id("bob")), "asked a lot of people")
	h.wants(h.does("x0", "decline"), "stays home")
	if n := h.PartyNote("net|x0"); n != nil {
		t.Errorf("x0 said no, and is still told %+v", n)
	}
	h.now = h.now.Add(askAgain)
	h.wants(h.does("ann", "ask "+h.id("x0")), "asks x0 along")
}
