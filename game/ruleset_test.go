package game

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/presence"
)

func nickEvent(from, to string) event.Event {
	return event.Event{Kind: event.Nick, Network: "net", Nick: from, Text: to}
}

// ticksToLevel ticks until the hero reaches level, calling between before each
// tick, and returns how many ticks it took (or -1 after limit ticks).
func ticksToLevel(t *testing.T, m *Manager, key string, level int64, limit int, between func()) int {
	t.Helper()
	ctx := context.Background()
	for i := 1; i <= limit; i++ {
		between()
		m.Tick()
		if s, _ := m.store.HGetAll(ctx, sheetKey(key)); s["level"] >= level {
			return i
		}
	}
	return -1
}

// In a stream world a hero who chats every tick levels exactly as fast as a
// quiet hero in a classic world.
func TestStreamChatterLevelsOnSchedule(t *testing.T) {
	quiet, _, _ := newMgr()
	quiet.Handle(chanMsg("alice", "!rpg"))
	want := ticksToLevel(t, quiet, "net|alice", 3, 200, func() {})
	if want < 0 {
		t.Fatal("quiet classic hero never reached level 3")
	}

	m, r, _ := newMgr()
	m.SetRuleset(&Stream{})
	m.Handle(chanMsg("alice", "!rpg"))
	got := ticksToLevel(t, m, "net|alice", 3, 200, func() {
		m.Handle(chanMsg("alice", "pog what a play"))
	})
	if got != want {
		t.Fatalf("stream chatter reached level 3 in %d ticks; quiet classic hero took %d", got, want)
	}
	if r.has("quiet") {
		t.Fatalf("stream world sent a talk-penalty notice: %v", r.lines)
	}
}

func TestStreamChatIsFreeAndKeepsQuest(t *testing.T) {
	m, _, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")
	enrollOnline(m, "bob")
	m.startQuest(ctx)
	st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)

	m.Handle(chanMsg("alice", "hello chat"))
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != 1000 {
		t.Fatalf("stream chat changed ttl: %d; want 1000", s["ttl"])
	}
	if m.quest == nil {
		t.Fatal("chatting in a stream world must not ruin the quest")
	}
}

func TestStreamAbsenceIsFree(t *testing.T) {
	m, _, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")
	enrollOnline(m, "bob")
	m.startQuest(ctx)
	st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)

	m.Absent("net", "alice", "", presence.Part)
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != 1000 {
		t.Fatalf("stream part changed ttl: %d; want 1000", s["ttl"])
	}
	if m.quest == nil {
		t.Fatal("leaving a stream world must not ruin the quest")
	}
	if _, ok := m.onlinePlayer("net", "alice", ""); ok {
		t.Fatal("alice should still go offline")
	}
}

func TestStreamRenameIsFree(t *testing.T) {
	m, _, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")
	st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)
	m.OnNick(nickEvent("alice", "alice2"))
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != 1000 {
		t.Fatalf("stream rename changed ttl: %d; want 1000", s["ttl"])
	}
	if _, ok := m.onlinePlayer("net", "alice2", ""); !ok {
		t.Fatal("player should still follow to the new nick")
	}
}

func TestStreamChatBonusIsCappedPerHour(t *testing.T) {
	now := time.Unix(0, 0)
	m, _, st := newMgr()
	m.SetRuleset(&Stream{ChatBonus: 10, ChatBonusCap: 30, Now: func() time.Time { return now }})
	ctx := context.Background()
	enrollOnline(m, "alice")
	st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)

	for i := 0; i < 5; i++ {
		m.Handle(chanMsg("alice", "hype"))
	}
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != 970 {
		t.Fatalf("after 5 messages ttl = %d; want 970 (capped at 30s/hour)", s["ttl"])
	}
	now = now.Add(time.Hour)
	m.Handle(chanMsg("alice", "hype again"))
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != 960 {
		t.Fatalf("next hour ttl = %d; want 960", s["ttl"])
	}
}

