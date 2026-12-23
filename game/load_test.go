package game

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/castwright/questwright/store"
)

// downStore can't be read while down is set, like Redis before it's up.
type downStore struct {
	store.Store
	down bool
}

func (s *downStore) GetStr(ctx context.Context, key string) (string, error) {
	if s.down {
		return "", errors.New("connection refused")
	}
	return s.Store.GetStr(ctx, key)
}

// A store that's down at startup is an error, not an empty world, and the guild
// book it was hiding survives whatever happens next.
func TestUnreadableStoreKeepsTheGuildBook(t *testing.T) {
	ctx := context.Background()
	st := &downStore{Store: store.NewMem()}
	const book = `{"guilds":{"old guard":{"name":"Old Guard"}}}`
	if err := st.SetStr(ctx, guildsKey(), book); err != nil {
		t.Fatal(err)
	}

	st.down = true
	m, _, _ := newMgrOn(st)
	if m.LoadErr() == nil {
		t.Fatal("no error from a store that can't be read")
	}
	st.down = false
	m.gmu.Lock()
	m.book().Guilds["new"] = &guild{Name: "New"}
	m.gmu.Unlock()
	m.saveGuilds(ctx)
	if got, _ := st.GetStr(ctx, guildsKey()); got != book {
		t.Fatalf("book = %s; want it untouched", got)
	}

	m, _, _ = newMgrOn(st)
	if err := m.LoadErr(); err != nil {
		t.Fatal(err)
	}
	if m.book().Guilds["old guard"] == nil {
		t.Fatal("the guild didn't load")
	}
}

func TestDamagedGuildBookIsAnError(t *testing.T) {
	st := store.NewMem()
	if err := st.SetStr(context.Background(), guildsKey(), "{not json"); err != nil {
		t.Fatal(err)
	}
	m, _, _ := newMgrOn(st)
	if err := m.LoadErr(); err == nil || !strings.Contains(err.Error(), "guild book") {
		t.Fatalf("err = %v; want one naming the guild book", err)
	}
}

func TestEmptyStoreLoads(t *testing.T) {
	if m, _, _ := newMgr(); m.LoadErr() != nil {
		t.Fatal(m.LoadErr())
	}
}
