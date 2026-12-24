package game

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/store"
)

// together holds up whoever reaches one point until a second caller does too, or
// for long enough that nobody else is coming.
type together struct {
	mu   sync.Mutex
	n    int
	both chan struct{}
}

func newTogether() *together { return &together{both: make(chan struct{})} }

func (g *together) wait() {
	g.mu.Lock()
	if g.n++; g.n == 2 {
		close(g.both)
	}
	g.mu.Unlock()
	select {
	case <-g.both:
	case <-time.After(50 * time.Millisecond):
	}
}

// gapStore stops at the gap between looking and paying.
type gapStore struct {
	store.Store
	paying  *together // before gold is taken off anybody
	reading *together // before slow's sheet is read
	slow    string

	stashRead *together // once ann's stash has been read
	drinking  *together // once whoever is drinking has been looked at
	sheetRead func()    // called once, after ann's sheet has next been read
	mu        sync.Mutex

	writing map[string]*together // before a sheet's field is written
}

func (s *gapStore) HSet(ctx context.Context, key, field string, v int64) error {
	if g := s.writing[field]; g != nil && isSheet(key) {
		g.wait()
	}
	return s.Store.HSet(ctx, key, field, v)
}

func (s *gapStore) GetStr(ctx context.Context, key string) (string, error) {
	v, err := s.Store.GetStr(ctx, key)
	if s.stashRead != nil && key == stashKey("net|ann") {
		s.stashRead.wait()
	}
	if s.drinking != nil && key == classKey("net|ann") {
		s.drinking.wait()
	}
	return v, err
}

func (s *gapStore) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	if s.paying != nil && field == "gold" && delta < 0 {
		s.paying.wait()
	}
	if g := s.writing[field]; g != nil && isSheet(key) {
		g.wait()
	}
	return s.Store.HIncr(ctx, key, field, delta)
}

func (s *gapStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if s.reading != nil && key == sheetKey(s.slow) {
		s.reading.wait()
	}
	sheet, err := s.Store.HGetAll(ctx, key)
	if key == sheetKey("net|ann") {
		s.mu.Lock()
		fn := s.sheetRead
		s.sheetRead = nil
		s.mu.Unlock()
		if fn != nil {
			fn()
		}
	}
	return sheet, err
}

type lockedRecorder struct {
	mu sync.Mutex
	r  recorder
}

func (l *lockedRecorder) Say(n, c, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.r.Say(n, c, text)
}

func (l *lockedRecorder) Action(n, c, text string) { l.Say(n, c, text) }

func atOnce(m *Manager, nickA, a, nickB, b string) {
	var wg sync.WaitGroup
	wg.Go(func() { m.Handle(chanMsg(nickA, a)) })
	wg.Go(func() { m.Handle(chanMsg(nickB, b)) })
	wg.Wait()
}

