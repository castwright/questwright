// Package storetest is the behavior every store.Store shares, as tests each
// backend runs against itself.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/castwright/questwright/store"
)

// Run checks what all backends agree on. open returns a store; the keys Run
// uses must be unused in it.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	for _, c := range []struct {
		name string
		test func(*testing.T, store.Store)
	}{
		{"Counters", counters},
		{"SortedSets", sortedSets},
		{"Hashes", hashes},
		{"Strings", strs},
		{"Lists", lists},
		{"Del", del},
		{"OddText", oddText},
		{"KeysAreExact", keysAreExact},
		{"Concurrent", concurrent},
	} {
		t.Run(c.name, func(t *testing.T) { c.test(t, open(t)) })
	}
}

// RunShared checks the finer points of the Redis store that a store on disk
// matches too. The in-memory store differs on every one of them (#84).
// skip names cases to leave out.
func RunShared(t *testing.T, open func(t *testing.T) store.Store, skip ...string) {
	for _, c := range []struct {
		name string
		test func(*testing.T, store.Store)
	}{
		{"TiesRankByMemberDescending", ties},
		{"NonPositiveCountsReadNothing", nonPositive},
		{"CountersAreStrings", countersAreStrings},
		{"OneTypePerKey", oneType},
		{"CounterOverflowIsAnError", counterOverflow},
		{"HashOverflowIsAnError", hashOverflow},
		{"ScoresAreDoubles", doubles},
		{"CancelledContext", cancelled},
	} {
		if slices.Contains(skip, c.name) {
			continue
		}
		t.Run(c.name, func(t *testing.T) { c.test(t, open(t)) })
	}
}

var ctx = context.Background()

// is returns a checker for calls that return a value and an error.
func is[T comparable](t *testing.T, what string, want T) func(T, error) {
	t.Helper()
	return func(got T, err error) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", what, got, err, want)
		}
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func board(t *testing.T, s store.Store, key string, n int) string {
	t.Helper()
	top, err := s.ZTop(ctx, key, n)
	ok(t, err)
	var parts []string
	for _, e := range top {
		parts = append(parts, fmt.Sprintf("%s=%d", e.Member, e.Score))
	}
	return strings.Join(parts, " ")
}

func counters(t *testing.T, s store.Store) {
	is(t, "Get missing", int64(0))(s.Get(ctx, "missing"))
	is(t, "Incr new", int64(3))(s.Incr(ctx, "c", 3))
	is(t, "Incr again", int64(5))(s.Incr(ctx, "c", 2))
	is(t, "Incr negative", int64(-1))(s.Incr(ctx, "c", -6))
	is(t, "Incr by zero", int64(-1))(s.Incr(ctx, "c", 0))
	is(t, "Get", int64(-1))(s.Get(ctx, "c"))
	is(t, "Incr to the maximum", int64(math.MaxInt64))(s.Incr(ctx, "big", math.MaxInt64))
	is(t, "Get the maximum", int64(math.MaxInt64))(s.Get(ctx, "big"))
}

