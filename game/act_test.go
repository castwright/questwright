package game

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// at is a new world with alice standing in a town of that kind.
func at(t *testing.T, service string, sheet map[string]int64) (*Manager, *recorder) {
	t.Helper()
	m, r, _ := newMgr()
	m.Handle(chanMsg("alice", "!rpg"))
	put := map[string]int64{"level": 9}
	for _, tn := range towns {
		if tn.Service == service {
			put["mx"], put["my"] = int64(tn.X), int64(tn.Y)
		}
	}
	if service == "" {
		put["mx"], put["my"] = 1, 1
	}
	for f, v := range sheet {
		put[f] = v
	}
	for f, v := range put {
		if err := m.store.HSet(context.Background(), sheetKey("net|alice"), f, v); err != nil {
			t.Fatal(err)
		}
	}
	return m, r
}

// What's on offer has to be true: every offer works, unless it says it won't.
func TestOffersAreTrue(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	seen := map[string]bool{}
	for _, service := range []string{"", "inn", "market", "temple"} {
		for _, sheet := range []map[string]int64{
			{"gold": 0},
			{"gold": 9000, "pots": 1},
			{"gold": 9000, "dmg": 5, "pots": 1},
			{"gold": 9000, "poison": 3, "pots": 1},
			{"gold": 9000, "dmg": 9999, "bless": 2},
			{"level": rebirthLevel},
			{"gold": 900, itemField("ring"): 3, itemField("boots"): 50, itemField("helm"): 8, rarityField("helm"): 4, itemField("charm"): 9, rarityField("charm"): 2},
		} {
			first, _ := at(t, service, sheet)
			for _, o := range ReadOffers(ctx, first.store, key, ReadStash(ctx, first.store, key)) {
				m, r := at(t, service, sheet) // each from the same start
				before, chat := itemsAnd(m, key), len(r.lines)
				said, ok := m.Act(key, o.Do, o.What)
				if !ok || said == "" {
					t.Fatalf("%+v isn't something to do", o)
				}
				after := itemsAnd(m, key)
				if did := before != after; did != (o.No == "") {
					t.Errorf("%s with %v: offered %+v, and it said %q", service, sheet, o, said)
				}
				s, _ := m.store.HGetAll(ctx, sheetKey(key))
				if paid := sheet["gold"] - s["gold"]; o.No == "" && paid != o.Price {
					t.Errorf("%+v cost %d", o, paid)
				}
				for _, l := range r.lines[chat:] {
					if !strings.Contains(l, "earns a feat") {
						t.Errorf("%+v said %q in chat", o, l)
					}
				}
				seen[o.Do] = true
			}
		}
	}
	for _, do := range []string{ActQuaff, ActRest, ActBuy, ActEnchant, ActBless, ActRevive, ActStash, ActRebirth} {
		if !seen[do] {
			t.Errorf("%s was never on offer", do)
		}
	}
}

// itemsAnd is everything about a hero an offer could change, to compare.
func itemsAnd(m *Manager, key string) string {
	c, _ := ReadChar(context.Background(), m.store, key)
	var b strings.Builder
	for _, i := range c.Items {
		b.WriteString(i.Slot + i.Rarity + dur(i.Level))
	}
	for _, i := range ReadStash(context.Background(), m.store, key) {
		b.WriteString("stashed" + i.Slot + i.Rarity + dur(i.Level))
	}
	return b.String() + dur(c.Rebirths) + dur(c.HP) + dur(c.Gold) + dur(c.Draughts) + c.Mount + strings.Repeat("p", boolInt(c.Poisoned)) + strings.Repeat("b", boolInt(c.Blessed))
}

