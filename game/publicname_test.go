package game

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// linkedWorld has one hero, twitch|77, played from Twitch as linda_tv and from
// YouTube as Linda Streams.
func linkedWorld() (*Manager, *recorder, store.Store, func(network, text string)) {
	m, r, st := newMgr()
	m.resolve = func(network, account, nick string) string {
		if account == "77" || account == "UClinda" {
			return "twitch|77"
		}
		return network + "|" + strings.ToLower(nick)
	}
	say := func(network, text string) {
		msg := chat.Message{Network: "tw", Channel: "#tw", Nick: "linda_tv", Account: "77", Text: text}
		if network == "yt" {
			msg = chat.Message{Network: "yt", Channel: "#yt", Nick: "Linda Streams", Account: "UClinda", Text: text}
		}
		m.Handle(msg)
	}
	return m, r, st, say
}

func TestLinkedHeroKeepsOneName(t *testing.T) {
	m, _, st, say := linkedWorld()
	ctx := context.Background()
	say("tw", "!rpg")
	say("yt", "!rpg")
	if got := HeroName(ctx, st, "twitch|77"); got != "linda_tv" {
		t.Errorf("after chatting on YouTube = %q; want linda_tv", got)
	}
	m.Present("tw", "linda_live", "77", "#tw") // the account that named it was renamed
	if got := HeroName(ctx, st, "twitch|77"); got != "linda_live" {
		t.Errorf("after a rename = %q; want linda_live", got)
	}
}

// A name chosen on the web isn't any chat account's to change.
func TestEnlistedNameStays(t *testing.T) {
	m, _, st, say := linkedWorld()
	m.Enlist("twitch|77", "tw", "Linda")
	say("yt", "!rpg")
	say("tw", "!rpg")
	if got := HeroName(context.Background(), st, "twitch|77"); got != "Linda" {
		t.Errorf("name = %q; want Linda", got)
	}
}

// Heroes from before names had owners: only the account the hero is keyed by,
// or one already using the name, may take it over.
func TestOldNamesFindAnOwner(t *testing.T) {
	m, _, st, say := linkedWorld()
	ctx := context.Background()
	say("tw", "!rpg")
	_ = st.Del(ctx, namedByKey("twitch|77"))
	say("yt", "!rpg")
	if got := HeroName(ctx, st, "twitch|77"); got != "linda_tv" {
		t.Errorf("another account took the name: %q", got)
	}
	m.Present("tw", "linda_live", "77", "#tw")
	if got := HeroName(ctx, st, "twitch|77"); got != "linda_live" {
		t.Errorf("the hero's own account couldn't rename it: %q", got)
	}
}

// The feed is public; chat is where they're known by that chat's name.
func TestFeedUsesThePublicName(t *testing.T) {
	m, r, st, say := linkedWorld()
	ctx := context.Background()
	say("tw", "!rpg")
	say("yt", "!rpg")
	p, _ := m.onlinePlayer("yt", "Linda Streams", "UClinda")
	m.godsend(ctx, p)
	if !strings.Contains(r.last(), "Linda Streams") {
		t.Errorf("YouTube chat heard %q", r.last())
	}
	for range 40 {
		m.findItem(ctx, p, 200)
		m.calamity(ctx, p)
		m.merchant(ctx, p)
	}
	m.awardFeat(ctx, p, 1<<0)
	m.applyPoison(ctx, p, 3)
	say("yt", "!rpg rebirth")
	_ = st.HSet(ctx, sheetKey(p.key), "level", 500)
	say("yt", "!rpg rebirth")
	m.Handle(chat.Message{Network: "yt", Channel: "#yt", Nick: "bob", Text: "!rpg"})
	say("yt", "!rpg duel bob")
	m.Handle(chat.Message{Network: "yt", Channel: "#yt", Nick: "bob", Text: "!rpg duel Linda_Streams"})
	events, _ := ReadFeed(ctx, st, feedCap)
	feed := fmt.Sprint(events)
	if strings.Contains(feed, "Linda Streams") || !strings.Contains(feed, "linda_tv") {
		t.Errorf("feed = %s", feed)
	}
	for _, want := range []string{"spar", "REBORN", "godsend", "found"} {
		if !strings.Contains(feed, want) {
			t.Errorf("nothing about %q in the feed, so it wasn't checked", want)
		}
	}
}

func TestQuestsAndRaidsUseThePublicName(t *testing.T) {
	m, r, st, say := linkedWorld()
	ctx := context.Background()
	say("tw", "!rpg")
	say("yt", "!rpg")
	m.Absent("tw", "linda_tv", "77", presence.Timeout) // only here through YouTube now
	for _, n := range []string{"al", "bo", "cy"} {
		m.Handle(chat.Message{Network: "yt", Channel: "#yt", Nick: n, Text: "!rpg"})
	}
	m.startTimeQuest(ctx, m.draftParty())
	q, _ := ReadQuest(ctx, st)
	if s := strings.Join(q.Members, ","); !strings.Contains(s, "linda_tv") || strings.Contains(s, "Linda Streams") {
		t.Errorf("party = %s", s)
	}
	m.questViolation(ctx, "twitch|77", "spoke up")
	if strings.Contains(r.last(), "Linda Streams") {
		t.Errorf("both names in one line: %q", r.last())
	}
	m.spawnWorldBoss(ctx, "yt", "#yt")
	m.worldBossTick(ctx)
	if m.boss == nil || m.boss.Players["twitch|77"] != "linda_tv" {
		t.Errorf("boss players = %+v", m.boss)
	}
}

func TestReadersHideKeys(t *testing.T) {
	_, _, st, say := linkedWorld()
	ctx := context.Background()
	say("tw", "!rpg")
	_ = st.HSet(ctx, sheetKey("twitch|77"), "mx", 3)
	_ = st.HSet(ctx, sheetKey("twitch|77"), "my", 3)
	id := HeroID(ctx, st, "twitch|77")
	if id == "" || strings.Contains(id, "77|") || id != HeroID(ctx, st, "twitch|77") {
		t.Fatalf("id = %q", id)
	}
	if key, ok := HeroByID(ctx, st, id); !ok || key != "twitch|77" {
		t.Errorf("HeroByID = %q, %v", key, ok)
	}
	for _, bad := range []string{"", "twitch|77", id[:8], id + "0"} {
		if key, ok := HeroByID(ctx, st, bad); ok {
			t.Errorf("HeroByID(%q) = %q", bad, key)
		}
	}
	board, _ := ReadLeaderboard(ctx, st, 5)
	hall, _ := ReadHall(ctx, st, 5)
	rank, _ := ReadRanking(ctx, st, "level", 5)
	world, _ := ReadWorld(ctx, st, 5)
	for name, v := range map[string]any{"board": board, "hall": hall, "ranking": rank, "world": world} {
		b, _ := json.Marshal(v)
		if s := string(b); strings.Contains(s, "twitch|77") || !strings.Contains(s, `"key":"`+id+`"`) {
			t.Errorf("%s = %s", name, s)
		}
	}
}

// The secret outlives the process, or every link would break on a restart.
func TestHeroIDsSurviveARestart(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	id := HeroID(ctx, st, "twitch|77")
	New(st, nil, nil, m.interval, m.baseTTL, 0, 0, m.log)
	if got := HeroID(ctx, st, "twitch|77"); got != id {
		t.Errorf("after a restart = %q; want %q", got, id)
	}
	_, _, other := newMgr()
	if HeroID(ctx, other, "twitch|77") == id {
		t.Error("two worlds give one hero the same ID")
	}
}
