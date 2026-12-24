package game

import (
	"context"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/store"
)

// Platform heroes are keyed by user ID; every board shows their nick instead.
func TestIDKeyedHeroesShowTheirNick(t *testing.T) {
	m, r, st := newMgr()
	m.resolve = func(network, account, nick string) string {
		if account != "" {
			return "twitch|" + account
		}
		return network + "|" + nick
	}
	ctx := context.Background()
	const key = "twitch|123456789"
	say := func(text string) string {
		m.Handle(chat.Message{Network: "tw", Channel: "#c", Nick: "bob", Account: "123456789", Text: text})
		return r.last()
	}
	say("!rpg")
	_ = st.HSet(ctx, sheetKey(key), "gold", 100000)
	say("!rpg guild create Owls")

	cv, _ := ReadChar(ctx, st, key)
	if cv.Name != "bob" || cv.Key != key {
		t.Errorf("ReadChar = %q (%s)", cv.Name, cv.Key)
	}
	if rows, _ := ReadRanking(ctx, st, "gold", 5); len(rows) != 1 || rows[0].Name != "bob" {
		t.Errorf("ranking = %+v", rows)
	}
	gs, _ := ReadGuilds(ctx, st)
	if len(gs) != 1 || gs[0].Founder != "bob" {
		t.Errorf("guilds = %+v", gs)
	}
	for _, cmd := range []string{"!rpg top", "!rpg top gold", "!rpg guild", "!rpg info"} {
		if got := say(cmd); !strings.Contains(got, "bob") || strings.Contains(got, "123456789") {
			t.Errorf("%s = %q", cmd, got)
		}
	}

	// A new platform name shows up the next time they're seen.
	m.Present("tw", "bobby", "123456789", "#c")
	if got := HeroName(ctx, st, key); got != "bobby" {
		t.Errorf("after a rename = %q", got)
	}
	// An IRC hero is its nick: renaming away doesn't relabel it.
	enrollOnline(m, "alice")
	m.OnNick(event.Event{Kind: event.Nick, Network: "net", Nick: "alice", Text: "alicia"})
	if got := HeroName(ctx, st, "net|alice"); got != "alice" {
		t.Errorf("IRC hero after a rename = %q; want alice", got)
	}
	m.wipeChar(ctx, key)
	if got := HeroName(ctx, st, key); got != "Hero" {
		t.Errorf("after a wipe = %q; want no trace of the user ID", got)
	}
}

func TestNamelessHeroesKeepTheirIDPrivate(t *testing.T) {
	for key, want := range map[string]string{
		"twitch|123456789":                 "Hero",
		"kick|42":                          "Hero",
		"discord|80351110224678912":        "Hero",
		"youtube|UCabcdefghijklmnopqrstuv": "Hero",
		"linda":                            "Hero", // a linked account
		"libera|alice":                     "alice",
	} {
		if got := HeroName(context.Background(), store.NewMem(), key); got != want {
			t.Errorf("HeroName(%q) = %q; want %q", key, got, want)
		}
	}
}