// Who your hero is can be chosen from the page, in the words of the lists it's given.
func TestActChoices(t *testing.T) {
	const key = "net|alice"
	m, r := at(t, "", nil)
	n := len(r.lines)
	look := func() CharView { c, _ := ReadChar(context.Background(), m.store, key); return c }
	for _, c := range Classes() {
		if said, ok := m.Act(key, ActClass, c.Name); !ok || look().Class != c.Name {
			t.Errorf("class %s said %q", c.Name, said)
		}
	}
	for _, a := range Alignments() {
		if said, ok := m.Act(key, ActAlign, a); !ok || look().Align != a {
			t.Errorf("align %s said %q, and they're %s", a, said, look().Align)
		}
	}
	if said, _ := m.Act(key, ActRace, "elf"); look().Race != "elf" {
		t.Errorf("race said %q", said)
	}
	if said, _ := m.Act(key, ActRace, "dwarf"); look().Race != "elf" || !strings.Contains(said, "already set") {
		t.Errorf("born twice: %q", said)
	}
	before := look()
	for _, do := range []string{ActClass, ActRace, ActAlign, ActStash, ActEquip, ActRebirth} {
		for _, what := range []string{"", "nonsense"} {
			if said, ok := m.Act(key, do, what); !ok || said == "" {
				t.Errorf("%s %q said %q", do, what, said)
			}
			if said, _ := m.Act("net|nobody", do, what); said == "" {
				t.Errorf("nobody's %s %q said nothing", do, what)
			}
		}
	}
	if after := look(); after.Class != before.Class || after.Align != before.Align || after.Race != before.Race || after.Level != before.Level {
		t.Errorf("nonsense changed %+v to %+v", before, after)
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
}

// What's in the stash can move between looking and pressing. You get what you
// picked, or nothing.
func TestActEquip(t *testing.T) {
	const key = "net|alice"
	m, _ := at(t, "", map[string]int64{itemField("ring"): 3, itemField("boots"): 50, rarityField("boots"): 2})
	for _, slot := range []string{"ring", "boots"} {
		m.Act(key, ActStash, slot)
	}
	picks := func() (out []string) {
		for _, o := range ReadOffers(context.Background(), m.store, key, ReadStash(context.Background(), m.store, key)) {
			if o.Do == ActEquip {
				out = append(out, o.What)
			}
		}
		return out
	}
	old := picks()
	if len(old) != 2 {
		t.Fatalf("offered %q", old)
	}
	if said, _ := m.Act(key, ActEquip, old[0]); !strings.Contains(said, "equips the common ring") {
		t.Fatalf("said %q", said)
	}
	for _, stale := range old {
		if said, _ := m.Act(key, ActEquip, stale); len(picks()) != 1 || !strings.Contains(said, "changed") && !strings.Contains(said, "no such") {
			t.Errorf("%q, from before, said %q", stale, said)
		}
	}
	if said, _ := m.Act(key, ActEquip, picks()[0]); !strings.Contains(said, "equips the rare boots") {
		t.Errorf("said %q", said)
	}
	m.Act(key, ActStash, "ring")
	m.Handle(chanMsg("alice", "!rpg equip 1 please")) // chat's never had to be exact
	if len(picks()) != 0 {
		t.Errorf("chat couldn't equip: %q left", picks())
	}
}

// Rebirth from the page makes the realm's feed, but chat isn't told.
func TestActRebirth(t *testing.T) {
	m, r := at(t, "", map[string]int64{"level": rebirthLevel})
	n := len(r.lines)
	said, _ := m.Act("net|alice", ActRebirth, "")
	c, _ := ReadChar(context.Background(), m.store, "net|alice")
	if !strings.Contains(said, "REBORN") || c.Level != 0 || c.Rebirths != 1 {
		t.Errorf("said %q, level %d, reborn %d times", said, c.Level, c.Rebirths)
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
	if feed, err := ReadFeed(context.Background(), m.store, 5); err != nil || len(feed) == 0 || !strings.Contains(feed[0].Text, "REBORN") {
		t.Errorf("the feed has %+v, %v", feed, err)
	}
}

// Duels and gifts from the page go to a hero by ID, whatever network they're on.
// Both heroes' feeds say so, and chat isn't told.
func TestActWithOthers(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	m, r := at(t, "", map[string]int64{"gold": 100, itemField("ring"): 3, itemField("boots"): 50, rarityField("boots"): 2})
	m.Handle(chanMsg("bob", "!rpg"))
	now := m.now()
	m.now = func() time.Time { return now }
	bob, me := HeroID(ctx, m.store, "net|bob"), HeroID(ctx, m.store, key)
	n := len(r.lines)
	gold := func(k string) int64 { s, _ := m.store.HGetAll(ctx, sheetKey(k)); return s["gold"] }
	wins := func() int64 {
		a, _ := m.store.HGetAll(ctx, sheetKey(key))
		b, _ := m.store.HGetAll(ctx, sheetKey("net|bob"))
		return a[duelWinsField()] + b[duelWinsField()]
	}

	if said, _ := m.Act(key, ActGive, bob+" 40"); gold(key) != 60 || gold("net|bob") != 40 || !strings.Contains(said, "gives 40g to bob") {
		t.Errorf("said %q, leaving %d and %d", said, gold(key), gold("net|bob"))
	}
	feed, _ := ReadFeed(ctx, m.store, 1)
	if len(feed) != 1 || !strings.Contains(feed[0].Text, "40g") || !slices.Contains(feed[0].Who, bob) || !slices.Contains(feed[0].Who, me) {
		t.Errorf("the feed has %+v", feed)
	}
	for _, bad := range []string{"", bob, bob + " 0", bob + " -5", bob + " 61", bob + " lots", bob + " item", bob + " item 1", "bob 5", me + " 5", bob[:8] + " 5"} {
		if said, _ := m.Act(key, ActGive, bad); said == "" || gold(key) != 60 {
			t.Errorf("give %q said %q, leaving %d", bad, said, gold(key))
		}
	}
	if after, _ := ReadFeed(ctx, m.store, 1); after[0].Text != feed[0].Text {
		t.Errorf("a gift that didn't happen made the feed: %q", after[0].Text)
	}

	m.Act(key, ActStash, "ring")
	m.Act(key, ActStash, "boots")
	if said, _ := m.Act(key, ActGive, bob+" item 1 rare boots 50"); said != stashMoved || len(ReadStash(ctx, m.store, "net|bob")) != 0 {
		t.Errorf("the wrong number said %q", said)
	}
	if said, _ := m.Act(key, ActGive, bob+" item 2 rare boots 50"); !strings.Contains(said, "gives bob a rare boots") {
		t.Errorf("said %q", said)
	}
	if got := ReadStash(ctx, m.store, "net|bob"); len(got) != 1 || got[0].Slot != "boots" {
		t.Errorf("bob has %+v", got)
	}

	if said, _ := m.Act(key, ActDuel, bob); !strings.Contains(said, "spar") || wins() != 1 {
		t.Errorf("said %q, %d won", said, wins())
	}
	if said, _ := m.Act(key, ActDuel, bob); !strings.Contains(said, "catching their breath. try again in 30 seconds") || wins() != 1 {
		t.Errorf("again at once: %q, %d won", said, wins())
	}
	now = now.Add(sparRest)
	if said, _ := m.Act(key, ActDuel, bob); wins() != 2 {
		t.Errorf("later: %q, %d won", said, wins())
	}
	now = now.Add(sparRest)
	for _, bad := range []string{"", "bob", me, strings.Repeat("0", len(bob))} {
		if said, _ := m.Act(key, ActDuel, bad); said == "" || wins() != 2 {
			t.Errorf("duel %q said %q, %d won", bad, said, wins())
		}
	}
	m.Enlist("elsewhere|1", "elsewhere", "carl")
	carl := HeroID(ctx, m.store, "elsewhere|1")
	if said, _ := m.Act(key, ActDuel, carl); !strings.Contains(said, "aren't around") {
		t.Errorf("not here yet: %q", said)
	}
	m.PresentHero("elsewhere|1", "elsewhere", "#there")
	if said, _ := m.Act(key, ActDuel, carl); !strings.Contains(said, "and carl [") {
		t.Errorf("only on the page, on another network: %q", said)
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
}

// Everything about a guild but its founding can be done from the page.
func TestActGuild(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	m, r := at(t, "", map[string]int64{"gold": 5000})
	m.Handle(chanMsg("bob", "!rpg"))
	if err := m.store.HSet(ctx, sheetKey("net|bob"), "gold", 9000); err != nil {
		t.Fatal(err)
	}
	do := func(who, what string) string { said, _ := m.Act(who, ActGuild, what); return said }
	own := func(who string) *OwnGuild {
		g, err := ReadOwnGuild(ctx, m.store, who)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	if said := do(key, "create Rude Words"); own(key) != nil || !strings.Contains(said, "in chat") {
		t.Errorf("founding from the page: %q", said)
	}
	m.Handle(chanMsg("bob", "!rpg guild create Night Watch"))
	n := len(r.lines)
	for _, bad := range []string{"", "nonsense", "join", "join nobody", "leave", "deposit 5", "perk might", "raid"} {
		if said := do(key, bad); said == "" || own(key) != nil {
			t.Errorf("%q said %q", bad, said)
		}
	}
	if said := do(key, "join night watch"); !strings.Contains(said, "joins Night Watch") {
		t.Errorf("said %q", said)
	}
	for _, bad := range []string{"deposit", "deposit 0", "deposit -5", "deposit 5001", "perk", "perk nonsense", "perk might", "raid"} {
		if said := do(key, bad); said == "" || own(key).Vault != 0 {
			t.Errorf("%q said %q, and the vault has %d", bad, said, own(key).Vault)
		}
	}
	do(key, "deposit 2500")
	do(key, "perk might")
	g := own("net|bob")
	if g == nil || g.Vault != 1500 || !slices.Equal(g.Members, []string{"alice", "bob"}) {
		t.Fatalf("bob sees %+v", g)
	}
	for _, p := range g.Perks {
		if want := map[string]int64{"might": 1}[p.Name]; p.Level != want || p.Price != perkCost(perkDef{base: p.Price / (want + 1)}, want) || p.Desc == "" {
			t.Errorf("perk %+v", p)
		}
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
	if said := do(key, "raid"); !strings.Contains(said, "GUILD RAID") {
		t.Errorf("said %q", said)
	}
	if g = own(key); g.Raid == "" || g.RaidPct != 100 || g.Vault != 500 {
		t.Errorf("after calling a raid: %+v", g)
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
	if feed, _ := ReadFeed(ctx, m.store, 1); len(feed) != 1 || !strings.Contains(feed[0].Text, "GUILD RAID") || len(feed[0].Who) != 0 {
		t.Errorf("the feed has %+v", feed)
	}
	do(key, "leave")
	if own(key) != nil || own("net|bob") == nil {
		t.Error("alice hasn't left, or took the guild with them")
	}
	m.Enlist("net|zed", "net", "zed")
	do("net|zed", "join night watch")
	if said := do("net|zed", "raid"); !strings.Contains(said, "has to be online") {
		t.Errorf("a raid called by someone who isn't here: %q", said)
	}
}

// A duel answers with the name everyone knows them by, not the account they're on.
func TestADuelKeepsTheOtherAccountToItself(t *testing.T) {
	ctx := context.Background()
	m, _ := at(t, "", nil)
	m.Enlist("acct-9", "net", "Known")
	m.mu.Lock()
	m.online["irc|secret_nick"] = player{network: "irc", nick: "secret_nick", channel: "#c", key: "acct-9"}
	m.mu.Unlock()
	said, _ := m.Act("net|alice", ActDuel, HeroID(ctx, m.store, "acct-9"))
	if !strings.Contains(said, "and Known [") || strings.Contains(said, "secret_nick") {
		t.Errorf("said %q", said)
	}
}

// Gifts can't be turned down, so there's a limit to how many one hero can press on
// another. What they don't want they can throw away.
func TestGiftsHaveALimit(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	m, _ := at(t, "", map[string]int64{"gold": 100})
	now := m.now()
	m.now = func() time.Time { return now }
	for _, n := range []string{"bob", "cat"} {
		m.Handle(chanMsg(n, "!rpg"))
	}
	bob, cat := HeroID(ctx, m.store, "net|bob"), HeroID(ctx, m.store, "net|cat")
	gold := func(k string) int64 { s, _ := m.store.HGetAll(ctx, sheetKey(k)); return s["gold"] }
	m.Act(key, ActGive, bob+" 9999") // one that doesn't happen doesn't count
	for range giftsMost + 3 {
		m.Act(key, ActGive, bob+" 1")
	}
	if gold("net|bob") != giftsMost {
		t.Errorf("bob was given %d", gold("net|bob"))
	}
	if m.Act(key, ActGive, cat+" 1"); gold("net|cat") != 1 {
		t.Error("cat's turn was used up on bob")
	}
	now = now.Add(time.Hour)
	if m.Act(key, ActGive, bob+" 1"); gold("net|bob") != giftsMost+1 {
		t.Error("an hour later, bob still can't be given anything")
	}
}

func TestTossingFromTheStash(t *testing.T) {
	const key = "net|alice"
	ctx := context.Background()
	m, _ := at(t, "", map[string]int64{itemField("ring"): 3, itemField("boots"): 50, "gold": 7})
	m.Act(key, ActStash, "ring")
	m.Act(key, ActStash, "boots")
	stash := func() []ItemView { return ReadStash(ctx, m.store, key) }
	for _, bad := range []string{"", "0", "3", "x", "1 common boots 50"} {
		if said, ok := m.Act(key, ActToss, bad); !ok || said == "" || len(stash()) != 2 {
			t.Errorf("toss %q said %q, leaving %v", bad, said, stash())
		}
	}
	if said, _ := m.Act(key, ActToss, "1 common ring 3"); len(stash()) != 1 || stash()[0].Slot != "boots" {
		t.Errorf("said %q, leaving %v", said, stash())
	}
	m.Handle(chanMsg("alice", "!rpg toss 1"))
	if s, _ := m.store.HGetAll(ctx, sheetKey(key)); len(stash()) != 0 || s["gold"] != 7 {
		t.Errorf("left with %v and %dg", stash(), s["gold"])
	}
}

// A guildmate got there first: the price isn't what the button said.
func TestAPerkAtTheLevelYouSaw(t *testing.T) {
	m, _ := at(t, "", map[string]int64{"gold": 9000})
	m.Handle(chanMsg("alice", "!rpg guild create Owls"))
	m.Act("net|alice", ActGuild, "deposit 8000")
	for _, c := range []struct {
		what  string
		level int64
	}{{"perk might 0", 1}, {"perk might 0", 1}, {"perk might 1", 2}, {"perk might", 3}} {
		said, _ := m.Act("net|alice", ActGuild, c.what)
		if got := m.guildOf("net|alice").Perks["might"]; got != c.level {
			t.Errorf("%q left might at %d, want %d: %s", c.what, got, c.level, said)
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestActTravel(t *testing.T) {
	m, r := at(t, "", nil)
	n := len(r.lines)
	if said, ok := m.Act("net|alice", ActTravel, "quietford"); !ok || said != "alice sets out for Quietford." {
		t.Errorf("said %q, %v", said, ok)
	}
	c, _ := ReadChar(context.Background(), m.store, "net|alice")
	if !strings.Contains(c.Location, "Quietford") {
		t.Errorf("location %q", c.Location)
	}
	for _, bad := range []string{"", "Nowhere"} {
		if said, _ := m.Act("net|alice", ActTravel, bad); !strings.Contains(said, "towns: ") {
			t.Errorf("travel to %q said %q", bad, said)
		}
	}
	if _, ok := m.Act("net|alice", "reset", ""); ok {
		t.Error("the page can do something it shouldn't")
	}
	if said, _ := m.Act("net|nobody", ActRest, ""); !strings.Contains(said, "not playing") {
		t.Errorf("nobody rested: %q", said)
	}
	if len(ReadOffers(context.Background(), m.store, "net|nobody", ReadStash(context.Background(), m.store, "net|nobody"))) != 0 {
		t.Error("offers for nobody")
	}
	if len(r.lines) != n {
		t.Errorf("chat heard %q", r.lines[n:])
	}
}
