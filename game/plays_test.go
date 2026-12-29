package game

import "testing"

func TestPlaysElsewhereGetsAHero(t *testing.T) {
	m, r, _ := newMgr()
	asked := 0
	m.SetPlays(func(key string) bool { asked++; return key == "net|alice" })
	m.Present("net", "alice", "", "#c")
	m.Present("net", "mallory", "", "#c")
	if lvl, ok := m.HeroLevel("net|alice"); !ok || lvl != 0 || !m.IsOnline("net|alice") {
		t.Errorf("alice: level %d, %v, online %v; want a level 0 hero, online", lvl, ok, m.IsOnline("net|alice"))
	}
	if _, ok := m.HeroLevel("net|mallory"); ok {
		t.Error("mallory doesn't play anywhere, and got a hero")
	}
	if len(r.lines) != 0 {
		t.Errorf("want no word of it in chat, got %q", r.lines)
	}
	was := asked
	m.Present("net", "alice", "", "#c")
	if asked != was {
		t.Error("asked about someone who has a hero here")
	}
}

// Their own !rpg can land while we're still asking whether they play.
func TestPlaysElsewhereNeverStartsAHeroAgain(t *testing.T) {
	m, _, _ := newMgr()
	m.SetPlays(func(key string) bool {
		m.Handle(chanMsg("alice", "!rpg"))
		_ = m.store.HSet(t.Context(), sheetKey(key), "level", 7)
		return true
	})
	m.Present("net", "alice", "", "#c")
	if lvl, _ := m.HeroLevel("net|alice"); lvl != 7 {
		t.Errorf("level %d; want the 7 they had", lvl)
	}
}
