package game

import (
	"context"
	"math"
	"math/rand"
	"testing"
)

// wanderer puts a hero mid-map and returns a step function that reports where
// they've got to.
func wanderer(t *testing.T, rules Ruleset) func() (x, y int64) {
	t.Helper()
	m, _, st := newMgr()
	m.SetRuleset(rules)
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	for _, f := range []string{"mx", "my"} {
		if err := st.HSet(ctx, sheetKey("net|alice"), f, 250); err != nil {
			t.Fatal(err)
		}
	}
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	return func() (int64, int64) {
		m.moveOnMap(ctx, p, m.sheetNow(ctx, p.key))
		s, err := st.HGetAll(ctx, sheetKey("net|alice"))
		if err != nil {
			t.Fatal(err)
		}
		return s["mx"], s["my"]
	}
}

// In a stream world a wanderer keeps a heading: same pace, never off the map, and
// most steps go the way the last one did.
func TestStreamWanderersKeepAHeading(t *testing.T) {
	step := wanderer(t, &Stream{})
	const ticks = 3000
	x, y := int64(250), int64(250)
	var dx, dy float64
	var same, turns int
	minX, maxX := x, x
	for range ticks {
		nx, ny := step()
		if nx < 1 || ny < 1 || nx > worldSize || ny > worldSize {
			t.Fatalf("walked off the map to %d,%d", nx, ny)
		}
		ex, ey := float64(nx-x), float64(ny-y)
		if d := math.Hypot(ex, ey); d > roamStep+1 {
			t.Fatalf("moved %.1f in a tick, more than %d", d, roamStep)
		}
		if ex*dx+ey*dy > 0.95*math.Hypot(ex, ey)*math.Hypot(dx, dy) {
			same++
		} else {
			turns++
		}
		x, y, dx, dy = nx, ny, ex, ey
		minX, maxX = min(minX, x), max(maxX, x)
	}
	if same < ticks*3/4 {
		t.Errorf("kept going the same way on %d of %d ticks", same, ticks)
	}
	if turns < ticks/50 {
		t.Errorf("only turned %d times in %d ticks", turns, ticks)
	}
	if maxX-minX < worldSize/2 {
		t.Errorf("only saw x from %d to %d", minX, maxX)
	}
}

// Classic is frozen: two rolls a tick, and nothing extra on the sheet.
func TestClassicWanderersStillDrift(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	key := sheetKey("net|alice")
	_ = st.HSet(ctx, key, "mx", 250)
	_ = st.HSet(ctx, key, "my", 250)
	m.rng = rand.New(rand.NewSource(3))
	m.moveOnMap(ctx, player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}, m.sheetNow(ctx, "net|alice"))
	s, _ := st.HGetAll(ctx, key)
	dice := rand.New(rand.NewSource(3)) // the same rolls, in the same order
	x := int64(250 + dice.Intn(2*worldStep+1) - worldStep)
	y := int64(250 + dice.Intn(2*worldStep+1) - worldStep)
	if s["mx"] != x || s["my"] != y {
		t.Errorf("moved to %d,%d; want %d,%d", s["mx"], s["my"], x, y)
	}
	if m.roll(1000) != dice.Intn(1000) {
		t.Error("the step used some other number of rolls")
	}
	if _, ok := s["head"]; ok {
		t.Error("classic heroes don't keep a heading")
	}
}
