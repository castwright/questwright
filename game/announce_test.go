package game

import (
	"context"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

func feedHas(t *testing.T, st store.Store, sub string) bool {
	t.Helper()
	feed, err := ReadFeed(context.Background(), st, feedCap)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range feed {
		if strings.Contains(e.Text, sub) {
			return true
		}
	}
	return false
}

func TestAnnounceByName(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rules Ruleset
		want  Announce
	}{
		{"", Classic{}, AnnounceAll},
		{"", &Stream{}, AnnounceBig},
		{"all", &Stream{}, AnnounceAll},
		{"BIG", Classic{}, AnnounceBig},
		{"none", &Stream{}, AnnounceNone},
	} {
		if got, err := AnnounceByName(tc.name, tc.rules); err != nil || got != tc.want {
			t.Errorf("AnnounceByName(%q, %s) = %v, %v; want %v", tc.name, tc.rules.Name(), got, err, tc.want)
		}
	}
	if _, err := AnnounceByName("loud", Classic{}); err == nil {
		t.Error(`"loud" should be an error`)
	}
}

// Every kind of line, at every level: who hears it in chat, and that the feed
// has whatever chat missed.
func TestAnnounceLevels(t *testing.T) {
	ctx := context.Background()
	alice := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	for name, tc := range map[string]struct {
		do     func(*Manager)
		line   string
		all    bool // heard at each level
		big    bool
		none   bool
		inFeed bool // in the feed even when chat heard it
	}{
		"godsend":     {func(m *Manager) { m.godsend(ctx, alice) }, "godsend!", true, false, false, true},
		"level up":    {func(m *Manager) { m.Tick() }, "attained level", true, false, false, true},
		"venom fades": {func(m *Manager) { m.aside("net", "#chan", "the venom in %s fades", alice) }, "the venom in alice", true, false, false, false},
		"quest": {func(m *Manager) {
			m.startTimeQuest(ctx, []player{alice})
			m.completeQuest(ctx)
		}, "the quest is complete", true, true, false, true},
		"world boss": {func(m *Manager) { m.spawnWorldBoss(ctx, "net", "#chan") }, "WORLD BOSS", true, true, false, true},
		"sub": {func(m *Manager) {
			m.streamLoot(ctx, alice, StreamEvent{Network: "net", Channel: "#chan"})
		}, "supply drop", true, true, false, true},
		"duel": {func(m *Manager) {
			m.Handle(chanMsg("bob", "!rpg"))
			m.Handle(chanMsg("bob", "!rpg duel alice"))
		}, "spar", true, true, true, true},
	} {
		for level, heard := range map[Announce]bool{AnnounceAll: tc.all, AnnounceBig: tc.big, AnnounceNone: tc.none} {
			m, r, st := newMgr()
			m.SetAnnounce(level)
			m.Handle(chanMsg("alice", "!rpg"))
			tc.do(m)
			if got := r.has(tc.line); got != heard {
				t.Errorf("%s at level %d: in chat = %v, want %v: %q", name, level, got, heard, r.lines)
			}
			if want := tc.inFeed || !heard; feedHas(t, st, tc.line) != want {
				t.Errorf("%s at level %d: in the feed = %v, want %v", name, level, !want, want)
			}
		}
	}
}

// What a sub gave has to be said where the sub happened, whichever way the loot
// went.
func TestSubLootIsToldInAQuietChat(t *testing.T) {
	m, r, _ := newMgr()
	m.SetAnnounce(AnnounceBig)
	m.Handle(chanMsg("alice", "!rpg"))
	alice := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	var found, pocketed bool
	for range 50 {
		r.lines = nil
		m.streamLoot(context.Background(), alice, StreamEvent{Network: "net", Channel: "#chan"})
		f, p := r.has("alice found"), r.has("pockets")
		if f == p {
			t.Fatalf("want either a find or gold, got %q", r.lines)
		}
		found, pocketed = found || f, pocketed || p
	}
	if !found || !pocketed {
		t.Fatalf("50 drops should show both: found %v, pocketed %v", found, pocketed)
	}
}

// Hours of play with nobody typing: nothing but the big moments.
func TestQuietChatStaysQuiet(t *testing.T) {
	m, r, st := newMgr()
	m.SetAnnounce(AnnounceNone)
	m.Handle(chanMsg("alice", "!rpg"))
	r.lines = nil
	for range 2000 {
		m.Tick()
	}
	if len(r.lines) > 0 {
		t.Fatalf("%d lines nobody asked for, starting %q", len(r.lines), r.lines[0])
	}
	if feed, _ := ReadFeed(context.Background(), st, feedCap); len(feed) != feedCap {
		t.Fatalf("the feed has %d lines, want it full", len(feed))
	}
}

func TestWelcomeLinksThePlayPage(t *testing.T) {
	const page = "https://game.example/w/default/"
	for _, level := range []Announce{AnnounceAll, AnnounceBig} {
		m, r, _ := newMgr()
		m.SetAnnounce(level)
		m.SetGuide(page + "#help")
		m.Handle(chanMsg("alice", "!rpg"))
		if got, want := strings.HasSuffix(r.last(), "→ "+page), level != AnnounceAll; got != want {
			t.Errorf("level %d: %q", level, r.last())
		}
	}
	m, r, _ := newMgr()
	m.SetAnnounce(AnnounceBig)
	m.Handle(chanMsg("alice", "!rpg"))
	if r.has("follow along") {
		t.Errorf("no page to link, got %q", r.last())
	}
}
