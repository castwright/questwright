package game

import (
	"context"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// streamWorld is a stream world with those heroes online, everyone an admin, on a
// clock the test turns. Safe to use from several goroutines.
func streamWorld(st store.Store, nicks ...string) (*Manager, *lockedRecorder, *time.Time) {
	clock := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	m, _, _ := newMgrOn(st)
	out := &lockedRecorder{}
	m.out, m.rules, m.interval = out, &Stream{}, 10*time.Second
	m.now = func() time.Time { return clock }
	m.SetAuthz(func(chat.Message) bool { return true })
	for _, n := range nicks {
		m.Handle(chanMsg(n, "!rpg"))
	}
	return m, out, &clock
}

// These two only mean something with -race, which CI uses.
func TestRaidArrivesMidTick(t *testing.T) {
	m, _, _ := streamWorld(store.NewMem(), "ann", "bob")
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 3000 {
			m.worldBossTick(t.Context())
		}
	})
	wg.Go(func() {
		for i := range 3000 {
			m.StreamEvent(StreamEvent{Kind: Raid, Network: "net", Channel: "#chan", Count: 5})
			m.saveBoss(t.Context())
			if i%10 == 0 {
				m.clearBoss(t.Context())
			}
		}
	})
	wg.Wait()
}

func TestLookingMidTick(t *testing.T) {
	m, _, _ := streamWorld(store.NewMem(), "ann", "bob")
	m.spawnWorldBoss(t.Context(), "net", "#chan")
	m.boss.HP = 1 << 40
	m.startHuntQuest(t.Context(), m.draftParty())
	m.quest.Target = 1 << 40
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 200 {
			m.Tick()
			m.questKillCredit(t.Context(), "net|ann")
		}
	})
	wg.Go(func() {
		for range 400 {
			m.Handle(chanMsg("ann", "!rpg info"))
			m.Handle(chanMsg("ann", "!rpg quest"))
		}
	})
	wg.Wait()
}

// onRead does something the moment a sheet is read, which a tick does without its locks.
type onRead struct {
	store.Store
	do func()
}

func (s *onRead) HGetAll(ctx context.Context, k string) (map[string]int64, error) {
	if do := s.do; do != nil {
		s.do = nil
		do()
	}
	return s.Store.HGetAll(ctx, k)
}

// A tick that's under way when the realm is wiped can't save its boss again.
func TestWipedBossStaysGone(t *testing.T) {
	st := &onRead{Store: store.NewMem()}
	m, out, _ := streamWorld(st, "ann", "bob")
	for _, hp := range []int64{1 << 40, 1} { // it'd live through the tick, or die of it
		m.spawnWorldBoss(t.Context(), "net", "#chan")
		m.boss.HP = hp
		st.do = func() { m.wipeAll(t.Context()) }
		m.worldBossTick(t.Context())
		if b, _ := ReadWorldBoss(t.Context(), st); b != nil || m.boss != nil {
			t.Errorf("the realm was wiped, but there's still a boss: stored %+v", b)
		}
		if s, _ := st.HGetAll(t.Context(), sheetKey("net|ann")); len(s) != 0 {
			t.Errorf("a wiped hero was paid for the boss: %v", s)
		}
		m.Handle(chanMsg("ann", "!rpg"))
	}
	if said := strings.Join(out.r.lines, "\n"); strings.Contains(said, "SLAIN") {
		t.Errorf("chat heard:\n%s", said)
	}
}

// Two raids at once raise one boss; the second doesn't replace it.
func TestOneBossAtATime(t *testing.T) {
	m, _, _ := streamWorld(store.NewMem(), "ann")
	if !m.spawnRaidBoss(t.Context(), "net", "#chan", 0, m.big) {
		t.Fatal("no boss rose")
	}
	first := m.boss
	if m.spawnRaidBoss(t.Context(), "net", "#chan", 0, m.big) || m.boss != first {
		t.Error("a second boss took the first one's place")
	}
}

