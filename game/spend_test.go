package game

import (
	"context"
	"sync"
	"testing"
	"time"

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
}

func (s *gapStore) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	if s.paying != nil && field == "gold" && delta < 0 {
		s.paying.wait()
	}
	return s.Store.HIncr(ctx, key, field, delta)
}

func (s *gapStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if s.reading != nil && key == sheetKey(s.slow) {
		s.reading.wait()
	}
	return s.Store.HGetAll(ctx, key)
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
