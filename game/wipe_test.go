package game

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// The keys of the heroes in playedWorld. Nothing but their own state, and the
// rosters that list them, holds these.
const (
	aliceKey = "hero-alice"
	otherKey = "hero-other"
	goneKey  = "hero-retired"
)

// worldState is every key that belongs to the world and not to a hero, so a
// wipe may leave it. A new per-hero key doesn't go here: eraseHero deletes it.
var worldState = map[string]bool{
	idSecretKey:        true, // hero IDs stay the same
	feedKey:            true,
	weatherKey():       true,
	eventKey():         true,
	realmBestiaryKey(): true,
}

// playedWorld is a world where alice has done everything that writes a key:
// two linked chats, a rename, gear, a guild. Another hero has worn the same
// nick, and a third was retired by a link.
func playedWorld(t *testing.T) (*Manager, *miniredis.Miniredis, store.Store) {
	t.Helper()
	ctx := context.Background()
	mr := miniredis.RunT(t)
	base := store.NewRedis(mr.Addr(), "", "")
	t.Cleanup(func() { _ = base.Close() })
	m, _, st := newMgrOn(store.Scoped(base, store.DefaultWorld))
	m.resolve = func(_, account, _ string) string { return "hero-" + account }
	m.SetSharedNicks(func(network string) bool { return network == "tw" })
	say := func(network, nick, account, text string) {
		m.Handle(chat.Message{Network: network, Channel: "#c", Nick: nick, Account: account, Text: text})
	}
	say("tw", "alice", "alice", "!rpg")
	say("tw", "alicia", "alice", "!rpg") // renamed
	say("irc", "Al", "alice", "!rpg")    // linked
	say("tw", "alice", "other", "!rpg")
	say("tw", "gone", "retired", "!rpg")

	for field, v := range map[string]int64{"gold": 1_000_000, "level": 60, "mx": 70, "my": 410} { // at a market
		_ = st.HSet(ctx, sheetKey(aliceKey), field, v)
	}
	for _, text := range []string{"class rogue", "race elf", "buy mount", "guild create Owls"} {
		say("tw", "alicia", "alice", "!rpg "+text)
	}
	m.Act(aliceKey, ActLook, "hair:bun")
	m.beenTo(ctx, player{key: aliceKey}, "somewhere")
	p := player{network: "tw", nick: "alicia", channel: "#c", key: aliceKey}
	until := func(what string, done func() bool, do func()) {
		t.Helper()
		for range 10_000 {
			if done() {
				return
			}
			do()
		}
		t.Fatalf("alice never got %s", what)
	}
	named := ""
	until("a named item", func() bool {
		for _, s := range itemSlots {
			if n, _ := st.GetStr(ctx, nameKey(aliceKey, s)); n != "" {
				named = s
				return true
			}
		}
		return false
	}, func() { m.findItem(ctx, p, 200) })
	say("tw", "alicia", "alice", "!rpg stash "+named)
	_ = st.SetStr(ctx, nameKey(aliceKey, named), "Relic") // and one still worn
	until("a pet", func() bool { _, ok := m.petOf(ctx, aliceKey); return ok }, func() { m.maybeTamePet(ctx, aliceKey) })
	until("a dungeon", func() bool { return m.inDungeon(ctx, aliceKey) }, func() { m.maybeDiscoverDungeon(ctx, p) })
	m.recordKill(ctx, aliceKey, bestiary[0].Name)

	m.Retire(goneKey)
	m.startTimeQuest(ctx, m.snapshot())
	m.spawnWorldBoss(ctx, "tw", "#c")
	m.saveBoss(ctx)
	m.saveWorldEvent(ctx, &worldEvent{Name: "Blood Moon"})
	m.saveWeather(ctx, &weatherState{})
	m.record("something happened")
	m.rules = &Stream{} // classic doesn't save a pause, or have parties
	m.partyDo(p, []string{"open"}, nil)
	m.pausedAt.Store(1)
	m.savePause(ctx)
	m.pausedAt.Store(0)
	m.rules = Classic{}
	return m, mr, st
}

// contents is everything in the store, by unprefixed key.
func contents(t *testing.T, mr *miniredis.Miniredis) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, k := range mr.Keys() {
		var v any
		var err error
		switch typ := mr.Type(k); typ {
		case "string":
			v, err = mr.Get(k)
		case "hash":
			h := map[string]string{}
			fields, ferr := mr.HKeys(k)
			for _, f := range fields {
				h[f] = mr.HGet(k, f)
			}
			v, err = h, ferr
		case "list":
			v, err = mr.List(k)
		case "zset":
			v, err = mr.SortedSet(k)
		default:
			t.Fatalf("%s is a %s: teach this test to read it", k, typ)
		}
		if err != nil {
			t.Fatal(err)
		}
		out[strings.TrimPrefix(k, store.WorldPrefix(store.DefaultWorld))] = fmt.Sprint(v)
	}
	return out
}

