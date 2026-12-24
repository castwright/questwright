package game

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// Whatever pays out or bites after a hero is wiped, it mustn't bring back a
// sheet, and with it a hero who never joined.
func TestNothingWritesASheetForAWipedHero(t *testing.T) {
	ctx := context.Background()
	const gone = "net|alice"
	for name, pay := range map[string]func(m *Manager){
		"quest completes": func(m *Manager) { m.completeQuest(ctx) },
		"quest is ruined": func(m *Manager) { m.questViolation(ctx, "net|bob", "spoke up") },
		"boss falls":      func(m *Manager) { m.boss.HP = 1; m.worldBossTick(ctx) },
		"guild raid falls": func(m *Manager) {
			m.rewardGuildRaid(ctx, &guild{Name: "Owls"}, &guildRaid{
				Name: "a wyrm", MaxHP: 100, Damage: map[string]int64{gone: 5}, Names: map[string]string{gone: "alice"},
			})
		},
		"event lands late": func(m *Manager) { m.handOfGod(ctx, player{network: "net", nick: "alice", key: gone}) },
	} {
		t.Run(name, func(t *testing.T) {
			m, r, st := newMgr()
			enrollOnline(m, "alice")
			enrollOnline(m, "bob")
			m.startTimeQuest(ctx, m.snapshot())
			m.spawnWorldBoss(ctx, "net", "#chan")
			m.worldBossTick(ctx) // both have struck it
			for _, k := range []string{gone, "net|bob"} {
				_ = st.HSet(ctx, sheetKey(k), "ttl", 1000)
			}
			m.wipeChar(ctx, gone)
			r.lines = nil

			pay(m)

			if sheet, _ := st.HGetAll(ctx, sheetKey(gone)); len(sheet) != 0 {
				t.Errorf("a wiped hero has a sheet again: %v", sheet)
			}
			for _, l := range r.lines {
				if strings.Contains(l, "alice earns a feat") {
					t.Errorf("a wiped hero earned a feat: %q", l)
				}
			}
		})
	}
}

// The heroes who are still here get what they always got.
func TestQuestStillPaysTheHeroesWhoAreLeft(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	enrollOnline(m, "alice")
	enrollOnline(m, "bob")
	m.startTimeQuest(ctx, m.snapshot())
	_ = st.HSet(ctx, sheetKey("net|bob"), "ttl", 1000)
	m.wipeChar(ctx, "net|alice")
	m.completeQuest(ctx)
	if s, _ := st.HGetAll(ctx, sheetKey("net|bob")); s["ttl"] < 750 || s["ttl"] > 800 {
		t.Errorf("bob's clock = %d; want 20-25%% off 1000", s["ttl"])
	}
}

// wipeMidTick wipes a hero as the tick takes time off their clock.
type wipeMidTick struct {
	store.Store
	wipe func()
}

func (s *wipeMidTick) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if wipe := s.wipe; wipe != nil && strings.HasPrefix(key, "rpg:p:") {
		s.wipe = nil
		wipe()
	}
	return s.Store.HGetAll(ctx, key)
}

// A hero wiped while the tick is under way doesn't level up out of nowhere.
func TestWipeDuringATickLeavesNoHero(t *testing.T) {
	base := store.NewMem()
	st := &wipeMidTick{Store: base}
	m, _, _ := newMgrOn(st)
	ctx := context.Background()
	enrollOnline(m, "alice")
	m.interval = time.Hour
	st.wipe = func() {
		_ = base.Del(ctx, sheetKey("net|alice"))
		_ = base.ZRem(ctx, boardKey(), "net|alice")
	}
	m.Tick()
	if s, _ := base.HGetAll(ctx, sheetKey("net|alice")); len(s) != 0 {
		t.Errorf("sheet = %v; want none", s)
	}
	if top, _ := base.ZTop(ctx, boardKey(), 10); len(top) != 0 {
		t.Errorf("board = %v; want nobody", top)
	}
}
