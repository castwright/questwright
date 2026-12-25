package game

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// paceWorld is a world with n heroes online, on a clock the test turns.
func paceWorld(n int, rules Ruleset) (m *Manager, run func(hours int)) {
	clock := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	m = New(store.NewMem(), &recorder{}, nil, 10*time.Second, time.Minute, 6*time.Hour, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.rules = rules
	m.now = func() time.Time { return clock }
	m.rng = rand.New(rand.NewSource(1))
	for i := range n {
		m.Handle(chanMsg(fmt.Sprintf("hero%d", i), "!rpg"))
	}
	return m, func(hours int) {
		for range hours * 360 {
			clock = clock.Add(10 * time.Second)
			m.Tick()
		}
	}
}

func middleLevel(m *Manager) int64 {
	var lv []int64
	for _, p := range m.snapshot() {
		sheet, _ := m.store.HGetAll(context.Background(), sheetKey(p.key))
		lv = append(lv, sheet["level"])
	}
	sort.Slice(lv, func(i, j int) bool { return lv[i] < lv[j] })
	return lv[len(lv)/2]
}

// A crowd levels like a hero alone, and nobody runs away with it.
func TestStreamPace(t *testing.T) {
	// One hero can have a very bad day, so alone is the middle of several.
	alone, run := paceWorld(1, &Stream{})
	run(12)
	solo := []int64{middleLevel(alone)}
	for range 6 {
		m, run := paceWorld(1, &Stream{})
		run(12)
		solo = append(solo, middleLevel(m))
	}
	slices.Sort(solo)
	crowd, runCrowd := paceWorld(12, &Stream{})
	runCrowd(12)
	a, c := solo[len(solo)/2], middleLevel(crowd)
	if a < 40 || c < a-3 || c > a+4 {
		t.Errorf("after 12 hours: %d alone (of %v), %d in a crowd; want both about 48", a, solo, c)
	}
	run(60)
	if got := middleLevel(alone); got < 58 || got > 68 {
		t.Errorf("alone after 72 hours = %d; want about 63", got)
	}
}

func TestRewardSpan(t *testing.T) {
	ctx := context.Background()
	const month = int64(30 * 24 * 3600)
	for _, c := range []struct {
		rules     Ruleset
		ttl, want int64
	}{
		{Classic{}, month, month / 10},
		{&Stream{}, month, streamSpan / 10},
		{&Stream{}, 600, 60}, // a short level pays what it always did
	} {
		m, _ := paceWorld(1, c.rules)
		key := m.snapshot()[0].key
		_ = m.store.HSet(ctx, sheetKey(key), "ttl", c.ttl)
		if got := m.pctOfTTL(ctx, key, 10, 10); got != c.want {
			t.Errorf("%s: 10%% with %ds left = %d; want %d", c.rules.Name(), c.ttl, got, c.want)
		}
	}
}

func TestOwnLuck(t *testing.T) {
	stream, _ := paceWorld(20, &Stream{})
	if got := len(stream.struck(1)); got != 20 {
		t.Errorf("stream: %d heroes struck at certain odds; want all 20", got)
	}
	classic, _ := paceWorld(20, Classic{})
	if got := len(classic.struck(1)); got != 1 {
		t.Errorf("classic: %d heroes struck at certain odds; want 1", got)
	}
}
