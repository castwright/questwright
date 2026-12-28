package game

import (
	"context"
	"math"
	"testing"

	"github.com/castwright/questwright/store"
)

// A bonus smaller than a second a tick still adds up to what was promised.
func TestSmallBonusesArePaid(t *testing.T) {
	m, _ := paceWorld(1, &Stream{})
	const n = 20_000
	for _, c := range []struct {
		name           string
		fellows, guild int64
		want           float64
	}{
		{"alone", 100, 100, 10},
		{"two online", 105, 100, 10.5},
		{"two guildmates", 105, 103, 10.815},
		{"swiftness 4, alone", 100, 108, 10.8},
		{"four online", 115, 100, 11.5},
		{"a full house", 125, 125, 15.625},
	} {
		var sum int64
		for range n {
			sum += m.speedUp(10, c.fellows, c.guild)
		}
		if got := float64(sum) / n; math.Abs(got-c.want) > 0.03 {
			t.Errorf("%s: a 10s tick is worth %.3fs; want %v", c.name, got, c.want)
		}
	}

	m.guildOf("net|hero0") // makes the book
	m.gmu.Lock()
	m.book().Guilds["g"] = &guild{Name: "g", Members: []string{"net|hero0"}, Perks: map[string]int64{"fortune": 1}}
	m.gmu.Unlock()
	var gold int64
	for range n {
		gold += m.guildFortune("net|hero0", 4)
	}
	if got := float64(gold) / n; math.Abs(got-4.2) > 0.03 {
		t.Errorf("4g with fortune 1 pays %.3fg; want 4.2", got)
	}
}

// The tick gives each hero both bonuses.
func TestTickPaysForCompany(t *testing.T) {
	m, _ := paceWorld(2, &Stream{})
	key := sheetKey("net|hero0")
	_ = m.store.HSet(t.Context(), key, "dmg", 0)
	st := &idleSecs{Store: m.store, key: key}
	m.store = st
	_ = st.HSet(t.Context(), key, "ttl", 1<<40)
	for range 1500 {
		m.Tick()
	}
	if got := float64(st.secs) / float64(st.n); math.Abs(got-10.5) > 0.1 {
		t.Errorf("with two online a 10s tick takes off %.2fs; want 10.5", got)
	}
}

// Classic rounds down, as it always has.
func TestClassicBonusesRoundDown(t *testing.T) {
	m, _ := paceWorld(1, Classic{})
	for range 100 {
		if got := m.speedUp(10, 115, 103); got != 11 {
			t.Fatalf("speedUp = %d; want 11", got)
		}
	}
}

// idleSecs adds up what ticks take off a hero's time to level, and nothing bigger:
// fights and luck do that too.
type idleSecs struct {
	store.Store
	key     string
	n, secs int64
}

func (s *idleSecs) HIncr(ctx context.Context, key, field string, d int64) (int64, error) {
	if key == s.key && field == "ttl" && (d == -10 || d == -11) {
		s.n, s.secs = s.n+1, s.secs-d
	}
	return s.Store.HIncr(ctx, key, field, d)
}