func sortedSets(t *testing.T, s store.Store) {
	is(t, "ZScore in a missing set", int64(0))(s.ZScore(ctx, "board", "nobody"))
	if got := board(t, s, "board", 10); got != "" {
		t.Errorf("missing board = %q; want empty", got)
	}
	is(t, "ZIncr new", int64(1))(s.ZIncr(ctx, "board", "alice", 1))
	is(t, "ZIncr bob", int64(3))(s.ZIncr(ctx, "board", "bob", 3))
	is(t, "ZIncr down", int64(2))(s.ZIncr(ctx, "board", "bob", -1))
	is(t, "ZIncr carol", int64(10))(s.ZIncr(ctx, "board", "carol", 10))
	is(t, "ZIncr below zero", int64(-4))(s.ZIncr(ctx, "board", "dave", -4))
	is(t, "ZIncr by zero", int64(0))(s.ZIncr(ctx, "board", "erin", 0)) // joins at 0
	is(t, "ZScore", int64(2))(s.ZScore(ctx, "board", "bob"))
	is(t, "ZScore of a non-member", int64(0))(s.ZScore(ctx, "board", "nobody"))
	if got, want := board(t, s, "board", 100), "carol=10 bob=2 alice=1 erin=0 dave=-4"; got != want {
		t.Errorf("board = %q; want %q", got, want)
	}
	if got, want := board(t, s, "board", 2), "carol=10 bob=2"; got != want {
		t.Errorf("top 2 = %q; want %q", got, want)
	}
	ok(t, s.ZRem(ctx, "board", "bob"))
	ok(t, s.ZRem(ctx, "board", "bob")) // already gone
	ok(t, s.ZRem(ctx, "nowhere", "bob"))
	is(t, "ZScore after ZRem", int64(0))(s.ZScore(ctx, "board", "bob"))
	if got, want := board(t, s, "board", 100), "carol=10 alice=1 erin=0 dave=-4"; got != want {
		t.Errorf("board after ZRem = %q; want %q", got, want)
	}
}

func hashes(t *testing.T, s store.Store) {
	none, err := s.HGetAll(ctx, "player:none")
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("HGetAll missing = %#v, %v; want an empty map", none, err)
	}
	is(t, "HIncr new", int64(1))(s.HIncr(ctx, "player:x", "level", 1))
	ok(t, s.HSet(ctx, "player:x", "ttl", 600))
	is(t, "HIncr after HSet", int64(500))(s.HIncr(ctx, "player:x", "ttl", -100))
	ok(t, s.HSet(ctx, "player:x", "ttl", 7))
	ok(t, s.HSet(ctx, "player:x", "zero", 0)) // a zero field is still a field
	ok(t, s.HSet(ctx, "player:x", "min", math.MinInt64))
	ok(t, s.HSet(ctx, "player:y", "level", 9))
	got, err := s.HGetAll(ctx, "player:x")
	if want := map[string]int64{"level": 1, "ttl": 7, "zero": 0, "min": math.MinInt64}; err != nil || !maps.Equal(got, want) {
		t.Errorf("HGetAll = %v, %v; want %v", got, err, want)
	}
}

func strs(t *testing.T, s store.Store) {
	is(t, "GetStr missing", "")(s.GetStr(ctx, "id:none"))
	ok(t, s.SetStr(ctx, "id:x", "account-bob"))
	is(t, "GetStr", "account-bob")(s.GetStr(ctx, "id:x"))
	ok(t, s.SetStr(ctx, "id:x", "account-al"))
	is(t, "GetStr after a second SetStr", "account-al")(s.GetStr(ctx, "id:x"))
	ok(t, s.SetStr(ctx, "id:x", ""))
	is(t, "GetStr of an empty string", "")(s.GetStr(ctx, "id:x"))
}

func lists(t *testing.T, s store.Store) {
	want := func(key string, n int, want ...string) {
		t.Helper()
		got, err := s.ListRange(ctx, key, n)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ListRange(%s, %d) = %q, %v; want %q", key, n, got, err, want)
		}
	}
	want("feed", 10)
	for _, v := range []string{"a", "b", "c", "d"} {
		ok(t, s.ListPush(ctx, "feed", v, 3))
		ok(t, s.ListPush(ctx, "other", v, 2)) // interleaved: trims stay in their own list
	}
	want("feed", 10, "d", "c", "b")
	want("feed", 1, "d")
	want("other", 10, "d", "c")
	ok(t, s.ListPush(ctx, "feed", "d", 0)) // 0 doesn't trim, and duplicates stay
	want("feed", 10, "d", "d", "c", "b")
	ok(t, s.ListPush(ctx, "feed", "e", 2)) // a lower cap trims what was there
	want("feed", 10, "e", "d")
	ok(t, s.Del(ctx, "feed"))
	ok(t, s.ListPush(ctx, "feed", "again", 3))
	want("feed", 10, "again")
}

