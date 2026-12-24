package game

import (
	"context"
	"math"
	"slices"
)

// The world map: every player has a persistent position and wanders a step each
// tick while they're online (idlerpg.net's marquee "watch everyone roam" map).
// Positions are 1-based (mx/my fields on the sheet); 0 means "not placed yet", so
// a brand-new or pre-existing character gets dropped somewhere random on its first
// move. This is cosmetic — movement doesn't affect leveling.

const (
	worldSize = 500 // the realm is worldSize×worldSize
	worldStep = 14  // max distance a player drifts per tick
)

// town is a named landmark on the world map. Service is what you can do there:
// "inn" (rest to heal), "market" (buy gear), or "temple" (revive when downed).
// Terrain is the biome around it, which themes the monsters you meet nearby.
type town struct {
	Name    string
	X, Y    int
	Service string
	Terrain string
}

// townRadius is how close (world units) you must be to a town to use its service.
const townRadius = 25

// towns are fixed points of interest on the map.
var towns = []town{
	{"Idlecrest", 250, 250, "temple", "plains"},
	{"Lurk Harbor", 70, 410, "market", "coast"},
	{"Mount AFK", 420, 90, "inn", "mountain"},
	{"Quietford", 130, 150, "market", "forest"},
	{"The Lag Marsh", 360, 380, "temple", "swamp"},
	{"Tab-Away Tavern", 200, 60, "inn", "plains"},
}

// biomeOf returns the terrain a position sits in — the nearest town's biome.
func biomeOf(x, y int64) string {
	t, _ := nearestTown(x, y)
	return t.Terrain
}

// Biomes lists every terrain a hero can stand in.
func Biomes() []string {
	var out []string
	for _, t := range towns {
		if !slices.Contains(out, t.Terrain) {
			out = append(out, t.Terrain)
		}
	}
	return out
}

// moveOnMap advances an online player one step: toward their travel destination if
// they've set one (announcing arrival), otherwise a random drift. Places them on
// the map first if they've never been on it.
func (m *Manager) moveOnMap(ctx context.Context, p player) {
	sheet, err := m.store.HGetAll(ctx, sheetKey(p.key))
	if err != nil {
		return
	}
	x, y := sheet["mx"], sheet["my"]
	if x == 0 || y == 0 {
		_ = m.store.HSet(ctx, sheetKey(p.key), "mx", int64(m.roll(worldSize)+1))
		_ = m.store.HSet(ctx, sheetKey(p.key), "my", int64(m.roll(worldSize)+1))
		return
	}
	// Travelling to a town: walk toward it, announce on arrival. A mount speeds it.
	if dest := sheet["dest"]; dest > 0 && int(dest) <= len(towns) {
		t := towns[dest-1]
		step := worldStep
		if m.mountOf(ctx, p.key) != "" {
			step += mountBonus
		}
		step -= travelSlow(m.weatherAt(biomeOf(x, y))) // rain and snow slow the road
		if step < 2 {
			step = 2
		}
		nx, ny, reached := stepToward(int(x), int(y), t.X, t.Y, step)
		_ = m.store.HSet(ctx, sheetKey(p.key), "mx", int64(nx))
		_ = m.store.HSet(ctx, sheetKey(p.key), "my", int64(ny))
		if reached {
			_ = m.store.HSet(ctx, sheetKey(p.key), "dest", 0)
			m.aside(p.network, p.channel, "🏘 %s arrives at %s — the %s.", p, t.Name, t.Service)
		}
		return
	}
	// Otherwise wander.
	if m.rules.Roams() {
		m.roam(ctx, p.key, sheet)
		return
	}
	x = clampWorld(x + int64(m.roll(2*worldStep+1)-worldStep))
	y = clampWorld(y + int64(m.roll(2*worldStep+1)-worldStep))
	_ = m.store.HSet(ctx, sheetKey(p.key), "mx", x)
	_ = m.store.HSet(ctx, sheetKey(p.key), "my", y)
}

const (
	roamStep = 11 // how far a roaming hero walks per tick: what a random drift averages
	roamMin  = 6  // ticks they keep to one direction, at least
	roamMore = 12 // and at most this many less one on top
)

// roam walks a hero on in the direction they've picked, and picks another when
// they've had enough of it or reached the edge of the world. The sheet keeps both:
// "head" is a compass heading in degrees, "legs" the ticks left on it.
func (m *Manager) roam(ctx context.Context, key string, sheet map[string]int64) {
	head, legs := sheet["head"], sheet["legs"]
	if legs <= 0 {
		head, legs = int64(m.roll(360)), int64(roamMin+m.roll(roamMore))
		_ = m.store.HSet(ctx, sheetKey(key), "head", head)
	}
	sin, cos := math.Sincos(float64(head) * math.Pi / 180)
	x, y := sheet["mx"]+int64(math.Round(sin*roamStep)), sheet["my"]-int64(math.Round(cos*roamStep))
	legs--
	if x != clampWorld(x) || y != clampWorld(y) {
		legs = 0
	}
	_ = m.store.HSet(ctx, sheetKey(key), "legs", legs)
	_ = m.store.HSet(ctx, sheetKey(key), "mx", clampWorld(x))
	_ = m.store.HSet(ctx, sheetKey(key), "my", clampWorld(y))
}

func clampWorld(v int64) int64 {
	if v < 1 {
		return 1
	}
	if v > worldSize {
		return worldSize
	}
	return v
}
