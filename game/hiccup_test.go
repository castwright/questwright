package game

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

func stashOf(m *Manager, key string) []stashItem {
	items, _ := m.readStash(context.Background(), key)
	return items
}

// hiccup is a store where reading the key in bad fails, and saving the quest
// runs onSave first.
type hiccup struct {
	store.Store
	bad    string
	onSave func()
}

var errHiccup = errors.New("the store hiccuped")

func (h *hiccup) GetStr(ctx context.Context, key string) (string, error) {
	if key == h.bad {
		return "", errHiccup
	}
	return h.Store.GetStr(ctx, key)
}

func (h *hiccup) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if key == h.bad {
		return nil, errHiccup
	}
	return h.Store.HGetAll(ctx, key)
}

func (h *hiccup) SetStr(ctx context.Context, key, value string) error {
	if key == questKey() && h.onSave != nil {
		f := h.onSave
		h.onSave = nil
		f()
	}
	return h.Store.SetStr(ctx, key, value)
}

func hiccupWorld(t *testing.T) (*Manager, *hiccup, *recorder) {
	t.Helper()
	h, out := &hiccup{Store: store.NewMem()}, &recorder{}
	m := New(h, out, nil, 10*time.Second, time.Minute, 6*time.Hour, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.Handle(chanMsg("ann", "!rpg"))
	m.Handle(chanMsg("bob", "!rpg"))
	return m, h, out
}

func TestBlankLine(t *testing.T) {
	m, _, _ := hiccupWorld(t)
	for _, text := range []string{" ", "\t \n", "\u3000"} {
		if m.Handle(chanMsg("ann", text)) {
			t.Errorf("%q was taken for a command", text)
		}
	}
}

// A hero that can't be read isn't a hero that doesn't exist.
func TestEnlistKeepsAHeroItCantRead(t *testing.T) {
	ctx := context.Background()
	m, h, _ := hiccupWorld(t)
	_ = m.store.HSet(ctx, sheetKey("net|ann"), "level", 80)
	h.bad = sheetKey("net|ann")
	made := m.Enlist("net|ann", "net", "ann")
	h.bad = ""
	if lvl, _ := m.HeroLevel("net|ann"); made || lvl != 80 {
		t.Errorf("made one: %v, level %d; want ann left at 80", made, lvl)
	}
}

// Nor is a stash that can't be read an empty one.
func TestStashSurvivesABadRead(t *testing.T) {
	ctx := context.Background()
	full := []stashItem{{Slot: "ring", Level: 5}, {Slot: "helm", Level: 6}}
	for _, c := range []struct{ who, line string }{
		{"ann", "!rpg stash"},
		{"ann", "!rpg stash boots"},
		{"ann", "!rpg equip 1"},
		{"ann", "!rpg give bob item 1"},
		{"bob", "!rpg give bob item 1"},
	} {
		m, h, out := hiccupWorld(t)
		_ = m.store.HSet(ctx, sheetKey("net|ann"), itemField("boots"), 9)
		m.writeStash(ctx, "net|ann", full)
		m.writeStash(ctx, "net|bob", full)
		h.bad = stashKey("net|" + c.who)
		m.Handle(chanMsg("ann", c.line))
		h.bad = ""
		if a, b := stashOf(m, "net|ann"), stashOf(m, "net|bob"); len(a) != 2 || len(b) != 2 {
			t.Errorf("%s, with %s's unreadable: ann has %v and bob %v; want both as they were", c.line, c.who, a, b)
		}
		if !strings.Contains(out.last(), "won't open") {
			t.Errorf("%s: said %q", c.line, out.last())
		}
	}
}

// Someone ruins the quest while a tick is saving it. It has to stay ruined.
func TestRuinedQuestStaysRuined(t *testing.T) {
	ctx := context.Background()
	m, h, _ := hiccupWorld(t)
	m.startHuntQuest(ctx, m.snapshot())
	ruined := make(chan struct{})
	h.onSave = func() {
		go func() { defer close(ruined); m.questViolation(ctx, "net|ann", "spoke up") }()
		time.Sleep(50 * time.Millisecond)
	}
	m.questKillCredit(ctx, "net|bob")
	<-ruined
	if blob, _ := m.store.GetStr(ctx, questKey()); blob != "" {
		t.Errorf("still saved after it was ruined: %s", blob)
	}
}

func (m *Manager) writeStash(ctx context.Context, key string, items []stashItem) {
	blob, _ := packStash(items)
	_ = m.store.SetStr(ctx, stashKey(key), blob)
}
