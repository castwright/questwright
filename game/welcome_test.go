package game

import (
	"strings"
	"testing"
)

// What a new viewer is told to type works as it's written.
func TestWelcomeCommandWorks(t *testing.T) {
	m, r, _ := newMgr()
	m.SetRuleset(&Stream{})
	m.Handle(chanMsg("alice", "!rpg"))
	_, cmd, ok := strings.Cut(r.last(), "pick a class: ")
	cmd, _, _ = strings.Cut(cmd, " (or")
	if !ok || !strings.HasPrefix(cmd, "!rpg class ") {
		t.Fatalf("no command to copy in %q", r.last())
	}
	m.Handle(chanMsg("alice", cmd))
	if !strings.HasPrefix(r.last(), "alice is now a ") {
		t.Errorf("%q answered %q", cmd, r.last())
	}
}
