package game

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/presence"
)

type namesRig struct {
	*Manager
	r *recorder
}

// newNames is a world on an ID-keyed platform, where everyone's an admin.
func newNames() *namesRig {
	m, r, _ := newMgr()
	m.resolve = func(network, account, nick string) string {
		if account != "" {
			return "yt|" + account
		}
		return network + "|" + strings.ToLower(nick)
	}
	m.SetAuthz(func(chat.Message) bool { return true })
	return &namesRig{m, r}
}

func (n *namesRig) say(nick, id, text string) string {
	n.Handle(chat.Message{Network: "tube", Channel: "#c", Nick: nick, Account: id, Text: text})
	return n.r.last()
}

func (n *namesRig) leave(nick string) { n.Absent("tube", nick, "", presence.Timeout) }

func (n *namesRig) gold(id string) int64 {
	s, _ := n.store.HGetAll(context.Background(), sheetKey("yt|"+id))
	return s["gold"]
}

func TestNamedCommandsFindIDKeyedHeroes(t *testing.T) {
	n := newNames()
	n.say("Bob", "1", "!rpg")
	n.say("al", "2", "!rpg")
	for _, online := range []bool{true, false} {
		if !online {
			n.leave("Bob")
		}
		for _, cmd := range []string{"status bob", "sheet @Bob", "feats bob", "pet bob", "bestiary bob", "push bob 5", "hog bob", "setlevel bob 3", "gold bob 10"} {
			if got := n.say("al", "2", "!rpg "+cmd); strings.Contains(got, "isn't playing") || strings.Contains(got, "no one") {
				t.Errorf("online=%v: !rpg %s = %q", online, cmd, got)
			}
		}
	}
	n.say("al", "2", "!rpg gold al 100")
	before := n.gold("1")
	n.say("al", "2", "!rpg give @bob 40")
	if got := n.gold("1") - before; got != 40 {
		t.Errorf("bob got %dg; want 40 (%s)", got, n.r.last())
	}
	if got := n.say("al", "2", "!rpg status nobody"); !strings.Contains(got, "isn't playing") {
		t.Errorf("a stranger = %q", got)
	}
}

func TestSharedNames(t *testing.T) {
	n := newNames()
	clock := time.Unix(1000, 0)
	n.now = func() time.Time { return clock }
	n.say("al", "9", "!rpg")
	n.say("al", "9", "!rpg gold al 100")
	n.say("Bob", "1", "!rpg")
	n.leave("Bob")
	clock = clock.Add(time.Minute)
	n.say("Bob", "2", "!rpg")

	// Online beats offline.
	n.say("al", "9", "!rpg give bob 10")
	if n.gold("2") != 10 || n.gold("1") != 0 {
		t.Fatalf("gold went to the wrong bob: %d/%d", n.gold("1"), n.gold("2"))
	}
	// Both away: reads take the latest, changes ask.
	n.leave("Bob")
	if key := n.lookup(context.Background(), "tube", "bob"); key != "yt|2" {
		t.Errorf("read = %s; want the bob seen last", key)
	}
	first := HeroID(context.Background(), n.store, "yt|1")[:shortID]
	if got := n.say("al", "9", "!rpg reset bob"); !strings.Contains(got, "more than one") || !strings.Contains(got, first) || strings.Contains(got, "yt|") {
		t.Errorf("reset = %q", got)
	}
	n.say("al", "9", "!rpg give "+first+" 10")
	if n.gold("1") != 10 {
		t.Errorf("giving by ID: %q", n.r.last())
	}
	// Once the first bob renames, the name means one hero again.
	n.say("Robert", "1", "!rpg")
	n.leave("Robert")
	n.say("al", "9", "!rpg give bob 10")
	if n.gold("2") != 20 {
		t.Errorf("after a rename: %q", n.r.last())
	}
}

func TestRetiredHeroesDontAnswer(t *testing.T) {
	n := newNames()
	n.say("bob", "1", "!rpg")
	n.say("al", "2", "!rpg")
	n.Retire("yt|1")
	if got := n.say("al", "2", "!rpg give bob 1"); !strings.Contains(got, "isn't playing") {
		t.Errorf("give to a retired hero = %q", got)
	}
	// !unlink gives the old hero back.
	n.say("bob", "1", "!rpg")
	n.leave("bob")
	if got := n.say("al", "2", "!rpg status bob"); strings.Contains(got, "isn't playing") {
		t.Errorf("status after the hero came back = %q", got)
	}
	// Retiring a key with no hero here mustn't leave a stub that looks enrolled.
	n.Retire("yt|3")
	if s, _ := n.store.HGetAll(context.Background(), sheetKey("yt|3")); len(s) != 0 {
		t.Errorf("retiring nobody wrote a sheet: %v", s)
	}
}

// A quester keyed by a services account ruins the quest by leaving, like
// anyone else in a classic world.
func TestLeavingFailsQuestForAccountKeyedHero(t *testing.T) {
	m, _, _ := newMgr()
	m.resolve = func(network, account, nick string) string {
		if account != "" {
			return network + "|" + account
		}
		return network + "|" + nick
	}
	for _, nick := range []string{"al", "bo", "cy"} {
		m.Handle(chat.Message{Network: "net", Channel: "#c", Nick: nick, Account: "acct-" + nick, Text: "!rpg"})
	}
	m.startQuest(context.Background())
	if m.quest == nil {
		t.Fatal("no quest started")
	}
	for _, nick := range []string{"al", "bo", "cy"} {
		m.Absent("net", nick, "", presence.Part)
	}
	if m.quest != nil {
		t.Fatal("the quest survived its whole party leaving")
	}
}

// Giving to another of your own linked names used to copy the item.
func TestGiveToYourOtherNameIsRefused(t *testing.T) {
	m, r, _ := newMgr()
	m.resolve = func(_, _, _ string) string { return "acct" }
	ctx := context.Background()
	m.Handle(chanMsg("bob", "!rpg"))
	m.writeStash(ctx, "acct", []stashItem{{Slot: "ring", Level: 5}})
	m.Handle(chanMsg("bob", "!rpg give robert item 1"))
	if got := len(m.readStash(ctx, "acct")); got != 1 || !strings.Contains(r.last(), "yourself") {
		t.Fatalf("stash has %d items: %q", got, r.last())
	}
}

func TestDiscordNamesWithSpaces(t *testing.T) {
	n := newNames()
	n.say("Some Body", "1", "!rpg")
	n.leave("Some Body")
	if got := n.say("al", "2", "!rpg status some_body"); strings.Contains(got, "isn't playing") {
		t.Errorf("status = %q", got)
	}
}