func TestStreamRaidSpawnsScaledWorldBoss(t *testing.T) {
	ctx := context.Background()
	small, _, stSmall := newMgr()
	small.SetRuleset(&Stream{})
	enrollOnline(small, "alice")
	_ = stSmall.HSet(ctx, sheetKey("net|alice"), "level", 40) // strong enough that neither raid is the most they can take
	small.StreamEvent(StreamEvent{Kind: Raid, Network: "net", Channel: "#chan", Actor: "raider", Count: 1})

	big, r, stBig := newMgr()
	big.SetRuleset(&Stream{})
	enrollOnline(big, "alice")
	_ = stBig.HSet(ctx, sheetKey("net|alice"), "level", 40) // strong enough that neither raid is the most they can take
	big.StreamEvent(StreamEvent{Kind: Raid, Network: "net", Channel: "#chan", Actor: "raider", Count: 50})

	sb, _ := ReadWorldBoss(ctx, stSmall)
	bb, _ := ReadWorldBoss(ctx, stBig)
	if sb == nil || bb == nil {
		t.Fatalf("a raid should raise a world boss: small=%v big=%v", sb, bb)
	}
	if bb.MaxHP <= sb.MaxHP {
		t.Fatalf("a 50-viewer raid boss (%d HP) should outsize a 1-viewer one (%d HP)", bb.MaxHP, sb.MaxHP)
	}
	if !r.has("raider") {
		t.Fatalf("the raid announcement should credit the raider: %v", r.lines)
	}
}

func TestStreamSubGivesActorAnItem(t *testing.T) {
	m, _, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")
	enrollOnline(m, "bob")

	m.StreamEvent(StreamEvent{Kind: Sub, Network: "net", Channel: "#chan", Actor: "alice"})
	a, _ := st.HGetAll(ctx, sheetKey("net|alice"))
	b, _ := st.HGetAll(ctx, sheetKey("net|bob"))
	if itemSum(a) == 0 {
		t.Fatal("the subscriber should get an item")
	}
	if itemSum(b) != 0 {
		t.Fatal("only the subscriber gets the drop")
	}
}

func TestStreamAnonymousGiftGoesToAPresentHero(t *testing.T) {
	m, _, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")

	m.StreamEvent(StreamEvent{Kind: Gift, Network: "net", Channel: "#chan", Count: 1})
	if a, _ := st.HGetAll(ctx, sheetKey("net|alice")); itemSum(a) == 0 {
		t.Fatal("an anonymous gift should land on a present hero")
	}
}

func TestStreamCheerIsAGodsend(t *testing.T) {
	m, r, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")
	st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)

	m.StreamEvent(StreamEvent{Kind: Cheer, Network: "net", Channel: "#chan", Actor: "alice", Amount: 500})
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] >= 1000 {
		t.Fatalf("a cheer should pull alice closer to her level: ttl = %d", s["ttl"])
	}
	if !r.has("godsend") {
		t.Fatalf("expected a godsend announcement, got %v", r.lines)
	}
}

func TestStreamFollowDoesNothing(t *testing.T) {
	m, r, st := newMgr()
	m.SetRuleset(&Stream{})
	ctx := context.Background()
	enrollOnline(m, "alice")
	before := len(r.lines)

	m.StreamEvent(StreamEvent{Kind: Follow, Network: "net", Channel: "#chan", Actor: "alice"})
	if b, _ := ReadWorldBoss(ctx, st); b != nil {
		t.Fatal("a follow must not raise a boss")
	}
	if a, _ := st.HGetAll(ctx, sheetKey("net|alice")); itemSum(a) != 0 {
		t.Fatal("a follow must not drop loot")
	}
	if len(r.lines) != before {
		t.Fatalf("a follow should be silent: %v", r.lines[before:])
	}
}

func TestClassicIgnoresStreamEvents(t *testing.T) {
	m, _, st := newMgr() // classic is the default
	ctx := context.Background()
	enrollOnline(m, "alice")
	m.StreamEvent(StreamEvent{Kind: Raid, Network: "net", Channel: "#chan", Actor: "raider", Count: 50})
	m.StreamEvent(StreamEvent{Kind: Sub, Network: "net", Channel: "#chan", Actor: "alice"})
	if b, _ := ReadWorldBoss(ctx, st); b != nil {
		t.Fatal("classic must ignore a raid")
	}
	if a, _ := st.HGetAll(ctx, sheetKey("net|alice")); itemSum(a) != 0 {
		t.Fatal("classic must ignore a sub")
	}
}