// Two linked chats drive one hero, so two of its commands can arrive at once.
func TestGoldIsOnlySpentOnce(t *testing.T) {
	ctx := context.Background()
	at := func(service string) (int64, int64) {
		for _, tn := range towns {
			if tn.Service == service {
				return int64(tn.X), int64(tn.Y)
			}
		}
		t.Fatal("no town has a " + service)
		return 0, 0
	}
	const lvl = 5
	for name, tc := range map[string]struct {
		town       string
		sheet      map[string]int64
		a, b       string
		gold, left int64
	}{
		"buy an item":        {town: "market", a: "buy weapon", b: "buy weapon", gold: 2 * shopPrice(lvl), left: shopPrice(lvl)},
		"buy two items":      {town: "market", a: "buy weapon", b: "buy shield", gold: shopPrice(lvl)},
		"buy a potion":       {town: "market", a: "buy potion", b: "buy potion", gold: potionPrice(lvl)},
		"buy a mount":        {town: "market", a: "buy mount", b: "buy mount", gold: 2 * mountPrice(lvl), left: mountPrice(lvl)},
		"enchant":            {town: "market", sheet: map[string]int64{itemField("weapon"): 1}, a: "enchant weapon", b: "enchant weapon", gold: enchantCost(1, 0)},
		"bless":              {town: "temple", a: "bless", b: "bless", gold: 2 * (25 + lvl*3), left: 25 + lvl*3},
		"revive":             {town: "temple", sheet: map[string]int64{"dmg": 1 << 20}, a: "revive", b: "revive", gold: 2 * (15 + lvl*4), left: 15 + lvl*4},
		"found a guild":      {a: "guild create one", b: "guild create two", gold: 2 * guildFoundCost, left: guildFoundCost},
		"pay into the vault": {sheet: map[string]int64{"guild": 1}, a: "guild deposit 100", b: "guild deposit 100", gold: 100},
		"give":               {a: "give zed 100", b: "give zed 100", gold: 100},
		"give and buy":       {town: "market", a: "give zed 48", b: "buy weapon", gold: shopPrice(lvl)},
	} {
		t.Run(name, func(t *testing.T) {
			gap := &gapStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld)}
			m, _, _ := newMgrOn(gap)
			out := &lockedRecorder{}
			m.out = out
			m.Handle(chanMsg("zed", "!rpg"))
			m.Handle(chanMsg("ann", "!rpg"))
			if tc.sheet["guild"] != 0 {
				m.book().Guilds["g"] = &guild{Name: "g", Founder: "net|ann", Members: []string{"net|ann"}}
			}
			sheet := map[string]int64{"level": lvl, "gold": tc.gold}
			if tc.town != "" {
				sheet["mx"], sheet["my"] = at(tc.town)
			}
			for f, v := range tc.sheet {
				sheet[f] = v
			}
			for f, v := range sheet {
				_ = gap.HSet(ctx, sheetKey("net|ann"), f, v)
			}
			gap.paying = newTogether()
			atOnce(m, "ann", "!rpg "+tc.a, "ann", "!rpg "+tc.b)
			after, _ := gap.HGetAll(ctx, sheetKey("net|ann"))
			if after["gold"] != tc.left {
				t.Errorf("%d gold left of %d; want %d\n%q", after["gold"], tc.gold, tc.left, out.r.lines)
			}
			if g := m.book().Guilds["g"]; g != nil && g.Vault != 100 {
				t.Errorf("the vault has %d", g.Vault)
			}
		})
	}
}

func TestOneGuildRaidIsPaidForOnce(t *testing.T) {
	gap := &gapStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld), slow: "net|cat"}
	m, _, _ := newMgrOn(gap)
	out := &lockedRecorder{}
	m.out = out
	for _, nick := range []string{"ann", "bob", "cat"} {
		m.Handle(chanMsg(nick, "!rpg"))
	}
	g := &guild{Name: "g", Founder: "net|ann", Members: []string{"net|ann", "net|bob", "net|cat"}, Vault: 2 * guildRaidCost}
	m.book().Guilds["g"] = g
	gap.reading = newTogether() // the champion is sized up by reading every member
	atOnce(m, "ann", "!rpg guild raid", "bob", "!rpg guild raid")
	if g.Vault != guildRaidCost || g.Raid == nil {
		t.Errorf("one raid, and the vault has %d; want %d\n%q", g.Vault, guildRaidCost, out.r.lines)
	}
}

// items is every item these heroes have, worn or stashed, by level.
func items(m *Manager, nicks ...string) []int64 {
	ctx := context.Background()
	var out []int64
	for _, nick := range nicks {
		sheet, _ := m.store.HGetAll(ctx, sheetKey("net|"+nick))
		for _, slot := range itemSlots {
			if lvl := sheet[itemField(slot)]; lvl > 0 {
				out = append(out, lvl)
			}
		}
		for _, it := range m.readStash(ctx, "net|"+nick) {
			out = append(out, it.Level)
		}
	}
	slices.Sort(out)
	return out
}

func spender(t *testing.T, sheet map[string]int64, stash ...stashItem) (*Manager, *gapStore, *lockedRecorder) {
	t.Helper()
	gap := &gapStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld)}
	m, _, _ := newMgrOn(gap)
	out := &lockedRecorder{}
	m.out = out
	for _, nick := range []string{"ann", "yan", "zed"} {
		m.Handle(chanMsg(nick, "!rpg"))
	}
	for f, v := range sheet {
		_ = gap.HSet(context.Background(), sheetKey("net|ann"), f, v)
	}
	m.writeStash(context.Background(), "net|ann", stash)
	return m, gap, out
}

