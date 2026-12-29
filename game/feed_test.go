package game

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestDramaRecordsToFeed(t *testing.T) {
	m, r, st := newMgr()
	ctx := context.Background()
	m.drama("net", "#chan", "✨ alice has attained level 5!")
	m.drama("net", "#chan", "⚔️ alice slew a goblin")

	// it still announces in-channel
	if !r.has("attained level 5") {
		t.Fatalf("drama should still Say in-channel, got %v", r.lines)
	}
	// and it persists to the feed, newest-first
	feed, err := ReadFeed(ctx, st, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(feed) != 2 {
		t.Fatalf("feed has %d entries; want 2", len(feed))
	}
	if !strings.Contains(feed[0].Text, "slew a goblin") {
		t.Fatalf("feed should be newest-first, got %q first", feed[0].Text)
	}
	if feed[0].Ts == 0 {
		t.Fatal("feed entries should carry a timestamp")
	}
}

func TestLevelUpHitsFeed(t *testing.T) {
	m, _, st := newMgr()
	m.Handle(chanMsg("alice", "!rpg")) // enroll, ttl=1
	m.Tick()                           // ttl→0→level up (a drama line)
	feed, _ := ReadFeed(context.Background(), st, 10)
	found := false
	for _, e := range feed {
		if strings.Contains(e.Text, "attained level") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a level-up should appear in the feed, got %+v", feed)
	}
}

// Your feed is your own news and everyone's, not other heroes'.
func TestReadHeroFeed(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	alice, bob := player{nick: "alice", key: "net|alice"}, player{nick: "bob", key: "net|bob"}
	m.drama("net", "#c", "✨ %s has attained level 5!", alice)
	m.drama("net", "#c", "⚔️ %s slew a goblin", bob)
	m.answer("net", "#c", "⚔️ %s and %s spar", bob, alice)
	m.big("net", "#c", "🎁 a supply drop for %s!", bob)
	m.drama("net", "#c", "🌙 the night passes")

	texts := func(key string, n int) (out []string) {
		t.Helper()
		got, err := ReadHeroFeed(ctx, st, HeroID(ctx, st, key), n)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range got {
			out = append(out, e.Text)
		}
		return out
	}
	want := []string{"🌙 the night passes", "🎁 a supply drop for bob!", "⚔️ bob and alice spar", "✨ alice has attained level 5!"}
	if got := texts(alice.key, 10); !slices.Equal(got, want) {
		t.Errorf("alice's feed = %q", got)
	}
	if got := texts(alice.key, 2); !slices.Equal(got, want[:2]) {
		t.Errorf("two lines of alice's feed = %q", got)
	}
	if got := texts("net|carol", 10); len(got) != 2 {
		t.Errorf("carol, who's done nothing, gets %q", got)
	}
	if feed, _ := ReadFeed(ctx, st, 10); len(feed) != 5 || strings.Contains(strings.Join(feed[3].Who, ""), "bob") {
		t.Errorf("the whole feed = %+v; want all 5, and no keys in it", feed)
	}
}

// With a crowd online, whatever happens to one hero is marked as theirs. What chat
// hears unprompted is everyone's, so that isn't.
func TestFeedSaysWhoseNewsItIs(t *testing.T) {
	m, run := paceWorld(6, &Stream{})
	m.SetAnnounce(AnnounceBig)
	chat := m.out.(*recorder)
	chat.lines = nil
	names := map[string]string{}
	for _, p := range m.snapshot() {
		names[p.nick] = HeroID(context.Background(), m.store, p.key)
	}
	theirs, shared := 0, 0
	m.SetPublisher(func(e Event) {
		if e.Kind != EventFeed || strings.HasPrefix(e.Text, "⭐") { // a raid's champion: everyone was there
			return
		}
		if len(chat.lines) > 0 && chat.lines[len(chat.lines)-1] == e.Text {
			if shared++; len(e.Who) != 0 {
				t.Errorf("%q is everyone's, but it's marked as %v's", e.Text, e.Who)
			}
			return
		}
		for nick, id := range names {
			if !strings.Contains(e.Text, nick) {
				continue
			}
			if theirs++; !slices.Contains(e.Who, id) {
				t.Errorf("%q isn't marked as %s's: %v", e.Text, nick, e.Who)
			}
		}
	})
	run(24)
	if theirs < 2000 || shared < 20 {
		t.Errorf("only %d lines about heroes and %d for everyone", theirs, shared)
	}
}