func del(t *testing.T, s store.Store) {
	_, err := s.Incr(ctx, "c", 1)
	ok(t, err)
	_, err = s.ZIncr(ctx, "z", "m", 1)
	ok(t, err)
	ok(t, s.HSet(ctx, "h", "f", 1))
	ok(t, s.SetStr(ctx, "s", "v"))
	ok(t, s.ListPush(ctx, "l", "v", 5))
	for _, k := range []string{"c", "z", "h", "s", "l", "never-was"} {
		ok(t, s.Del(ctx, k))
	}
	is(t, "Get after Del", int64(0))(s.Get(ctx, "c"))
	is(t, "ZScore after Del", int64(0))(s.ZScore(ctx, "z", "m"))
	is(t, "GetStr after Del", "")(s.GetStr(ctx, "s"))
	if h, err := s.HGetAll(ctx, "h"); err != nil || len(h) != 0 {
		t.Errorf("HGetAll after Del = %v, %v", h, err)
	}
	if l, err := s.ListRange(ctx, "l", 5); err != nil || len(l) != 0 {
		t.Errorf("ListRange after Del = %v, %v", l, err)
	}
	// A deleted key can come back as another type.
	is(t, "HIncr on a deleted counter", int64(1))(s.HIncr(ctx, "c", "f", 1))
}

// Names come from chat, so any bytes have to come back as they went in.
func oddText(t *testing.T, s store.Store) {
	for i, v := range []string{"", " ", "héllo 🐉", "a\x00b", "\xff\xfe", "it's \"quoted\"; DROP TABLE", "%_*?", "12", "1e3", "0x10"} {
		key := fmt.Sprintf("odd:%d:%s", i, v)
		ok(t, s.SetStr(ctx, key, v))
		is(t, "GetStr", v)(s.GetStr(ctx, key))
		is(t, "HIncr", int64(2))(s.HIncr(ctx, key+":h", v, 2))
		if h, err := s.HGetAll(ctx, key+":h"); err != nil || !maps.Equal(h, map[string]int64{v: 2}) {
			t.Errorf("HGetAll = %v, %v; want field %q", h, err, v)
		}
		is(t, "ZIncr", int64(3))(s.ZIncr(ctx, key+":z", v, 3))
		if got, want := board(t, s, key+":z", 5), v+"=3"; got != want {
			t.Errorf("board = %q; want %q", got, want)
		}
		ok(t, s.ListPush(ctx, key+":l", v, 5))
		if l, err := s.ListRange(ctx, key+":l", 5); err != nil || !slices.Equal(l, []string{v}) {
			t.Errorf("ListRange = %q, %v; want %q", l, err, v)
		}
	}
}

func keysAreExact(t *testing.T, s store.Store) {
	for i, k := range []string{"w:a:k", "w:A:k", "w:a:k ", "w:a:", "w:a", "w:a:k:1"} {
		is(t, "Incr "+k, int64(i+1))(s.Incr(ctx, k, int64(i+1)))
		is(t, "HIncr "+k, int64(i+1))(s.HIncr(ctx, "h", k, int64(i+1)))
	}
	ok(t, s.Del(ctx, "w:a:"))
	is(t, "Get after deleting its prefix", int64(1))(s.Get(ctx, "w:a:k"))
	is(t, "Get in the other case", int64(2))(s.Get(ctx, "w:A:k"))
}