func TestRulesetByName(t *testing.T) {
	for name, want := range map[string]string{"classic": "classic", "stream": "stream", "": "classic"} {
		r, err := RulesetByName(name)
		if err != nil || r.Name() != want {
			t.Errorf("RulesetByName(%q) = %v, %v; want %s", name, r, err, want)
		}
	}
	if _, err := RulesetByName("chaos"); err == nil || !strings.Contains(err.Error(), "chaos") {
		t.Errorf("unknown ruleset error = %v; want it to name the ruleset", err)
	}
}

// Classic tells people to hush. A stream world never does: chatting is free.
func TestJoinAndStatusLinesFitTheRuleset(t *testing.T) {
	for _, tc := range []struct {
		rules        Ruleset
		join, status string
	}{
		{Classic{}, "welcome to the grind, alice. you're level 0 — roll for stats and hush. (!rpg sheet)", " to the next. (stop talking, it hurts.)"},
		{&Stream{}, "welcome to the grind, alice! your hero fights and levels by itself while you're here. pick a class: !rpg class " + classNames()[0] + " (or " + strings.Join(classNames()[1:], ", ") + ").", " to the next. (keep chatting, it's free.)"},
	} {
		m, r, _ := newMgr()
		m.SetRuleset(tc.rules)
		m.Handle(chanMsg("alice", "!rpg"))
		if r.last() != tc.join {
			t.Errorf("%s: joining says %q; want %q", tc.rules.Name(), r.last(), tc.join)
		}
		m.Handle(chanMsg("alice", "!rpg"))
		if !strings.HasSuffix(r.last(), tc.status) {
			t.Errorf("%s: !rpg says %q; want it to end %q", tc.rules.Name(), r.last(), tc.status)
		}
	}
}

// Only classic ruins a quest over a word or a departure, so only classic says so.
func TestQuestLinesFitTheRuleset(t *testing.T) {
	ctx := context.Background()
	starts := map[string]func(*Manager){
		"time": func(m *Manager) { m.startTimeQuest(ctx, m.snapshot()) },
		"map":  func(m *Manager) { m.startMapQuest(ctx, m.snapshot()) },
		"hunt": func(m *Manager) { m.startHuntQuest(ctx, m.snapshot()) },
	}
	for _, tc := range []struct {
		rules          Ruleset
		kind           string
		launch, status string // how each line ends
	}{
		{Classic{}, "time", "they return in 1 hour — but only if every one of them stays put and SILENT.", "1 hour remaining — one peep or departure and it's ruined."},
		{Classic{}, "map", "]. one stray word or wandering step and the party is lost.", " (leg 1 of 2). one stray word or step and it's ruined."},
		{Classic{}, "hunt", "every monster any of them fells counts — but a stray word or departure still ends it.", "0 down, 1 hour left. one peep or departure and it's ruined."},
		{&Stream{}, "time", "they return in 1 hour — chat all you like, it won't hold them up.", "1 hour remaining — chatting won't hurt it."},
		{&Stream{}, "map", "]. chat all you like, it won't slow them down.", " (leg 1 of 2). chatting won't hurt it."},
		{&Stream{}, "hunt", "every monster any of them fells counts — and chatting is free.", "0 down, 1 hour left. chatting won't hurt it."},
	} {
		m, r, _ := newMgr()
		m.questDuration = time.Hour
		m.now = func() time.Time { return time.Unix(1000, 0) }
		m.SetRuleset(tc.rules)
		enrollOnline(m, "alice")
		enrollOnline(m, "bob")
		starts[tc.kind](m)
		if !strings.HasSuffix(r.last(), tc.launch) {
			t.Errorf("%s: a %s quest starts %q; want it to end %q", tc.rules.Name(), tc.kind, r.last(), tc.launch)
		}
		if got := m.questStatus(); !strings.HasSuffix(got, tc.status) {
			t.Errorf("%s: !rpg quest says %q; want it to end %q", tc.rules.Name(), got, tc.status)
		}
	}
}
