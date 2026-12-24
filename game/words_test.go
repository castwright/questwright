package game

import (
	"context"
	"testing"
)

func TestDurInWords(t *testing.T) {
	for secs, want := range map[int64]string{
		-5: "0 seconds", 0: "0 seconds", 1: "1 second", 59: "59 seconds", 60: "1 minute", 61: "1 minute 1 second",
		1800: "30 minutes", 3600: "1 hour", 3605: "1 hour", 3900: "1 hour 5 minutes", 90061: "1 day 1 hour", 183600: "2 days 3 hours",
	} {
		if got := dur(secs); got != want {
			t.Errorf("dur(%d) = %q, want %q", secs, got, want)
		}
	}
}

func TestSlayersByName(t *testing.T) {
	for want, names := range map[string][]string{
		"ann": {"ann"}, "ann and bob": {"ann", "bob"}, "ann, bob and cat": {"ann", "bob", "cat"}, "4 heroes": {"ann", "bob", "cat", "dan"},
	} {
		b := &worldBoss{Players: map[string]string{}, Damage: map[string]int64{}}
		for i, n := range names {
			b.Players["net|"+n], b.Damage["net|"+n] = n, int64(100-i)
		}
		if got := slayers(b); got != want {
			t.Errorf("slayers = %q, want %q", got, want)
		}
	}
}

// What the whole chat hears when a boss falls to one hero.
func TestSlainNamesTheHero(t *testing.T) {
	m, r, _ := newMgr()
	m.Handle(chanMsg("alice", "!rpg"))
	m.spawnWorldBoss(context.Background(), "net", "#chan")
	m.boss.HP = 1
	m.worldBossTick(context.Background())
	if !r.has("is SLAIN by alice! the spoils are shared") {
		t.Fatalf("got %v", r.lines)
	}
}
