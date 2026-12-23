package game

import (
	"context"
	"io"
	"log/slog"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// Two worlds on one backing store don't see each other: a hero who levels in
// world A leaves world B's leaderboard, feed and character sheet empty.
func TestWorldsAreIsolated(t *testing.T) {
	ctx := context.Background()
	base := store.NewMem()
	a, ra, stA := newMgrOn(store.Scoped(base, "alpha"))
	_, _, stB := newMgrOn(store.Scoped(base, "beta"))

	a.Handle(chanMsg("alice", "!rpg"))
	a.Tick()
	if !ra.has("attained level 1") {
		t.Fatalf("world alpha: expected a level-up, got %v", ra.lines)
	}
	if c, ok := ReadChar(ctx, stA, "net|alice"); !ok || c.Level != 1 {
		t.Fatalf("world alpha: alice = %+v, %v; want level 1", c, ok)
	}

	if board, _ := ReadLeaderboard(ctx, stB, 10); len(board) != 0 {
		t.Fatalf("world beta leaderboard = %+v; want empty", board)
	}
	if feed, _ := ReadFeed(ctx, stB, 10); len(feed) != 0 {
		t.Fatalf("world beta feed = %+v; want empty", feed)
	}
	if c, ok := ReadChar(ctx, stB, "net|alice"); ok {
		t.Fatalf("world beta has alice's sheet: %+v", c)
	}
}

// On Redis, game keys land under the world prefix and account keys stay
// global: one account, linked once, gets its own hero in each world.
func TestWorldKeyLayoutOnRedis(t *testing.T) {
	ctx := context.Background()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	base := store.NewRedis(mr.Addr(), "", "questwright:")
	defer base.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	accts := account.New(base, &recorder{}, log)
	world := func(id string) (*Manager, store.Store) {
		st := store.Scoped(base, id)
		m := New(st, &recorder{}, accts.Resolve, time.Second, time.Second, time.Hour, time.Hour, log)
		m.rng = rand.New(rand.NewSource(1))
		return m, st
	}
	alpha, stA := world("alpha")
	beta, stB := world("beta")

	accts.Handle(chat.Message{Network: "net", Channel: "bob", Nick: "bob", Private: true, Text: "!register bob hunter2"})
	alpha.Handle(chanMsg("bob", "!rpg"))
	alpha.Tick()
	beta.Handle(chanMsg("bob", "!rpg"))

	if c, ok := ReadChar(ctx, stA, "bob"); !ok || c.Level != 1 {
		t.Fatalf("alpha: bob = %+v, %v; want level 1", c, ok)
	}
	if c, ok := ReadChar(ctx, stB, "bob"); !ok || c.Level != 0 {
		t.Fatalf("beta: bob = %+v, %v; want a separate level 0 hero", c, ok)
	}

	var acctKeys int
	for _, k := range mr.Keys() {
		rest, ok := strings.CutPrefix(k, "questwright:")
		switch {
		case !ok:
			t.Errorf("key %q is outside the store prefix", k)
		case strings.HasPrefix(rest, "acct:"):
			acctKeys++
		case strings.HasPrefix(rest, "w:alpha:rpg:"), strings.HasPrefix(rest, "w:beta:rpg:"):
		case rest == "w:alpha:"+idSecretKey, rest == "w:beta:"+idSecretKey:
		default:
			t.Errorf("key %q is neither a world game key nor a global account key", k)
		}
	}
	if acctKeys == 0 {
		t.Error("expected global acct: keys")
	}
}
