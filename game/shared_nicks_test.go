package game

import (
	"context"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/presence"
)

func twoBobs() *namesRig {
	n := newNames()
	n.SetSharedNicks(func(network string) bool { return network == "tube" })
	n.say("Bob", "1", "!rpg")
	n.say("bob", "2", "!rpg")
	return n
}

func (n *namesRig) onlineKeys() string {
	var keys []string
	for _, p := range n.snapshot() {
		keys = append(keys, p.key)
	}
	return strings.Join(keys, " ")
}

func TestSharedNickBothStayOnline(t *testing.T) {
	n := twoBobs()
	if got := n.onlineKeys(); got != "yt|1 yt|2" {
		t.Fatalf("online = %q; want both Bobs", got)
	}
	n.Absent("tube", "Bob", "1", presence.Timeout)
	if got := n.onlineKeys(); got != "yt|2" {
		t.Fatalf("online after the first Bob left = %q; want the second", got)
	}
}

// One person is one entry, whatever they call themselves.
func TestSharedNickNewNameSameEntry(t *testing.T) {
	n := twoBobs()
	n.Present("tube", "Robert", "1", "#c")
	if p, _ := n.onlinePlayer("tube", "whatever", "1"); p.nick != "Robert" {
		t.Errorf("nick = %q; want the new one", p.nick)
	}
	n.Absent("tube", "Bob", "1", presence.Timeout) // under the old name
	if got := n.onlineKeys(); got != "yt|2" {
		t.Errorf("online = %q; want only the other Bob", got)
	}
}

// IRC doesn't always say which account is behind a nick, so the nick decides.
func TestUniqueNickIgnoresAccount(t *testing.T) {
	n := twoBobs()
	n.Handle(chat.Message{Network: "irc", Channel: "#c", Nick: "carol", Account: "carol", Text: "!rpg"})
	n.OnNick(event.Event{Kind: event.Nick, Network: "irc", Nick: "carol", Text: "caz"})
	n.Absent("irc", "caz", "", presence.Part)
	if got := n.onlineKeys(); got != "yt|1 yt|2" {
		t.Errorf("online = %q; want carol gone", got)
	}
}

func TestDuelSharedNick(t *testing.T) {
	n := twoBobs()
	n.say("al", "3", "!rpg")
	id := func(key string) string { return HeroID(context.Background(), n.store, key)[:shortID] }
	if got := n.say("al", "3", "!rpg duel bob"); !strings.Contains(got, "more than one hero goes by bob") || !strings.Contains(got, id("yt|1")+", "+id("yt|2")) {
		t.Errorf("duel with two Bobs around = %q; want to be asked which", got)
	}
	if got := n.say("al", "3", "!rpg duel "+id("yt|2")); !strings.Contains(got, "and bob [") {
		t.Errorf("duel by ID = %q; want a spar with bob", got)
	}
	if got := n.say("Bob", "1", "!rpg duel bob"); !strings.Contains(got, "spar") {
		t.Errorf("Bob against the other bob = %q; want a spar", got)
	}
	if got := n.say("al", "3", "!rpg duel al"); !strings.Contains(got, "shadowboxes") {
		t.Errorf("duel with yourself = %q", got)
	}
}