func TestItemsArentCopiedOrLost(t *testing.T) {
	for name, cmds := range map[string][2]string{
		"give it to two":    {"give zed item 1", "give yan item 1"},
		"give and equip":    {"give zed item 1", "equip 1"},
		"stash and equip":   {"stash weapon", "equip 1"},
		"stash two":         {"stash weapon", "stash helm"},
		"stash and give":    {"stash weapon", "give zed item 1"},
		"equip two at once": {"equip 1", "equip 2"},
	} {
		t.Run(name, func(t *testing.T) {
			m, gap, out := spender(t, map[string]int64{itemField("weapon"): 3, itemField("helm"): 4},
				stashItem{Slot: "weapon", Level: 1}, stashItem{Slot: "helm", Level: 2})
			gap.stashRead = newTogether()
			atOnce(m, "ann", "!rpg "+cmds[0], "ann", "!rpg "+cmds[1])
			if got := items(m, "ann", "yan", "zed"); !slices.Equal(got, []int64{1, 2, 3, 4}) {
				t.Errorf("the items are now %v; want 1 to 4\n%q", got, out.r.lines[3:])
			}
		})
	}
}

func TestOnePotionIsOneDrink(t *testing.T) {
	m, gap, out := spender(t, map[string]int64{"pots": 1, "dmg": 5})
	gap.drinking = newTogether()
	atOnce(m, "ann", "!rpg quaff", "ann", "!rpg quaff")
	sheet, _ := gap.HGetAll(context.Background(), sheetKey("net|ann"))
	if sheet["pots"] != 0 {
		t.Errorf("%d potions left\n%q", sheet["pots"], out.r.lines[3:])
	}
}

// during runs do, and cmds as soon as do has read ann's sheet. If do has them
// wait for it to finish, they run after.
func during(m *Manager, gap *gapStore, do func(), cmds ...string) {
	done := make(chan struct{})
	gap.mu.Lock()
	gap.sheetRead = func() {
		go func() {
			defer close(done)
			for _, c := range cmds {
				m.Handle(chanMsg("ann", "!rpg "+c))
			}
		}()
		select {
		case <-done:
		case <-time.After(50 * time.Millisecond):
		}
	}
	gap.mu.Unlock()
	do()
	<-done
}

func market() (x, y int64) {
	for _, tn := range towns {
		if tn.Service == "market" {
			return int64(tn.X), int64(tn.Y)
		}
	}
	return 0, 0
}

// A tick hands out loot and spoils items. It can't undo what was bought
// meanwhile, or salvage what was stashed.
func TestATickLeavesPurchasesAlone(t *testing.T) {
	ctx := context.Background()
	ann := player{network: "net", nick: "ann", channel: "#chan", key: "net|ann"}
	x, y := market()
	var buyAll, stashAll []string
	worn := map[string]int64{"level": 50, "gold": 1 << 20, "mx": x, "my": y}
	for _, slot := range itemSlots {
		buyAll = append(buyAll, "buy "+slot)
		stashAll = append(stashAll, "stash "+slot)
		worn[itemField(slot)] = 1
	}
	bought := func(t *testing.T, m *Manager, out *lockedRecorder) {
		t.Helper()
		for _, lvl := range items(m, "ann") {
			if lvl != 51 {
				t.Errorf("a bought item is level %d; want 51\n%q", lvl, out.r.lines[3:])
			}
		}
	}
	t.Run("loot", func(t *testing.T) {
		m, gap, out := spender(t, worn)
		found := false
		during(m, gap, func() { found = m.findItem(ctx, ann, 9) }, buyAll...)
		if !found {
			t.Fatal("no loot, so nothing was tested")
		}
		bought(t, m, out)
	})
	t.Run("a calamity", func(t *testing.T) {
		for seed := range int64(20) {
			m, gap, out := spender(t, worn)
			for _, slot := range itemSlots {
				_ = gap.HSet(ctx, sheetKey("net|ann"), itemField(slot), 10)
			}
			m.rng.Seed(seed)
			during(m, gap, func() { m.calamity(ctx, ann) }, buyAll...)
			if out.r.has("luster") {
				bought(t, m, out)
				return
			}
		}
		t.Fatal("no item lost its luster, so nothing was tested")
	})
	t.Run("loot while stashing", func(t *testing.T) {
		m, gap, out := spender(t, worn)
		during(m, gap, func() { m.findItem(ctx, ann, 5000) }, stashAll...)
		old := 0
		for _, it := range m.readStash(ctx, "net|ann") {
			if it.Level == 1 {
				old++
			}
		}
		if sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann")); sheet["gold"] == worn["gold"] || old != len(itemSlots)-1 {
			t.Errorf("%d old items kept and %dg of salvage; want all but one kept\n%q", old, sheet["gold"]-worn["gold"], out.r.lines[3:])
		}
	})
}

