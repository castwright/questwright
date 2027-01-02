package game

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// calls counts what a Manager asks its store. Every one is a trip to Redis. A big
// tick asks for several heroes at once (#443), so it counts atomically.
type calls struct {
	store.Store
	n atomic.Int64
}

func (c *calls) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	c.n.Add(1)
	return c.Store.HGetAll(ctx, key)
}

func (c *calls) HSet(ctx context.Context, key, field string, v int64) error {
	c.n.Add(1)
	return c.Store.HSet(ctx, key, field, v)
}

func (c *calls) HIncr(ctx context.Context, key, field string, d int64) (int64, error) {
	c.n.Add(1)
	return c.Store.HIncr(ctx, key, field, d)
}

func (c *calls) GetStr(ctx context.Context, key string) (string, error) {
	c.n.Add(1)
	return c.Store.GetStr(ctx, key)
}

// A big world has to get through everyone before the next tick, and nearly all of
// that is waiting for the store.
func TestATickAsksTheStoreLittlePerHero(t *testing.T) {
	c := &calls{Store: store.NewMem()}
	m, _, _ := newMgrOn(c)
	m.SetRuleset(&Stream{})
	// One hero at a time, so the seeded dice fall the same every run. A few unlucky
	// rolls (a monster, a dungeon) can cost 20% more calls, which isn't what this pins.
	m.tickWorkers = 1
	m.interval, m.baseTTL = 10*time.Second, time.Hour
	const heroes, ticks = 200, 20
	for i := range heroes {
		enrollOnline(m, fmt.Sprintf("h%d", i))
	}
	m.Tick() // onto the map
	c.n.Store(0)
	for range ticks {
		m.Tick()
	}
	if per := float64(c.n.Load()) / heroes / ticks; per > 13 { // about 10 when this was written, and 21 before that
		t.Errorf("%.1f calls per hero per tick", per)
	}
}

// lateWipe wipes a hero when their sheet's been read, and before the answer's back.
type lateWipe struct {
	store.Store
	wipe func()
}

func (s *lateWipe) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	sheet, err := s.Store.HGetAll(ctx, key)
	if wipe := s.wipe; wipe != nil {
		s.wipe = nil
		wipe()
	}
	return sheet, err
}

// Knowing that a hero's there mustn't outlast the hero, even one who's wiped while
// they're being read.
func TestAWipedHeroIsNotRememberedAsThere(t *testing.T) {
	ctx := t.Context()
	const key = "net|alice"
	for _, midRead := range []bool{false, true} {
		base := store.NewMem()
		st := &lateWipe{Store: base}
		m, _, _ := newMgrOn(st)
		enrollOnline(m, "alice")
		if midRead {
			st.wipe = func() { m.wipeChar(ctx, key) }
		}
		if sheet, _ := m.store.HGetAll(ctx, sheetKey(key)); len(sheet) == 0 {
			t.Fatal("want her sheet as it was")
		}
		if !midRead {
			m.wipeChar(ctx, key)
		}
		if err := m.store.HSet(ctx, sheetKey(key), "gold", 5); err == nil {
			t.Errorf("mid-read %v: paid a hero who's gone", midRead)
		}
		if s, _ := base.HGetAll(ctx, sheetKey(key)); len(s) != 0 {
			t.Errorf("mid-read %v: sheet = %v; want none", midRead, s)
		}
	}
}
