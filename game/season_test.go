package game

import (
	"context"
	"strings"
	"testing"
	"time"
)

func onDay(m *Manager, day string) {
	t, err := time.Parse(time.DateTime, day)
	if err != nil {
		panic(err)
	}
	m.now = func() time.Time { return t }
}

func TestMidwinterGoesByTheCalendar(t *testing.T) {
	m, _, _ := newMgr()
	m.rules = &Stream{}
	for day, left := range map[string]int64{
		"2026-12-17 23:59:59": 0, "2026-12-18 00:00:00": 19 * 86400, "2026-12-31 12:00:00": 5*86400 + 43200,
		"2027-01-05 23:59:59": 1, "2027-01-06 00:00:00": 0, "2027-07-01 00:00:00": 0,
	} {
		onDay(m, day)
		if s := m.Season(); (s == nil) != (left == 0) || s != nil && s.Left != left {
			t.Errorf("%s: %+v, want %d seconds left", day, s, left)
		}
	}
	onDay(m, "2026-12-25 00:00:00")
	if !strings.Contains(m.info(), "Midwinter") {
		t.Errorf("!rpg info doesn't say: %q", m.info())
	}
	m.rules = Classic{}
	if s := m.Season(); s != nil {
		t.Errorf("classic has a season: %+v", s)
	}
}

// Snow is most of the sky in season, and it doesn't slow anyone down.
func TestMidwinterSnow(t *testing.T) {
	m, _, _ := newMgr()
	m.rules = &Stream{}
	snowed := func(day string) (n int) {
		onDay(m, day)
		for range 200 {
			m.weather = nil
			m.weatherTick(context.Background())
			if m.weatherAt("coast") == "snow" {
				n++
			}
		}
		return n
	}
	if n := snowed("2026-12-25 00:00:00"); n < 100 || n > 170 {
		t.Errorf("it snowed on the coast %d times in 200", n)
	}
	if n := snowed("2026-11-25 00:00:00"); n != 0 {
		t.Errorf("it snowed on the coast %d times in November", n)
	}
	m.weather = &weatherState{Biomes: map[string]string{"plains": "snow", "forest": "rain"}}
	if got := m.roadSlow("plains"); got != snowSlow {
		t.Errorf("November snow slows by %d", got)
	}
	onDay(m, "2026-12-25 00:00:00")
	if snow, rain := m.roadSlow("plains"), m.roadSlow("forest"); snow != 0 || rain != rainSlow {
		t.Errorf("midwinter: snow slows by %d, rain by %d", snow, rain)
	}
}

// The last sky of the holiday doesn't outlast it.
func TestMidwinterSnowGoesWithTheHoliday(t *testing.T) {
	m, _, _ := newMgr()
	m.rules = &Stream{}
	for range 50 {
		m.weather = nil
		onDay(m, "2027-01-05 23:59:00")
		m.weatherTick(context.Background())
		onDay(m, "2027-01-06 00:00:00")
		m.weatherTick(context.Background())
		if got := m.weatherAt("plains"); got == "snow" {
			t.Fatal("it's still snowing on the plains")
		}
	}
}

func TestMidwinterBoss(t *testing.T) {
	m, r, st := newMgr()
	m.rules = &Stream{}
	seen := func(day string) (n int) {
		onDay(m, day)
		for range 200 {
			if m.pickWorldBoss() == midwinterBoss {
				n++
			}
		}
		return n
	}
	if n := seen("2026-07-01 00:00:00"); n != 0 {
		t.Errorf("the snowman came %d times in July", n)
	}
	if n := seen("2026-12-25 00:00:00"); n < 60 || n > 140 {
		t.Errorf("the snowman came %d times in 200", n)
	}

	ctx := context.Background()
	for _, n := range []string{"ann", "bob"} {
		m.Handle(chanMsg(n, "!rpg"))
	}
	for _, slot := range itemSlots { // nothing under the tree beats what bob has
		_ = st.HSet(ctx, sheetKey("net|bob"), itemField(slot), 1000000)
	}
	fight := func(name string) (gold int64) {
		before, _ := st.HGetAll(ctx, sheetKey("net|bob"))
		m.spawnWorldBoss(ctx, "net", "#chan")
		m.boss.Name, m.boss.HP, m.boss.MaxHP = name, 1, 100
		m.worldBossTick(ctx)
		after, _ := st.HGetAll(ctx, sheetKey("net|bob"))
		return after["gold"] - before["gold"]
	}
	plain := fight(worldBosses[0])
	if r.has("Midwinter Champion") {
		t.Fatal("any boss earns the winter feat")
	}
	if !strings.Contains(m.featsStatus(chanMsg("ann", "!rpg feats"), []string{"!rpg", "feats"}), "/12)") {
		t.Error("the winter feat isn't there to earn in season")
	}
	onDay(m, "2027-07-01 00:00:00") // it can fall after the season's over
	if !strings.Contains(m.featsStatus(chanMsg("ann", "!rpg feats"), []string{"!rpg", "feats"}), "/11)") {
		t.Error("the winter feat is asked for out of season")
	}
	if got := fight(midwinterBoss); got != plain+50 {
		t.Errorf("the snowman left bob %dg, any other boss %dg; want a present of 50g", got, plain)
	}
	ann, _ := st.HGetAll(ctx, sheetKey("net|ann"))
	if itemSum(ann) == 0 && !r.has("ann unwraps") {
		t.Errorf("ann got nothing: %v", ann)
	}
	for _, n := range []string{"ann", "bob"} {
		if s, _ := st.HGetAll(ctx, sheetKey("net|"+n)); s["feats"]&midwinterFeat == 0 {
			t.Errorf("%s has no winter feat", n)
		}
	}
	if !r.has("a present for everyone") {
		t.Errorf("chat didn't hear about presents: %v", r.lines)
	}
}
