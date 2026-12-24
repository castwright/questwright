package game

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// heldStore holds the first save of the guild book until it's let go.
type heldStore struct {
	store.Store
	held          atomic.Bool
	saving, letGo chan struct{}
}

func (s *heldStore) SetStr(ctx context.Context, key, value string) error {
	if key == guildsKey() && s.held.CompareAndSwap(false, true) {
		close(s.saving)
		<-s.letGo
	}
	return s.Store.SetStr(ctx, key, value)
}

// Two saves at once leave the newer guild book in the store, and a wipe outlasts
// a save that was already on its way.
func TestGuildSavesLandInOrder(t *testing.T) {
	for name, after := range map[string]func(*Manager, context.Context){
		"another save": func(m *Manager, ctx context.Context) { m.guildJoin(ctx, "b", "net|b", "g") },
		"a wipe":       func(m *Manager, ctx context.Context) { m.wipeAll(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			held := &heldStore{Store: store.Scoped(store.NewMem(), store.DefaultWorld), saving: make(chan struct{}), letGo: make(chan struct{})}
			m, _, st := newMgrOn(held)
			m.gmu.Lock()
			m.book().Guilds["g"] = &guild{Name: "g", Founder: "net|a", Members: []string{"net|a"}}
			m.gmu.Unlock()
			var wg sync.WaitGroup
			wg.Go(func() { m.saveGuilds(ctx) })
			<-held.saving
			done := make(chan struct{})
			wg.Go(func() { defer close(done); after(m, ctx) })
			select {
			case <-done: // it didn't wait its turn
			case <-time.After(50 * time.Millisecond):
			}
			close(held.letGo)
			wg.Wait()
			want := 0
			m.gmu.Lock()
			if g := m.book().Guilds["g"]; g != nil {
				want = len(g.Members)
			}
			m.gmu.Unlock()
			views, err := ReadGuilds(ctx, st)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			if len(views) == 1 {
				got = views[0].Members
			}
			if got != want {
				t.Errorf("the store has %d members, and the game %d", got, want)
			}
		})
	}
}

// One hero, from two linked chats, joins two guilds and founds a third at once.
func TestOneGuildAHero(t *testing.T) {
	m, _, st := newMgr()
	ctx := t.Context()
	enrollOnline(m, "a")
	for i := range 200 {
		_ = st.HSet(ctx, sheetKey("net|a"), "gold", guildFoundCost)
		m.gmu.Lock()
		m.book().Guilds = map[string]*guild{
			"x": {Name: "x", Founder: "net|x", Members: []string{"net|x"}},
			"y": {Name: "y", Founder: "net|y", Members: []string{"net|y"}},
		}
		m.gmu.Unlock()
		var wg sync.WaitGroup
		wg.Go(func() { m.guildJoin(ctx, "a", "net|a", "x") })
		wg.Go(func() { m.guildJoin(ctx, "a", "net|a", "y") })
		wg.Go(func() { m.guildCreate(ctx, "a", "net|a", fmt.Sprint("z", i)) })
		wg.Wait()
		in := 0
		m.gmu.Lock()
		for _, g := range m.book().Guilds {
			if slices.Contains(g.Members, "net|a") {
				in++
			}
		}
		m.gmu.Unlock()
		if in != 1 {
			t.Fatalf("round %d: in %d guilds", i, in)
		}
	}
}

// A fight that ends after its hero was wiped leaves nothing under their name,
// for "realm" too, whose bestiary has a key of its own.
func TestNothingWonAfterAWipe(t *testing.T) {
	ctx := t.Context()
	for _, key := range []string{"net|a", "realm"} {
		m, _, st := newMgr()
		win := func() {
			m.recordKill(ctx, key, bestiary[0].Name)
			m.recordFind(ctx, key, rarities[0].name)
			_ = m.store.SetStr(ctx, petKey(key), petKinds[0].Name)
			_ = m.store.SetStr(ctx, dungeonKey(key), dungeonNames[0])
		}
		left := func() (n int) {
			for _, k := range []string{petKey(key), dungeonKey(key)} {
				if s, _ := st.GetStr(ctx, k); s != "" {
					n++
				}
			}
			for _, k := range []string{bestiaryKey(key), collectionKey(key)} {
				if h, _ := st.HGetAll(ctx, k); len(h) != 0 {
					n++
				}
			}
			return n
		}
		_ = st.HSet(ctx, sheetKey(key), "level", 1)
		win()
		if n := left(); n != 4 {
			t.Fatalf("%s: a living hero has %d of 4 records", key, n)
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			for range 50 {
				win()
			}
		})
		m.wipeChar(ctx, key)
		wg.Wait()
		if n := left(); n != 0 {
			t.Errorf("%s: %d records outlived the wipe", key, n)
		}
		if realm, _ := st.HGetAll(ctx, realmBestiaryKey()); realm[bestiary[0].Name] != 51 {
			t.Errorf("%s: the realm counts %d kills; want all 51", key, realm[bestiary[0].Name])
		}
	}
}