// Nothing runs out while the game's paused.
func TestPauseStopsTheClocks(t *testing.T) {
	ctx := t.Context()
	m, out, clock := streamWorld(store.NewMem(), "ann", "bob")
	m.spawnWorldBoss(ctx, "net", "#chan")
	m.startHuntQuest(ctx, m.draftParty())
	m.weatherTick(ctx)
	m.wevent = &worldEvent{Kind: "harvest", Name: "x", Deadline: clock.Unix() + 60}
	g := &guild{Name: "g", Members: []string{"net|ann"}, Raid: &guildRaid{Name: "y", HP: 1 << 40, MaxHP: 1 << 40, Deadline: clock.Unix() + 60, Damage: map[string]int64{}, Names: map[string]string{}, LastPct: 100}}
	m.book().Guilds["g"] = g
	was := []int64{m.boss.Deadline, m.quest.Deadline, m.weather.Deadline, m.wevent.Deadline, g.Raid.Deadline}

	m.Handle(chanMsg("ann", "!rpg pause"))
	*clock = clock.Add(time.Hour)
	m.Handle(chanMsg("ann", "!rpg pause")) // asking twice doesn't start it over
	*clock = clock.Add(time.Hour)
	m.Handle(chanMsg("ann", "!rpg resume"))
	for i, d := range []int64{m.boss.Deadline, m.quest.Deadline, m.weather.Deadline, m.wevent.Deadline, g.Raid.Deadline} {
		if d != was[i]+7200 {
			t.Errorf("%s has %ds less than before the pause", []string{"boss", "quest", "weather", "event", "guild raid"}[i], was[i]+7200-d)
		}
	}
	var saved Manager
	saved.store = m.store
	if err := saved.loadBoss(ctx); err != nil || saved.boss == nil || saved.boss.Deadline != m.boss.Deadline {
		t.Errorf("a restart would forget the pause: %+v, %v", saved.boss, err)
	}
	m.Tick()
	if m.boss == nil || m.quest == nil || g.Raid == nil {
		t.Errorf("the first tick after a pause ended something:\n%q", out.r.lines)
	}
	at := m.boss.Deadline
	m.Handle(chanMsg("ann", "!rpg resume"))
	if m.boss.Deadline != at {
		t.Error("resuming a game that isn't paused moved its clocks")
	}
}

// You don't plunder a dungeon whose lord you ran from.
func TestFleeingTheLordClearsNothing(t *testing.T) {
	ctx := t.Context()
	m, out, _ := streamWorld(store.NewMem(), "ann")
	ann, ended := m.snapshot()[0], ""
	var room *Delve
	m.SetPublisher(func(e Event) {
		if e.Kind == EventFight {
			ended = e.Fight.Result
		}
		if e.Delve != nil {
			room = e.Delve
		}
	})
	for seed := range int64(3000) {
		m.rng = rand.New(rand.NewSource(seed))
		out.r.lines = nil
		for f, v := range map[string]int64{"level": 15, "dmg": 0, "feats": 0, "gold": 0, "dgn": 1, "dgt": 5, "con": 14, "dex": 12,
			itemField("tunic"): 15, rarityField("tunic"): 2, affixField("tunic"): 1 << 4} { // warded: it's a long fight
			_ = m.store.HSet(ctx, sheetKey(ann.key), f, v)
		}
		_ = m.store.SetStr(ctx, dungeonKey(ann.key), "the Gloomforge")
		m.dungeonTick(ctx, ann)
		if ended != FightFled {
			continue
		}
		s, _ := m.store.HGetAll(ctx, sheetKey(ann.key))
		if s["feats"] != 0 || s["gold"] != 0 || s["dgn"] != 0 {
			t.Errorf("ran from the lord with %dg, feats %d and %d rooms to go; want none of it", s["gold"], s["feats"], s["dgn"])
		}
		if said := strings.Join(out.r.lines, "\n"); !strings.Contains(said, "runs for daylight") || strings.Contains(said, "plunders") {
			t.Errorf("chat heard:\n%s", said)
		}
		if room == nil || room.End != DelveLost || room.Gold != 0 {
			t.Errorf("the page was told %+v", room)
		}
		return
	}
	t.Fatal("nobody ever ran")
}

func TestRaidAlwaysAnswers(t *testing.T) {
	m, out, _ := streamWorld(store.NewMem())
	m.Handle(chanMsg("streamer", "!rpg raid"))
	if len(out.r.lines) != 1 {
		t.Errorf("with nobody online, !rpg raid said %q; want one line", out.r.lines)
	}
}

func TestGuildNamesAreCountedInCharacters(t *testing.T) {
	m, out, _ := streamWorld(store.NewMem(), "ann")
	_ = m.store.HSet(t.Context(), sheetKey("net|ann"), "gold", 5000)
	m.Handle(chanMsg("ann", "!rpg guild create "+strings.Repeat("会", guildNameMax+1)))
	if m.guildOf("net|ann") != nil {
		t.Error("a name over the limit was let through")
	}
	m.Handle(chanMsg("ann", "!rpg guild create "+strings.Repeat("会", guildNameMax)))
	if m.guildOf("net|ann") == nil {
		t.Errorf("a name at the limit was refused: %q", out.r.last())
	}
}

func TestSetlevelKeepsTheRebirthBonus(t *testing.T) {
	m, _, _ := streamWorld(store.NewMem(), "ann")
	_ = m.store.HSet(t.Context(), sheetKey("net|ann"), "reb", 10)
	m.Handle(chanMsg("ann", "!rpg setlevel ann 20"))
	if s, _ := m.store.HGetAll(t.Context(), sheetKey("net|ann")); s["ttl"] != m.ttlForReb(20, 10) {
		t.Errorf("%ds to go; want %d", s["ttl"], m.ttlForReb(20, 10))
	}
}
