package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/internal/storetest"
	"github.com/castwright/questwright/store"
)

func TestScopedContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.Scoped(store.NewMem(), store.DefaultWorld) })
}

func TestScopedRedisKeysUnderWorldPrefix(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	base := store.NewRedis(mr.Addr(), "", "questwright:")
	defer base.Close()

	s := store.Scoped(base, "alpha")
	_, _ = s.Incr(context.Background(), "c", 1)
	_, _ = s.ZIncr(context.Background(), "z", "m", 1)
	_ = s.HSet(context.Background(), "h", "f", 1)
	_ = s.SetStr(context.Background(), "s", "v")
	_ = s.ListPush(context.Background(), "l", "v", 5)
	keys := mr.Keys()
	if len(keys) != 5 {
		t.Fatalf("keys = %v; want 5", keys)
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, "questwright:w:alpha:") {
			t.Errorf("key %q is outside the world prefix", k)
		}
	}
}

func TestScopedWorldsDontOverlap(t *testing.T) {
	ctx := context.Background()
	base := store.NewMem()
	a, b := store.Scoped(base, "alpha"), store.Scoped(base, "beta")

	_, _ = a.Incr(ctx, "c", 7)
	_, _ = a.ZIncr(ctx, "board", "alice", 3)
	_ = a.SetStr(ctx, "s", "x")
	_ = a.ListPush(ctx, "feed", "hi", 10)

	if v, _ := b.Get(ctx, "c"); v != 0 {
		t.Errorf("beta counter = %d; want 0", v)
	}
	if top, _ := b.ZTop(ctx, "board", 10); len(top) != 0 {
		t.Errorf("beta board = %v; want empty", top)
	}
	if v, _ := b.GetStr(ctx, "s"); v != "" {
		t.Errorf("beta string = %q; want empty", v)
	}
	if l, _ := b.ListRange(ctx, "feed", 10); len(l) != 0 {
		t.Errorf("beta feed = %v; want empty", l)
	}
	if v, _ := base.Get(ctx, "w:alpha:c"); v != 7 {
		t.Errorf("base w:alpha:c = %d; want 7", v)
	}
}

func TestScopedCloseLeavesBaseOpen(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	base := store.NewRedis(mr.Addr(), "", "")
	defer base.Close()

	if err := store.Scoped(base, "alpha").Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := base.Incr(context.Background(), "c", 1); err != nil {
		t.Fatalf("base closed by scoped Close: %v", err)
	}
}

func TestValidWorld(t *testing.T) {
	for _, id := range []string{"default", "a", "my-world-2", strings.Repeat("a", 32)} {
		if !store.ValidWorld(id) {
			t.Errorf("ValidWorld(%q) = false; want true", id)
		}
	}
	for _, id := range []string{"", "Default", "a:b", "a b", "w_1", strings.Repeat("a", 33)} {
		if store.ValidWorld(id) {
			t.Errorf("ValidWorld(%q) = true; want false", id)
		}
	}
}

func TestScopedPanicsOnInvalidWorld(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Scoped with an invalid ID should panic")
		}
	}()
	store.Scoped(store.NewMem(), "bad:id")
}
