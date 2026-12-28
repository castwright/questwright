package game

import (
	"context"
	"math/rand"
	"reflect"
	"testing"
)

// delve sends alice through dungeons from one seed until she's settled n rooms.
func delve(t *testing.T, seed int64, watched bool, n int) (rooms []Delve, sheets []map[string]int64) {
	t.Helper()
	ctx := context.Background()
	m, _, _ := newMgr()
	m.rng = rand.New(rand.NewSource(seed))
	if watched {
		m.SetPublisher(func(e Event) {
			if e.Kind == EventDelve {
				rooms = append(rooms, *e.Delve)
			}
		})
	}
	p := player{network: "net", nick: "alice", channel: "#chan", key: "net|alice"}
	if err := m.store.HSet(ctx, sheetKey(p.key), "level", 9); err != nil { // first: it makes the hero
		t.Fatal(err)
	}
	for f, v := range map[string]int64{"ttl": 90000, "str": 14, "dex": 12, "con": 13, "mx": 250, "my": 250} {
		if err := m.store.HSet(ctx, sheetKey(p.key), f, v); err != nil {
			t.Fatal(err)
		}
	}
	for i := range n {
		sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		var hurt int64
		if i%7 == 6 {
			hurt = maxHP(sheet, "") - 1 // one good knock from being dragged out
		}
		if err := m.store.HSet(ctx, sheetKey(p.key), "dmg", hurt); err != nil {
			t.Fatal(err)
		}
		for !m.inDungeon(ctx, p.key) {
			m.maybeDiscoverDungeon(ctx, p)
		}
		m.dungeonTick(ctx, p)
		sheet, _ = m.store.HGetAll(ctx, sheetKey(p.key))
		sheets = append(sheets, sheet)
	}
	return rooms, sheets
}

func TestDelveRooms(t *testing.T) {
	seen := map[string]bool{}
	for seed := range int64(6) {
		rooms, _ := delve(t, seed, true, 40)
		var left int64
		var in string
		for i, r := range rooms {
			seen[r.Room+" "+r.End] = true
			if r.HP < 0 || r.HP > r.MaxHP || r.MaxHP == 0 {
				t.Errorf("health %d of %d", r.HP, r.MaxHP)
			}
			if r.Rooms < dungeonMinRooms || r.Rooms > dungeonMaxRooms || (r.Room == RoomFound && r.Rooms != r.Left) {
				t.Errorf("room %d: %d rooms in all, %d left", i, r.Rooms, r.Left)
			}
			if r.Room == RoomFound {
				if i > 0 && rooms[i-1].End == "" {
					t.Errorf("found %s with %s unfinished", r.Dungeon, in)
				}
				left, in = r.Left, r.Dungeon
				continue
			}
			left--
			if r.Dungeon != in || r.Left != left {
				t.Errorf("room %d is in %s with %d left; want %s with %d", i, r.Dungeon, r.Left, in, left)
			}
			if (r.Room == RoomLord) != (left == 0) || (r.Room == RoomChest && r.Gold <= 0) || (r.Room == RoomTrap) != (r.Damage > 0) ||
				(r.Room == RoomFoe || r.Room == RoomLord) != (r.Foe != "") || (r.End == DelveCleared) != (r.Room == RoomLord && r.Gold > 0) || (r.HP == 0 && r.End != DelveLost) || (r.End == DelveLost && r.HP > 0 && r.Room != RoomLord) {
				t.Errorf("room %d doesn't add up: %+v", i, r)
			}
		}
	}
	for _, want := range []string{"found ", "foe ", "chest ", "trap ", "lord cleared", "foe lost"} {
		if !seen[want] {
			t.Errorf("never saw %q in %v", want, seen)
		}
	}
}

// Sending rooms can't change them: the same dice give the same game.
func TestDelveSameUnwatched(t *testing.T) {
	for seed := range int64(3) {
		_, watched := delve(t, seed, true, 30)
		_, alone := delve(t, seed, false, 30)
		if !reflect.DeepEqual(watched, alone) {
			t.Errorf("seed %d: watched and unwatched delves differ", seed)
		}
	}
}

