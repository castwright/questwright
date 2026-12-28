package game

import (
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

// A pause is there after a restart, and the time the server was away counts as
// paused too.
func TestPauseOutlivesARestart(t *testing.T) {
	st := store.NewMem()
	m, _, clock := streamWorld(st, "ann", "bob")
	m.qmu.Lock()
	m.quest = &quest{Deadline: clock.Unix() + 600}
	m.qmu.Unlock()
	m.saveQuest(t.Context())
	m.Handle(chanMsg("ann", "!rpg pause"))

	m, _, later := streamWorld(st)
	if !m.paused.Load() {
		t.Fatal("the restart ended the pause")
	}
	*later = clock.Add(time.Hour)
	m.Handle(chanMsg("ann", "!rpg resume"))
	if want := clock.Unix() + 600 + 3600; m.quest == nil || m.quest.Deadline != want {
		t.Errorf("quest after the pause: %+v; want deadline %d", m.quest, want)
	}
	if m, _, _ = streamWorld(st); m.paused.Load() {
		t.Error("the next restart brought the pause back")
	}

	// A wipe ends a pause for good, and classic never keeps one.
	m.Handle(chanMsg("ann", "!rpg pause"))
	m.wipeAll(t.Context())
	if m, _, _ = streamWorld(st); m.paused.Load() {
		t.Error("the pause came back after a wipe")
	}
	m.rules = Classic{}
	m.Handle(chanMsg("ann", "!rpg pause"))
	if m, _, _ = streamWorld(st); m.paused.Load() {
		t.Error("classic kept a pause")
	}
}

// Linking accounts retires a hero. If they were the last of their guild, its gold
// goes with them, and it's theirs if they're unlinked again.
func TestRetiringKeepsTheVault(t *testing.T) {
	ctx := t.Context()
	st := store.NewMem()
	m, _, _ := streamWorld(st, "ann")
	_ = st.HSet(ctx, sheetKey("net|ann"), "gold", 5000)
	m.Handle(chanMsg("ann", "!rpg guild create Owls"))
	m.Handle(chanMsg("ann", "!rpg guild deposit 4000"))
	for range 2 { // asked twice after an error, it's still only paid once
		if err := m.Retire("net|ann"); err != nil {
			t.Fatal(err)
		}
	}
	if s, _ := st.HGetAll(ctx, sheetKey("net|ann")); s["gold"] != 5000-guildFoundCost {
		t.Errorf("%dg on the retired hero; want %d", s["gold"], 5000-guildFoundCost)
	}
}