// An admin's fine stops at zero, and what comes in meanwhile still counts.
func TestAFineDoesntTakeWhatComesIn(t *testing.T) {
	m, gap, _ := spender(t, map[string]int64{"gold": 10})
	m.SetAuthz(func(chat.Message) bool { return true })
	fined := &afterFine{gapStore: gap}
	m.store.(*heroStore).Store = fined
	m.Handle(chanMsg("ann", "!rpg gold ann -50"))
	if sheet, _ := gap.HGetAll(context.Background(), sheetKey("net|ann")); sheet["gold"] != 100 {
		t.Errorf("%dg; want the 100 that came in", sheet["gold"])
	}
}

// afterFine pays out 100 gold right after some is taken.
type afterFine struct{ *gapStore }

func (s *afterFine) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	n, err := s.gapStore.HIncr(ctx, key, field, delta)
	if field == "gold" && delta < 0 {
		_, _ = s.gapStore.HIncr(ctx, key, field, 100)
	}
	return n, err
}

// notWhileSpending fails the test when something is said with smu held. An
// adapter may take its time, and everyone else's purchases would wait for it.
type notWhileSpending struct {
	t *testing.T
	m *Manager
	n int
}

func (s *notWhileSpending) Say(_, _, text string) {
	s.n++
	if !s.m.smu.TryLock() {
		s.t.Errorf("said while spending: %q", text)
		return
	}
	s.m.smu.Unlock()
}

func (s *notWhileSpending) Action(n, c, text string) { s.Say(n, c, text) }

func TestNothingIsSaidWhileSpending(t *testing.T) {
	ctx := context.Background()
	x, y := market()
	rich := map[string]int64{"level": 50, "gold": 1 << 40, "mx": x, "my": y, itemField("weapon"): 1, "pots": 3, "dmg": 9}
	m, gap, _ := spender(t, rich, stashItem{Slot: "helm", Level: 2})
	out := &notWhileSpending{t: t, m: m}
	m.out = out
	m.SetAuthz(func(chat.Message) bool { return true })
	run := func(cmds ...string) {
		for _, c := range cmds {
			was := out.n
			m.Handle(chanMsg("ann", "!rpg "+c))
			if out.n == was {
				t.Errorf("%s said nothing", c)
			}
		}
	}
	run("shop", "buy weapon", "buy potion", "buy mount", "enchant weapon", "enchant weapon", "enchant weapon", "enchant weapon", "enchant weapon",
		"stash", "stash weapon", "stash weapon", "equip 1", "equip 99", "equip 1", "give zed 5", "give zed item 1", "give zed item 9",
		"quaff", "quaff", "guild create g", "guild deposit 5000", "guild raid", "guild raid", "gold ann -5", "rest", "rebirth", "rebirth", "setlevel ann 50")
	for _, tn := range towns {
		if tn.Service == "temple" {
			_ = gap.HSet(ctx, sheetKey("net|ann"), "mx", int64(tn.X))
			_ = gap.HSet(ctx, sheetKey("net|ann"), "my", int64(tn.Y))
		}
	}
	_ = gap.HSet(ctx, sheetKey("net|ann"), "dmg", 1<<20)
	run("bless", "revive", "revive")
	sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann"))
	if sheet["feats"]&(1<<4) == 0 {
		t.Error("nothing became legendary, so that wasn't tested")
	}
	ann := player{network: "net", nick: "ann", channel: "#chan", key: "net|ann"}
	for range 50 {
		m.findItem(ctx, ann, 5000)
		m.calamity(ctx, ann)
	}
}

// Everything that takes smu or gmu, next to a tick. Run with -race.
func TestSpendingNeverGetsStuck(t *testing.T) {
	x, y := market()
	m, _, _ := spender(t, map[string]int64{"level": 50, "gold": 1 << 40, "mx": x, "my": y, "pots": 1 << 20, "dmg": 9})
	m.SetAuthz(func(chat.Message) bool { return true })
	m.Handle(chanMsg("ann", "!rpg guild create g"))
	m.Handle(chanMsg("zed", "!rpg guild join g"))
	var wg sync.WaitGroup
	for _, cmds := range [][]string{
		{"buy weapon", "enchant weapon", "stash weapon", "equip 1", "give zed item 1"},
		{"guild deposit 2000", "guild raid", "guild perk might", "reset zed", "guild leave", "guild create g"},
		{"quaff", "buy potion", "give zed 10", "stash", "guild", "rebirth", "setlevel ann 50"},
	} {
		wg.Go(func() {
			for range 40 {
				for _, c := range cmds {
					m.Handle(chanMsg("ann", "!rpg "+c))
				}
			}
		})
	}
	wg.Go(func() {
		for range 40 {
			m.Tick()
			_ = m.Retire("net|yan")
		}
	})
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("stuck")
	}
}