func TestTownVisits(t *testing.T) {
	const lvl = 9
	for _, c := range []struct {
		service, cmd string
		hurt         int64
		want         Visit // without the town
	}{
		{"inn", "rest", 5, Visit{Did: DidRest}},
		{"inn", "rest", 0, Visit{}}, // nothing to do
		{"market", "buy weapon", 0, Visit{Did: DidBuy, Item: "weapon", Paid: shopPrice(lvl)}},
		{"market", "buy potion", 0, Visit{Did: DidBuy, Item: "potion", Paid: potionPrice(lvl)}},
		{"market", "buy mount", 0, Visit{Did: DidBuy, Item: "mount", Paid: mountPrice(lvl)}},
		{"market", "enchant ring", 0, Visit{Did: DidEnchant, Item: "ring", Paid: enchantCost(3, 0)}},
		{"market", "shop", 0, Visit{}}, // only looking
		{"market", "rest", 5, Visit{}}, // no inn here
		{"temple", "bless", 0, Visit{Did: DidBless, Paid: 25 + lvl*3}},
		{"temple", "revive", 9999, Visit{Did: DidRevive, Paid: 15 + lvl*4}},
	} {
		m, r, _ := newMgr()
		var got []Event
		m.SetPublisher(func(e Event) {
			if e.Kind == EventTown {
				got = append(got, e)
			}
		})
		m.Handle(chanMsg("alice", "!rpg"))
		key := "net|alice"
		var in town
		for _, tn := range towns {
			if tn.Service == c.service {
				in = tn
				break
			}
		}
		for f, v := range map[string]int64{"level": lvl, "gold": 9000, "dmg": c.hurt, "mx": int64(in.X), "my": int64(in.Y), itemField("ring"): 3} {
			if err := m.store.HSet(context.Background(), sheetKey(key), f, v); err != nil {
				t.Fatal(err)
			}
		}
		m.Handle(chanMsg("alice", "!rpg "+c.cmd))
		if c.want.Did == "" {
			if len(got) != 0 {
				t.Errorf("%s at the %s: sent %+v; nothing happened", c.cmd, c.service, got[0].Visit)
			}
			continue
		}
		c.want.Town, c.want.Service = in.Name, in.Service
		if len(got) != 1 || got[0].Hero != key || *got[0].Visit != c.want {
			t.Errorf("%s at the %s: sent %+v, want one %+v (%s)", c.cmd, c.service, got, c.want, r.last())
		}
	}
}

// The page draws a dungeon from its name and size, so both have to be there for
// any hero underground, and gone once they're out.
func TestFigureUnderground(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newMgr()
	key := "net|alice"
	set := func(fields map[string]int64) {
		t.Helper()
		for f, v := range fields {
			if err := m.store.HSet(ctx, sheetKey(key), f, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(what, name string, left, total int64) {
		t.Helper()
		f, ok := ReadFigure(ctx, m.store, key)
		if !ok || f.Dungeon != name || f.Rooms != left || f.RoomsTotal != total {
			t.Errorf("%s: in %q with %d of %d rooms left; want %q, %d of %d", what, f.Dungeon, f.Rooms, f.RoomsTotal, name, left, total)
		}
	}
	set(map[string]int64{"level": 3}) // first: it makes the hero
	set(map[string]int64{"dgn": 2, "dgt": 5})
	if err := m.store.SetStr(ctx, dungeonKey(key), "the Sunken Crypt"); err != nil {
		t.Fatal(err)
	}
	check("part way", "the Sunken Crypt", 2, 5)
	if err := m.store.SetStr(ctx, raceKey(key), "gnome"); err != nil {
		t.Fatal(err)
	}
	if err := m.store.SetStr(ctx, mountKey(key), Mounts()[2]); err != nil {
		t.Fatal(err)
	}
	if f, _ := ReadFigure(ctx, m.store, key); f.Race != "gnome" || f.Mount != "a dire elk" {
		t.Errorf("a %q on %q; want a gnome on a dire elk", f.Race, f.Mount)
	}
	set(map[string]int64{"dgt": 0})
	check("begun before the size was kept", "the Sunken Crypt", 2, 2)
	m.exitDungeon(ctx, key)
	check("out", "", 0, 0)
}
