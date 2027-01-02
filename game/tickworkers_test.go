package game

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// lockedOut is a chat sink more than one hero's tick can say things to at once.
type lockedOut struct {
	mu    sync.Mutex
	lines int
}

func (o *lockedOut) Say(_, _, _ string)    { o.mu.Lock(); o.lines++; o.mu.Unlock() }
func (o *lockedOut) Action(_, _, _ string) { o.mu.Lock(); o.lines++; o.mu.Unlock() }

// slowStore answers every call after a pause, like Redis across a network.
type slowStore struct {
	store.Store
	wait time.Duration
	busy atomic.Int32 // calls in flight right now
	most atomic.Int32 // the most there ever were at once
}

func (s *slowStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	n := s.busy.Add(1)
	defer s.busy.Add(-1)
	for {
		old := s.most.Load()
		if n <= old || s.most.CompareAndSwap(old, n) {
			break
		}
	}
	time.Sleep(s.wait)
	return s.Store.HGetAll(ctx, key)
}

// bigWorld is a world with n heroes online who won't level for an hour.
func bigWorld(t *testing.T, st store.Store, n, workers int) *Manager {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(st, &lockedOut{}, nil, time.Second, time.Hour, time.Hour, time.Hour, log)
	m.rng = rand.New(rand.NewSource(1))
	m.tickWorkers = workers
	for i := range n {
		m.Handle(chanMsg(fmt.Sprintf("hero%03d", i), "!rpg"))
	}
	return m
}

// stepStore counts, per hero, the ticks that took a second off their time to level.
type stepStore struct {
	store.Store
	mu    sync.Mutex
	steps map[string]int
}

func (s *stepStore) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	if field == "ttl" && delta == -1 {
		s.mu.Lock()
		s.steps[key]++
		s.mu.Unlock()
	}
	return s.Store.HIncr(ctx, key, field, delta)
}

// A big roster is ticked several heroes at a time, and no hero is stepped twice
// in a tick or left out of one (#443). A hero who's downed skips a tick's step,
// one at a time too, so a few short is normal; a missing hero isn't.
func TestABigRosterTicksEveryHeroOnce(t *testing.T) {
	const n, ticks = 200, 5
	st := &stepStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld), steps: map[string]int{}}
	m := bigWorld(t, st, n, 16)
	for range ticks {
		m.Tick()
	}
	total := 0
	for i := range n {
		got := st.steps[sheetKey(fmt.Sprintf("net|hero%03d", i))]
		total += got
		if got == 0 || got > ticks {
			t.Errorf("hero%03d stepped %d times in %d ticks", i, got, ticks)
		}
	}
	if total < n*ticks*95/100 {
		t.Errorf("%d steps in all; want about %d", total, n*ticks)
	}
}

// With a store that takes a while to answer, a big tick waits on several heroes'
// calls at once instead of one after another.
func TestABigTickWaitsOnSeveralHeroesAtOnce(t *testing.T) {
	st := &slowStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld)}
	m := bigWorld(t, st, 64, 16)
	st.wait = time.Millisecond
	m.Tick()
	if got := st.most.Load(); got < 2 {
		t.Fatalf("at most %d sheet reads at once; want several", got)
	}
}

// A small roster stays one hero at a time, in order, so a seeded game replays.
func TestASmallRosterTicksInOrder(t *testing.T) {
	st := &slowStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld)}
	m := bigWorld(t, st, tickParallelFrom-1, 16)
	st.wait = time.Millisecond
	m.Tick()
	if got := st.most.Load(); got != 1 {
		t.Fatalf("%d sheet reads at once; want one at a time", got)
	}
}