func TestOneRebirthCountsOnce(t *testing.T) {
	ctx := context.Background()
	m, gap, out := spender(t, map[string]int64{"level": 55})
	_, _ = gap.ZIncr(ctx, boardKey(), "net|ann", 55)
	gap.writing = map[string]*together{"reb": newTogether()}
	atOnce(m, "ann", "!rpg rebirth", "ann", "!rpg rebirth")
	sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann"))
	score, _ := gap.ZScore(ctx, boardKey(), "net|ann")
	if sheet["reb"] != 1 || sheet["level"] != 0 || score != 0 {
		t.Errorf("reborn %d times, level %d, %d on the board; want once, 0 and 0\n%q", sheet["reb"], sheet["level"], score, out.r.lines[3:])
	}
}

// A tick levels a hero up while they're being reborn.
func TestRebirthMeetsALevelUp(t *testing.T) {
	ctx := context.Background()
	m, gap, out := spender(t, map[string]int64{"level": 55, "ttl": 1})
	_, _ = gap.ZIncr(ctx, boardKey(), "net|ann", 55)
	met := newTogether()
	gap.writing = map[string]*together{"level": met}
	var wg sync.WaitGroup
	wg.Go(m.Tick)
	wg.Go(func() { m.Handle(chanMsg("ann", "!rpg rebirth")) })
	wg.Wait()
	sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann"))
	score, _ := gap.ZScore(ctx, boardKey(), "net|ann")
	// The rest of the tick can take them from 0 to 1.
	if sheet["level"] > 1 || score != sheet["level"] || sheet["reb"] != 1 || sheet["ttl"] > 2*m.ttlForReb(1, 1) {
		t.Errorf("level %d, %d on the board, %ds to go; want a fresh start\n%q", sheet["level"], score, sheet["ttl"], out.r.lines[3:])
	}
}

func TestFeatsEarnedAtOnce(t *testing.T) {
	ctx := context.Background()
	ann := player{network: "net", nick: "ann", channel: "#chan", key: "net|ann"}
	for name, bits := range map[string][2]int64{"two": {1 << 0, 1 << 3}, "the same one": {1 << 0, 1 << 0}} {
		t.Run(name, func(t *testing.T) {
			m, gap, out := spender(t, nil)
			gap.writing = map[string]*together{"feats": newTogether()}
			was := len(out.r.lines)
			var wg sync.WaitGroup
			for _, bit := range bits {
				wg.Go(func() { m.awardFeat(ctx, ann, bit) })
			}
			wg.Wait()
			want := bits[0] | bits[1]
			sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann"))
			if said := len(out.r.lines) - was; sheet["feats"] != want || said != len(featList(want)) {
				t.Errorf("feats %b, want %b, announced %d times\n%q", sheet["feats"], want, said, out.r.lines[was:])
			}
		})
	}
}

// A tick levels a hero up once an admin's setlevel has looked at them.
func TestSetlevelMeetsALevelUp(t *testing.T) {
	ctx := context.Background()
	m, gap, out := spender(t, map[string]int64{"level": 55, "ttl": 1})
	_, _ = gap.ZIncr(ctx, boardKey(), "net|ann", 55)
	m.SetAuthz(func(chat.Message) bool { return true })
	levelled := make(chan struct{})
	gap.sheetRead = func() {
		go func() {
			defer close(levelled)
			m.advance(ctx, "net|ann", 1)
		}()
		select {
		case <-levelled:
		case <-time.After(50 * time.Millisecond):
		}
	}
	m.Handle(chanMsg("ann", "!rpg setlevel ann 10"))
	<-levelled
	sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann"))
	score, _ := gap.ZScore(ctx, boardKey(), "net|ann")
	if sheet["level"] != 10 || score != 10 {
		t.Errorf("level %d, %d on the board; want 10 and 10\n%q", sheet["level"], score, out.r.lines[3:])
	}
}