// Every kind of key in the source is in playedWorld, so the wipe tests see it.
func TestPlayedWorldHasEveryKey(t *testing.T) {
	_, mr, _ := playedWorld(t)
	have := contents(t, mr)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	literal := regexp.MustCompile(`"(rpg:[a-z]+)`)
	kinds := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range literal.FindAllStringSubmatch(string(src), -1) {
			kinds++
			found := false
			for k := range have {
				found = found || k == match[1] || strings.HasPrefix(k, match[1]+":")
			}
			if !found {
				t.Errorf("%s has a key %s that playedWorld never writes: add it there, and to eraseHero if it's a hero's", f, match[1])
			}
		}
	}
	if kinds < 20 {
		t.Fatalf("found only %d keys in the source; is the pattern still right?", kinds)
	}
}

func TestWipeAllLeavesNothingOfAnyHero(t *testing.T) {
	m, mr, _ := playedWorld(t)
	if n := m.wipeAll(context.Background()); n != 2 {
		t.Errorf("wiped %d characters; want the 2 in play", n)
	}
	for k, v := range contents(t, mr) {
		if !worldState[k] && !strings.HasPrefix(k, statKey("")) {
			t.Errorf("left behind: %s = %s", k, v)
		}
		if strings.Contains(v, "hero-") {
			t.Errorf("%s still names a hero: %s", k, v)
		}
	}
}

func TestWipeCharLeavesNothingOfThatHero(t *testing.T) {
	m, mr, _ := playedWorld(t)
	ctx := context.Background()
	m.clearBoss(ctx) // the quest and the boss belong to everyone in them
	m.quest = nil
	_ = m.store.Del(ctx, questKey())
	before := contents(t, mr)

	m.wipeChar(ctx, aliceKey)
	after := contents(t, mr)
	for k, v := range after {
		if strings.Contains(k+v, aliceKey) {
			t.Errorf("left behind: %s = %s", k, v)
		}
	}
	for k, v := range before {
		if strings.Contains(k, otherKey) && after[k] != v {
			t.Errorf("the other hero's %s went from %q to %q", k, v, after[k])
		}
	}
	if got := m.named(ctx, "tw", "alice"); len(got) != 1 || got[0] != otherKey {
		t.Errorf("alice now means %v; want the other hero who wears it", got)
	}
}

// Worlds from before a hero's nicks were listed still lose the ones in use.
func TestWipeFindsNicksFromBeforeTheyWereListed(t *testing.T) {
	m, mr, st := playedWorld(t)
	ctx := context.Background()
	_ = st.Del(ctx, nicksKey(aliceKey))
	m.wipeChar(ctx, aliceKey)
	after := contents(t, mr)
	for _, k := range []string{wearsKey("tw", aliceKey), wearsKey("irc", aliceKey)} {
		if v, ok := after[k]; ok {
			t.Errorf("left behind: %s = %s", k, v)
		}
	}
	for _, k := range []string{wornByKey("tw", "alicia"), wornByKey("irc", "Al")} {
		if strings.Contains(after[k], aliceKey) {
			t.Errorf("left behind: %s = %s", k, after[k])
		}
	}
}

// The realm's tally shares its key with a hero called "realm". Wiping that hero
// doesn't cost the realm its history.
func TestWipingAHeroCalledRealmKeepsTheRealmsKills(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	m.recordKill(ctx, "net|alice", bestiary[0].Name)
	m.wipeChar(ctx, "realm")
	if kills, _ := st.HGetAll(ctx, realmBestiaryKey()); kills[bestiary[0].Name] != 1 {
		t.Errorf("the realm's kills = %v", kills)
	}
}

// Whoever was here hears that they're gone, once each, and that the boards have
// changed. Pages showing them would go on doing so.
func TestWipeTellsThePages(t *testing.T) {
	m, _, _ := playedWorld(t)
	var got []string
	m.SetPublisher(func(e Event) {
		if e.Kind == EventOffline || e.Kind == EventLevel {
			got = append(got, fmt.Sprint(e.Kind, " ", e.Hero))
		}
	})
	was := m.Online()
	if len(was) < 2 {
		t.Fatalf("online = %v; want a few", was)
	}
	m.wipeAll(t.Context())
	for _, key := range was {
		if n := strings.Count(strings.Join(got, "\n")+"\n", fmt.Sprint(EventOffline, " ", key, "\n")); n != 1 {
			t.Errorf("%s went offline %d times in %q", key, n, got)
		}
	}
	if len(got) != len(was)+1 || !strings.HasPrefix(got[len(got)-1], fmt.Sprint(EventLevel)) {
		t.Errorf("told %q; want the boards last", got)
	}
}