// Several worlds tick at once while web requests read. No increment is lost
// and nothing errors.
func concurrent(t *testing.T, s store.Store) {
	const workers, rounds = 8, 60
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := range rounds {
				_, e1 := s.Incr(ctx, "c", 1)
				_, e2 := s.HIncr(ctx, "h", "f", 1)
				_, e3 := s.ZIncr(ctx, "z", "m", 1)
				e4 := s.ListPush(ctx, "l", "x", 10)
				e5 := s.SetStr(ctx, fmt.Sprintf("s%d", i%4), fmt.Sprint(w))
				e6 := s.Del(ctx, fmt.Sprintf("s%d", (i+1)%4))
				_, e7 := s.HGetAll(ctx, "h")
				_, e8 := s.ZTop(ctx, "z", 5)
				_, e9 := s.ListRange(ctx, "l", 5)
				if err := errors.Join(e1, e2, e3, e4, e5, e6, e7, e8, e9); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	is(t, "Get", int64(workers*rounds))(s.Get(ctx, "c"))
	is(t, "HIncr", int64(workers*rounds))(s.HIncr(ctx, "h", "f", 0))
	is(t, "ZScore", int64(workers*rounds))(s.ZScore(ctx, "z", "m"))
	if l, err := s.ListRange(ctx, "l", 100); err != nil || len(l) != 10 {
		t.Errorf("list = %d entries, %v; want 10", len(l), err)
	}
}

func ties(t *testing.T, s store.Store) {
	for _, m := range []string{"bob", "alice", "Zed", "émile", "carol"} {
		_, err := s.ZIncr(ctx, "board", m, 5)
		ok(t, err)
	}
	_, err := s.ZIncr(ctx, "board", "top", 6)
	ok(t, err)
	if got, want := board(t, s, "board", 10), "top=6 émile=5 carol=5 bob=5 alice=5 Zed=5"; got != want {
		t.Errorf("board = %q; want %q", got, want)
	}
}

func nonPositive(t *testing.T, s store.Store) {
	_, err := s.ZIncr(ctx, "z", "m", 1)
	ok(t, err)
	ok(t, s.ListPush(ctx, "l", "v", 5))
	for _, n := range []int{0, -1} {
		if top, err := s.ZTop(ctx, "z", n); err != nil || len(top) != 0 {
			t.Errorf("ZTop(%d) = %v, %v; want nothing", n, top, err)
		}
		if l, err := s.ListRange(ctx, "l", n); err != nil || len(l) != 0 {
			t.Errorf("ListRange(%d) = %v, %v; want nothing", n, l, err)
		}
	}
}

func countersAreStrings(t *testing.T, s store.Store) {
	_, err := s.Incr(ctx, "c", 41)
	ok(t, err)
	is(t, "GetStr of a counter", "41")(s.GetStr(ctx, "c"))
	ok(t, s.SetStr(ctx, "c", "99"))
	is(t, "Get of a string", int64(99))(s.Get(ctx, "c"))
	is(t, "Incr of a string", int64(100))(s.Incr(ctx, "c", 1))

	ok(t, s.SetStr(ctx, "c", "bob"))
	if v, err := s.Get(ctx, "c"); err == nil {
		t.Errorf("Get of a word = %d; want an error", v)
	}
	if v, err := s.Incr(ctx, "c", 1); err == nil {
		t.Errorf("Incr of a word = %d; want an error", v)
	}
	is(t, "GetStr after the failed Incr", "bob")(s.GetStr(ctx, "c"))
}

// Using a key as the wrong type fails and changes nothing, except SetStr,
// which replaces anything.
func oneType(t *testing.T, s store.Store) {
	fill := map[string]func(key string) error{
		"string": func(k string) error { return s.SetStr(ctx, k, "7") },
		"hash":   func(k string) error { return s.HSet(ctx, k, "f", 7) },
		"zset":   func(k string) error { _, err := s.ZIncr(ctx, k, "m", 7); return err },
		"list":   func(k string) error { return s.ListPush(ctx, k, "v", 5) },
	}
	ops := []struct {
		name, kind string
		do         func(key string) error
	}{
		{"Incr", "string", func(k string) error { _, err := s.Incr(ctx, k, 1); return err }},
		{"Get", "string", func(k string) error { _, err := s.Get(ctx, k); return err }},
		{"GetStr", "string", func(k string) error { _, err := s.GetStr(ctx, k); return err }},
		{"HIncr", "hash", func(k string) error { _, err := s.HIncr(ctx, k, "f", 1); return err }},
		{"HSet", "hash", func(k string) error { return s.HSet(ctx, k, "f", 1) }},
		{"HGetAll", "hash", func(k string) error { _, err := s.HGetAll(ctx, k); return err }},
		{"ZIncr", "zset", func(k string) error { _, err := s.ZIncr(ctx, k, "m", 1); return err }},
		{"ZScore", "zset", func(k string) error { _, err := s.ZScore(ctx, k, "m"); return err }},
		{"ZTop", "zset", func(k string) error { _, err := s.ZTop(ctx, k, 5); return err }},
		{"ZRem", "zset", func(k string) error { return s.ZRem(ctx, k, "m") }},
		{"ListPush", "list", func(k string) error { return s.ListPush(ctx, k, "v", 5) }},
		{"ListRange", "list", func(k string) error { _, err := s.ListRange(ctx, k, 5); return err }},
	}
	for kind, f := range fill {
		ok(t, f("k:"+kind))
		for _, op := range ops {
			if op.kind != kind && op.do("k:"+kind) == nil {
				t.Errorf("%s on a %s: no error", op.name, kind)
			}
		}
	}
	is(t, "the string", "7")(s.GetStr(ctx, "k:string"))
	is(t, "the hash", int64(7))(s.HIncr(ctx, "k:hash", "f", 0))
	is(t, "the zset", int64(7))(s.ZScore(ctx, "k:zset", "m"))
	if l, err := s.ListRange(ctx, "k:list", 5); err != nil || !slices.Equal(l, []string{"v"}) {
		t.Errorf("the list = %v, %v", l, err)
	}
	for kind := range fill {
		ok(t, s.SetStr(ctx, "k:"+kind, "new"))
		is(t, "SetStr over a "+kind, "new")(s.GetStr(ctx, "k:"+kind))
	}

	// A set with its last member gone is no longer a set.
	ok(t, fill["zset"]("k"))
	ok(t, s.ZRem(ctx, "k", "m"))
	ok(t, fill["hash"]("k"))
}

var overflows = []struct{ start, delta int64 }{
	{math.MaxInt64, 1}, {math.MinInt64, -1}, {math.MinInt64 + 5, -300},
}

func counterOverflow(t *testing.T, s store.Store) {
	for _, c := range overflows {
		key := fmt.Sprintf("o:%d:%d", c.start, c.delta)
		_, err := s.Incr(ctx, key, c.start)
		ok(t, err)
		if v, err := s.Incr(ctx, key, c.delta); err == nil {
			t.Errorf("Incr %d by %d = %d; want an error", c.start, c.delta, v)
		}
		is(t, "Get after overflow", c.start)(s.Get(ctx, key))
	}
}

func hashOverflow(t *testing.T, s store.Store) {
	for _, c := range overflows {
		key := fmt.Sprintf("o:%d:%d", c.start, c.delta)
		ok(t, s.HSet(ctx, key, "f", c.start))
		if v, err := s.HIncr(ctx, key, "f", c.delta); err == nil {
			t.Errorf("HIncr %d by %d = %d; want an error", c.start, c.delta, v)
		}
		is(t, "HIncr by 0 after overflow", c.start)(s.HIncr(ctx, key, "f", 0))
	}
}

// Scores are exact up to 2^53, and round past it.
func doubles(t *testing.T, s store.Store) {
	const limit = 1 << 53
	is(t, "ZIncr to 2^53", int64(limit))(s.ZIncr(ctx, "z", "m", limit))
	is(t, "ZIncr past 2^53", int64(limit))(s.ZIncr(ctx, "z", "m", 1))
}

func cancelled(t *testing.T, s store.Store) {
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Incr(dead, "c", 1); !errors.Is(err, context.Canceled) {
		t.Errorf("Incr = %v; want context.Canceled", err)
	}
	if _, err := s.HGetAll(dead, "h"); !errors.Is(err, context.Canceled) {
		t.Errorf("HGetAll = %v; want context.Canceled", err)
	}
	is(t, "Get", int64(0))(s.Get(ctx, "c"))
}
