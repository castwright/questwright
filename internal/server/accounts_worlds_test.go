package server

import (
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// An adapter may be named after its platform, and a login may be all digits. That
// doesn't make it somebody's user ID.
func TestALoginIsntAPlatformID(t *testing.T) {
	for _, name := range []string{"tw", "twitch"} {
		cfg := networkConfig()
		cfg.Adapters[1].Name = name
		cfg.Worlds[0].Channels = append(cfg.Worlds[0].Channels, ChannelBinding{Network: name, Channel: "ann"})
		n, err := newNetwork(cfg, quietLog(), store.NewMem())
		must(t, err)
		w := n.World("default")
		say := func(nick, id, text string) {
			n.hub(name).Deliver(chat.Message{Channel: "ann", Nick: nick, Account: id, Text: text})
		}
		say("victim", "555", "!rpg")
		say("giver", "9", "!rpg")
		must(t, w.Store.HSet(t.Context(), "rpg:p:twitch|9", "gold", 100))
		must(t, w.Store.HSet(t.Context(), "rpg:p:twitch|555", "gold", 0))
		say("giver", "9", "!rpg status 555")
		say("giver", "9", "!rpg give 555 50") // a viewer whose login is 555, who doesn't play
		if said := n.tw.saidTo("ann"); strings.Contains(said, "victim is") || !strings.Contains(said, "555") {
			t.Errorf("adapter named %q: asked about 555, chat said %s", name, said)
		}
		sheet, _ := w.Store.HGetAll(t.Context(), "rpg:p:twitch|555")
		if sheet["gold"] != 0 {
			t.Errorf("adapter named %q: %d gold for \"555\" went to the hero whose user ID that is", name, sheet["gold"])
		}
		_ = n.Close()
	}
}

// A note to retire a hero may be older than the last thing its owner did.
func TestOldNoteSparesAHeroInUseAgain(t *testing.T) {
	const twitch, irc = "twitch|id-v", "net|id-v"
	ctx := t.Context()
	n := linkRig(t, store.NewMem(), 5)
	defer n.Close()
	m := n.World("default").accounts
	must(t, n.RemoveWorld(ctx, "ann"))
	p, err := m.PlanLink(ctx, irc, twitch)
	must(t, err)
	must(t, m.Link(ctx, p)) // the one in ann's world is to retire
	m.Handle(chat.Message{Network: "tw", Nick: "v", Account: "id-v", Private: true, Text: "!unlink"})
	must(t, n.World("default").Store.HSet(ctx, "rpg:p:"+twitch, "level", 50)) // they play on there for a while
	_, err = m.SignIn(ctx, twitch, "V")
	must(t, err)
	p, err = m.PlanLink(ctx, twitch, irc)
	must(t, err)
	if _, warned := p.Retire["ann"]; p.Survivor != twitch || warned {
		t.Fatalf("plan = %+v", p)
	}
	must(t, m.Link(ctx, p))
	must(t, n.AddWorld(ctx, slow("ann", tw("ann")...)))
	if !onBoard(t, n.World("ann"), twitch) {
		sheet, _ := n.World("ann").Store.HGetAll(ctx, "rpg:p:"+twitch)
		t.Errorf("the account's own hero was retired when the world came back: sheet %v", sheet)
	}
}

// Its heroes are still there, and so is the world once it's back in the file.
func TestLinkCountsAWorldTakenOutOfTheConfig(t *testing.T) {
	ctx := t.Context()
	st := store.NewMem()
	second := func(c *Config) {
		c.Worlds = append(c.Worlds, WorldConfig{ID: "second", Ruleset: "stream", Interval: Duration(time.Hour), Channels: []ChannelBinding{{Network: "tw", Channel: "ann"}}})
	}
	n, err := newNetwork(networkConfig(second), quietLog(), st)
	must(t, err)
	n.hub("tw").Deliver(line("ann", "v", "!rpg"))
	must(t, n.World("second").Store.HSet(ctx, "rpg:p:twitch|id-v", "level", 50))
	n.hub("net").Deliver(line("#home", "v", "!rpg"))
	must(t, n.World("default").Store.HSet(ctx, "rpg:p:net|id-v", "level", 10))
	n, err = newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	m := n.World("default").accounts
	_, err = m.SignIn(ctx, "net|id-v", "V")
	must(t, err)
	p, err := m.PlanLink(ctx, "net|id-v", "twitch|id-v")
	must(t, err)
	must(t, m.Link(ctx, p))
	n, err = newNetwork(networkConfig(second), quietLog(), st)
	must(t, err)
	w := n.World("second")
	key := w.accounts.Resolve("tw", "id-v", "v")
	if lvl, ok := w.Game.HeroLevel(key); !ok {
		t.Errorf("warned about %v; with the world back they play as %s with a hero=%v level %d, and the level 50 one is on the board: %v", p.Retire, key, ok, lvl, onBoard(t, w, "twitch|id-v"))
	}
}

func TestAdapterNameAndType(t *testing.T) {
	base := "store: memory\nworlds: [{id: a}]\nadapters:\n"
	for _, twice := range []string{"{name: one, type: irc, name: two}", "{name: one, type: irc, type: irc}"} {
		if _, err := Parse([]byte(base + "  - " + twice + "\n")); err == nil || !strings.Contains(err.Error(), "second") {
			t.Errorf("%s: err = %v", twice, err)
		}
	}
	cfg, err := Parse([]byte("http: {addr: &kind irc}\n" + base + "  - {name: one, type: *kind}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Adapters[0].Type; got != "irc" {
		t.Errorf("an aliased type is %q", got)
	}
}
