package game

import (
	"context"
	"testing"
)

func TestBestiaryRecordsOnlyCataloguedSpecies(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))

	species := bestiary[0].Name
	m.recordKill(ctx, "net|alice", species)
	m.recordKill(ctx, "net|alice", "the lord of the Sunken Crypt") // a dungeon lord
	m.recordKill(ctx, "net|alice", "Aurendrax the World-Wyrm")     // a world boss

	counts, _ := st.HGetAll(ctx, bestiaryKey("net|alice"))
	if counts[species] != 1 {
		t.Fatalf("a catalogued species should be recorded, got %v", counts)
	}
	if len(counts) != 1 {
		t.Fatalf("generated foes are not species and must not be recorded, got %v", counts)
	}
	// the realm tally tracks it too
	realm, _ := st.HGetAll(ctx, realmBestiaryKey())
	if realm[species] != 1 {
		t.Fatalf("the realm guide should count it, got %v", realm)
	}
}

func TestBestiaryProgressAndCompletionFeat(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}

	seen, total := m.charBestiary(ctx, "net|alice")
	if seen != 0 || total != len(speciesNames()) {
		t.Fatalf("a new character has met nothing: %d/%d", seen, total)
	}
	for _, name := range speciesNames() {
		m.recordKill(ctx, "net|alice", name)
	}
	seen, total = m.charBestiary(ctx, "net|alice")
	if seen != total {
		t.Fatalf("every species slain should complete the guide: %d/%d", seen, total)
	}
	m.checkCombatFeats(ctx, p, false)
	s, _ := st.HGetAll(ctx, sheetKey("net|alice"))
	if s["feats"]&(1<<10) == 0 {
		t.Fatal("completing the bestiary should earn Naturalist")
	}
}

func TestReadBestiaryListsEverySpeciesWithLegendsLast(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	m.recordKill(ctx, "net|alice", bestiary[0].Name)

	entries, err := ReadBestiary(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if want := len(speciesNames()) + len(bosses); len(entries) != want {
		t.Fatalf("the guide should list every species and legend: %d vs %d", len(entries), want)
	}
	if last := entries[len(entries)-1]; !last.Boss {
		t.Fatalf("no legends at the end: %+v", last)
	}
	// legends sort last
	seenBoss := false
	for _, e := range entries {
		if e.Boss {
			seenBoss = true
		} else if seenBoss {
			t.Fatal("ordinary foes must sort before legends")
		}
	}
	// unmet species report zero
	var zero int
	for _, e := range entries {
		if e.Kills == 0 {
			zero++
		}
	}
	if zero == 0 {
		t.Fatal("a fresh realm should have unmet species")
	}
}

// Slain legends show in the guide, but completing it doesn't take them.
func TestLegendsAreRecordedButNotRequired(t *testing.T) {
	m, r, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	m.recordKill(ctx, "net|alice", "the Unmoved Mountain")

	if seen, total := m.charBestiary(ctx, "net|alice"); seen != 0 || total != len(speciesNames()) {
		t.Errorf("progress = %d/%d; a legend isn't one of the species", seen, total)
	}
	entries, err := ReadBestiary(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if e := entries[len(speciesNames())]; e.Name != "the Unmoved Mountain" || e.Kills != 1 || !e.Boss {
		t.Errorf("first legend = %+v; want one slain", e)
	}
	m.Handle(chanMsg("alice", "!rpg bestiary"))
	if !r.has("legends: 1/8") {
		t.Errorf("!rpg bestiary = %q; want the legend counted", r.last())
	}
}

// A legend's trophies follow it to a new name, along with any won since.
func TestLegendsKeepTheirKillsWhenRenamed(t *testing.T) {
	m, r, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	for old, now := range renamed {
		if isCatalogued(old) || !isLegend(now) {
			t.Errorf("%q should be %q now", old, now)
		}
		for _, k := range []string{bestiaryKey("net|alice"), realmBestiaryKey()} {
			if _, err := st.HIncr(ctx, k, old, 2); err != nil {
				t.Fatal(err)
			}
		}
		m.recordKill(ctx, "net|alice", now)
	}
	entries, err := ReadBestiary(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if e.Kills == 3 && e.Boss {
			found++
		}
	}
	if found != len(renamed) {
		t.Errorf("%d legends have all three kills; want %d: %+v", found, len(renamed), entries)
	}
	m.Handle(chanMsg("alice", "!rpg bestiary"))
	if !r.has("legends: 4/8") {
		t.Errorf("!rpg bestiary = %q", r.last())
	}
}

func TestCollectionLogRecordsFinds(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}

	for i := 0; i < 20; i++ {
		m.findItem(ctx, p, 60)
	}
	coll := CollectionOf(ctx, st, "net|alice")
	if len(coll) == 0 {
		t.Fatal("finds should be logged by rarity")
	}
	var total int64
	for _, c := range coll {
		total += c.Kills
	}
	if total == 0 {
		t.Fatal("the collection log should count finds")
	}
}

func TestBestiaryStatusCommand(t *testing.T) {
	m, r, _ := newMgr()
	ctx := context.Background()
	m.Handle(chanMsg("alice", "!rpg"))
	m.recordKill(ctx, "net|alice", bestiary[0].Name)
	m.recordKill(ctx, "net|alice", bestiary[0].Name)

	m.Handle(chanMsg("alice", "!rpg bestiary"))
	if !r.has("bestiary") || !r.has("species") {
		t.Fatalf("!rpg bestiary should report progress, got %q", r.last())
	}
	if !r.has("favourite prey") {
		t.Fatalf("it should name the favourite prey, got %q", r.last())
	}
	// an unknown player is handled
	got := m.bestiaryStatus(chanMsg("alice", "!rpg bestiary nobody"), []string{"!rpg", "bestiary", "nobody"})
	if !contains(got, "isn't playing") {
		t.Fatalf("unknown players are reported, got %q", got)
	}
}

// An account can be called "realm". Its bestiary isn't the realm's.
func TestAHeroCalledRealmHasTheirOwnBestiary(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	species := bestiary[0].Name
	_ = st.HSet(ctx, "rpg:bt:realm", species, 40) // a world from before they were told apart
	_ = st.HSet(ctx, sheetKey("realm"), "level", 1)
	m.recordKill(ctx, "realm", species)
	m.recordKill(ctx, "net|alice", species)

	entries, err := ReadBestiary(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == species && e.Kills != 42 {
			t.Errorf("the realm's tally = %d; want the 40 it had and 2 more", e.Kills)
		}
	}
	if own, _ := st.HGetAll(ctx, bestiaryKey("realm")); own[species] != 1 {
		t.Errorf("the hero's own kills = %v; want 1", own)
	}
	m.eraseHero(ctx, "realm")
	if own, _ := st.HGetAll(ctx, bestiaryKey("realm")); len(own) != 0 {
		t.Errorf("wiping the hero left %v", own)
	}
	if realm, _ := st.HGetAll(ctx, realmBestiaryKey()); realm[species] != 42 {
		t.Errorf("wiping the hero left the realm with %v", realm)
	}
}
