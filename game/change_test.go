package game

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// badWrite fails one write to a hero, the at-th from when it's armed. If landed is
// set, the write happens anyway, and only the news that it did is lost.
type badWrite struct {
	store.Store
	at     int
	landed bool
}

func (s *badWrite) try(write func() error) error {
	s.at--
	if s.at != 0 {
		return write()
	}
	if s.landed {
		_ = write()
	}
	return errHiccup
}

func (s *badWrite) HSet(ctx context.Context, k, f string, v int64) error {
	return s.try(func() error { return s.Store.HSet(ctx, k, f, v) })
}

func (s *badWrite) SetStr(ctx context.Context, k, v string) error {
	if k == guildsKey() { // the whole book, saved again after the next change
		return s.Store.SetStr(ctx, k, v)
	}
	return s.try(func() error { return s.Store.SetStr(ctx, k, v) })
}

func (s *badWrite) Del(ctx context.Context, k string) error {
	return s.try(func() error { return s.Store.Del(ctx, k) })
}

// HIncr's failures never land: adding can't be repeated, so there's no telling.
func (s *badWrite) HIncr(ctx context.Context, k, f string, by int64) (n int64, err error) {
	landed := s.landed
	s.landed = false
	err = s.try(func() error { n, err = s.Store.HIncr(ctx, k, f, by); return err })
	s.landed = landed
	return n, err
}

// belongings is everything ann and bob have that a command can change hands of.
func belongings(m *Manager) map[string]any {
	ctx, all := context.Background(), map[string]any{}
	for _, key := range []string{"net|ann", "net|bob"} {
		sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
		for f, v := range sheet {
			if v != 0 {
				all[key+" "+f] = v
			}
		}
		for _, k := range append([]string{stashKey(key), mountKey(key), raceKey(key)}, nameKey(key, "weapon"), nameKey(key, "ring")) {
			if s, _ := m.store.GetStr(ctx, k); s != "" {
				all[k] = s
			}
		}
	}
	m.gmu.Lock()
	defer m.gmu.Unlock()
	for slug, g := range m.book().Guilds {
		all["guild "+slug] = g.Vault
	}
	return all
}

// Whichever write fails, a command either did all of it or none of it, and says which.
func TestAFailedWriteChangesNothing(t *testing.T) {
	ctx := t.Context()
	for _, c := range []struct {
		cmd, at string // where ann stands
		guild   bool
		writes  int // how many there are to fail, at least
	}{
		{cmd: "stash weapon", writes: 5},
		{cmd: "equip 1", writes: 6}, // over the weapon she's wearing
		{cmd: "equip 2", writes: 3}, // into an empty slot
		{cmd: "give bob item 1", writes: 2},
		{cmd: "give bob 100", writes: 2},
		{cmd: "buy ring", at: "market", writes: 2},
		{cmd: "buy potion", at: "market", writes: 2},
		{cmd: "buy mount", at: "market", writes: 2},
		{cmd: "enchant weapon", at: "market", writes: 3},
		{cmd: "bless", at: "temple", writes: 2},
		{cmd: "revive", at: "temple", writes: 2},
		{cmd: "race half-orc", writes: 3},
		{cmd: "guild create Owls", writes: 1},
		{cmd: "guild deposit 100", guild: true, writes: 1},
		{cmd: "guild leave", guild: true, writes: 1}, // the last one out, with 700g in the vault
		{cmd: "toss 1", writes: 1},
		{cmd: "rebirth", writes: 3},
	} {
		for _, landed := range []bool{false, true} {
			failed := 0
			for at := 1; ; at++ {
				st, out := &badWrite{Store: store.NewMem()}, &recorder{}
				m := New(st, out, nil, 10*time.Second, time.Minute, 6*time.Hour, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
				m.rules = &Stream{}
				m.Handle(chanMsg("ann", "!rpg"))
				m.Handle(chanMsg("bob", "!rpg"))
				ann := sheetKey("net|ann")
				for f, v := range map[string]int64{"gold": 50_000, "level": 9, itemField("weapon"): 40, rarityField("weapon"): 2, affixField("weapon"): 1} {
					_ = st.HSet(ctx, ann, f, v)
				}
				_ = st.SetStr(ctx, nameKey("net|ann", "weapon"), "Old Faithful")
				m.writeStash(ctx, "net|ann", []stashItem{{Slot: "weapon", Level: 7, Rarity: 3, Name: "Newcomer"}, {Slot: "ring", Level: 5, Rarity: 1}})
				for _, tn := range towns {
					if tn.Service == c.at {
						_ = st.HSet(ctx, ann, "mx", int64(tn.X))
						_ = st.HSet(ctx, ann, "my", int64(tn.Y))
						break
					}
				}
				if c.cmd == "revive" {
					_ = st.HSet(ctx, ann, "dmg", 1000)
				}
				if c.cmd == "rebirth" {
					_ = st.HSet(ctx, ann, "level", rebirthLevel)
				}
				if c.guild {
					m.book().Guilds["g"] = &guild{Name: "g", Founder: "net|ann", Members: []string{"net|ann"}, Vault: 700}
				}
				m.ensureAbilities(ctx, "net|ann")

				before := belongings(m)
				st.at, st.landed = at, landed
				m.Handle(chanMsg("ann", "!rpg "+c.cmd))
				hit := st.at <= 0
				st.at = 0
				after := belongings(m)
				same := maps.Equal(before, after)
				if !hit {
					if same || out.last() == notSaved {
						t.Fatalf("%s did nothing with a good store: %q", c.cmd, out.last())
					}
					break
				}
				failed++
				if at > c.writes && !same && out.last() != notSaved {
					continue // it was done by then: that was a feat, or the like
				}
				if !same || out.last() != notSaved {
					t.Errorf("%s, write %d failing (landed: %v): said %q\n%s", c.cmd, at, landed, out.last(), changes(before, after))
				}
			}
			if failed < c.writes {
				t.Errorf("%s: only %d writes to fail; want %d", c.cmd, failed, c.writes)
			}
		}
	}
}

func changes(a, b map[string]any) (s string) {
	keys := slices.Sorted(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		if a[k] != b[k] {
			s += "  " + k + ": " + fmt.Sprint(a[k]) + " → " + fmt.Sprint(b[k]) + "\n"
		}
	}
	return s
}

// A race's bonus is for good, so two linked chats asking at once can't both add it.
func TestRaceIsAddedOnce(t *testing.T) {
	ctx := t.Context()
	gap := &gapStore{Store: store.NewMem()}
	m, _, _ := newMgrOn(gap)
	m.out = &lockedRecorder{}
	m.Handle(chanMsg("ann", "!rpg"))
	m.ensureAbilities(ctx, "net|ann")
	_ = gap.HSet(ctx, sheetKey("net|ann"), "str", 10)
	gap.writing = map[string]*together{"str": newTogether()}
	atOnce(m, "ann", "!rpg race half-orc", "ann", "!rpg race half-orc")
	if s, _ := gap.HGetAll(ctx, sheetKey("net|ann")); s["str"] != 12 {
		t.Errorf("str 10 is now %d; want 12", s["str"])
	}
}
