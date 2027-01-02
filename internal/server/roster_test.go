package server

import (
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
)

// Playing in one stream is enough to play in the next: nobody types !rpg twice.
func TestJoinOncePlayEverywhere(t *testing.T) {
	n := mustNetwork(t)
	startServer(t, n.Server)
	ctx := t.Context()
	hubOf(t, n.tw.fakeAdapter)
	must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
	must(t, n.AddWorld(ctx, slow("bob", tw("bob")...)))
	goLive(n.Server, "ann", "bob")
	hub := n.hub("tw")
	hero := func(world, nick string) bool {
		_, ok := n.World(world).Game.HeroLevel("twitch|id-" + nick)
		return ok
	}
	soon := func() { // the next one to ask gets a fresh read
		n.roster.mu.Lock()
		defer n.roster.mu.Unlock()
		n.roster.read = time.Time{}
	}

	hub.Deliver(line("ann", "vi", "!rpg"))
	hub.Deliver(line("ann", "lurk", "hello"))
	if !hero("ann", "vi") || hero("ann", "lurk") {
		t.Fatal("want a hero for whoever asked, and nobody else")
	}
	said := n.tw.saidTo("bob")
	for deadline := time.Now().Add(5 * time.Second); !hero("bob", "vi"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) { // bob's world may still be starting, so once isn't enough
			t.Fatal("vi plays in ann's world, and has to ask again in bob's")
		}
		soon()
		hub.Deliver(line("bob", "vi", "hi bob"))
	}
	hub.Deliver(line("bob", "lurk", "hi bob"))
	if !n.World("bob").Game.IsOnline("twitch|id-vi") {
		t.Error("vi's new hero isn't online")
	}
	if hero("bob", "lurk") {
		t.Error("lurk never asked to play, and got a hero for talking")
	}
	if now := n.tw.saidTo("bob"); now != said {
		t.Errorf("joining by itself should be quiet; bob's chat got %q", now)
	}

	// They have a hero in ann's: being seen there must not start them again.
	must(t, n.World("ann").Store.HSet(ctx, "rpg:p:twitch|id-vi", "level", 9))
	soon()
	n.hub("tw").Presence("ann").Present("tw", "vi", "id-vi", "ann")
	if lvl, _ := n.World("ann").Game.HeroLevel("twitch|id-vi"); lvl != 9 {
		t.Errorf("vi's level 9 hero is level %d now", lvl)
	}
}

// On a chat list is in the chat, whether or not they say anything.
func TestJoinOnceCountsLurkers(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	must(t, n.AddWorld(t.Context(), slow("ann", tw("ann")...)))
	must(t, n.AddWorld(t.Context(), slow("bob", tw("bob")...)))
	n.hub("tw").Deliver(line("ann", "vi", "!rpg"))
	n.roster.read = time.Time{}
	n.hub("tw").Presence("bob").Present("", "vi", "id-vi", "bob")
	if _, ok := n.World("bob").Game.HeroLevel("twitch|id-vi"); !ok {
		t.Error("vi's in bob's chat, and has no hero there")
	}
}

// Talking costs you in a classic world, so that one waits to be asked.
func TestJoinOnceLeavesClassicAlone(t *testing.T) {
	srv, err := New(testConfig("stream", "classic"), nil, quietLog())
	must(t, err)
	defer srv.Close()
	say := func(world, nick, text string) {
		srv.Deliver(world, chat.Message{Network: "net", Channel: "#c", Nick: nick, Text: text})
	}
	stream, classic := srv.World("default").Game, srv.World("other").Game
	say("default", "ann", "!rpg")
	say("other", "bob", "!rpg")
	classic.Present("net", "ann", "", "#c")
	if _, ok := classic.HeroLevel("net|ann"); ok {
		t.Error("ann got a hero in a classic world without asking")
	}
	stream.Present("net", "bob", "", "#c")
	if _, ok := stream.HeroLevel("net|bob"); !ok {
		t.Error("bob plays in the classic world, and has to ask again in the stream one")
	}
}