// Whatever a wiped hero was in the middle of, none of them is left.
func TestAWipeLeavesNothingBehind(t *testing.T) {
	ctx := context.Background()
	ann := player{network: "net", nick: "ann", channel: "#chan", key: "net|ann"}
	x, y := market()
	for _, wipe := range []string{"reset ann", "reset all yes"} {
		for _, doing := range []string{"buy mount", "enchant weapon", "stash weapon", "equip 1", "finding loot"} {
			t.Run(wipe+" during "+doing, func(t *testing.T) {
				m, gap, out := spender(t, map[string]int64{"level": 50, "gold": 1 << 30, "mx": x, "my": y, itemField("weapon"): 3, rarityField("weapon"): 2},
					stashItem{Slot: "helm", Level: 2}, stashItem{Slot: "boots", Level: 2})
				m.SetAuthz(func(chat.Message) bool { return true })
				was := len(out.r.lines)
				during(m, gap, func() {
					if doing == "finding loot" {
						m.findItem(ctx, ann, 5000)
						return
					}
					m.Handle(chanMsg("ann", "!rpg "+doing))
				}, wipe)
				if n := len(out.r.lines) - was; n < 2 {
					t.Fatalf("only %d lines, so nothing was tested\n%q", n, out.r.lines[was:])
				}
				left := map[string]string{}
				keys := []string{mountKey("net|ann"), stashKey("net|ann")}
				for _, slot := range itemSlots {
					keys = append(keys, nameKey("net|ann", slot))
				}
				for _, k := range keys {
					if v, _ := gap.Store.GetStr(ctx, k); v != "" {
						left[k] = v
					}
				}
				sheet, _ := gap.Store.HGetAll(ctx, sheetKey("net|ann"))
				finds, _ := gap.Store.HGetAll(ctx, collectionKey("net|ann"))
				if len(left)+len(sheet)+len(finds) > 0 {
					t.Errorf("left behind: %v %v %v\n%q", left, sheet, finds, out.r.lines[was:])
				}
			})
		}
	}
}

// Someone's wiped after give has found them.
func TestNothingIsGivenToAWipedHero(t *testing.T) {
	ctx := context.Background()
	m, gap, _ := spender(t, map[string]int64{"gold": 50}, stashItem{Slot: "helm", Level: 2})
	m.wipeChar(ctx, "net|zed")
	gold := m.giveGold(ctx, "ann", "net|ann", "net|zed", "zed", 50)
	item := m.giveItem(ctx, "ann", "net|ann", "net|zed", "zed", []string{"!rpg", "give", "zed", "item", "1"})
	if sheet, _ := gap.HGetAll(ctx, sheetKey("net|ann")); sheet["gold"] != 50 {
		t.Errorf("ann has %dg; want all 50 back\n%s", sheet["gold"], gold)
	}
	if mine, theirs := items(m, "ann"), items(m, "zed"); len(mine) != 1 || len(theirs) != 0 {
		t.Errorf("ann has %v and zed %v; want the item to stay ann's\n%s", mine, theirs, item)
	}
}

// The last member leaves while they're putting gold in the vault.
func TestADepositNeedsAGuild(t *testing.T) {
	m, gap, out := spender(t, map[string]int64{"gold": 5000})
	m.Handle(chanMsg("ann", "!rpg guild create g"))
	before, _ := gap.HGetAll(context.Background(), sheetKey("net|ann"))
	m.smu.Lock() // someone else is paying for something
	done := make(chan struct{})
	go func() { defer close(done); m.Handle(chanMsg("ann", "!rpg guild deposit 1000")) }()
	time.Sleep(50 * time.Millisecond)
	m.Handle(chanMsg("ann", "!rpg guild leave"))
	m.smu.Unlock()
	<-done
	after, _ := gap.HGetAll(context.Background(), sheetKey("net|ann"))
	if after["gold"] != before["gold"] || !strings.Contains(out.r.last(), "belongs to no guild") {
		t.Errorf("%dg, was %dg: %s", after["gold"], before["gold"], out.r.last())
	}
}

// A member leaves while they're calling a raid.
func TestARaidNeedsAMember(t *testing.T) {
	ctx := context.Background()
	m, gap, out := spender(t, map[string]int64{"gold": 5000})
	m.Handle(chanMsg("ann", "!rpg guild create g"))
	m.Handle(chanMsg("zed", "!rpg guild join g"))
	g := m.guildOf("net|ann")
	g.Vault = guildRaidCost
	out.r.lines = nil
	var said string
	during(m, gap, func() { said = m.callRaid(ctx, "net", "#chan", "ann", "net|ann") }, "guild leave")
	if g.Vault != guildRaidCost || g.Raid != nil {
		t.Errorf("someone who'd left spent the vault: %q %q", said, out.r.lines)
	}
}
