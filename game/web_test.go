package game

import (
	"context"
	"testing"

	"github.com/castwright/questwright/presence"
)

// A hero here through chat and a tab plays once, and losing one keeps them on.
func TestTabAndChatDontDoubleApply(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	enrollOnline(m, "alice")
	const key = "net|alice"
	if m.PresentHero("net|nobody", "net", "#chan") {
		t.Fatal("a tab put a hero that doesn't exist online")
	}
	if !m.PresentHero(key, "net", "#chan") {
		t.Fatal("alice's tab didn't count")
	}
	if got := m.snapshot(); len(got) != 1 || got[0].web {
		t.Fatalf("roster = %+v; want alice once, through chat", got)
	}
	_ = st.HSet(ctx, sheetKey(key), "ttl", 1000)
	var log pubLog
	m.SetPublisher(log.add)
	m.Tick()
	if n := log.count(EventHero, key); n != 1 {
		t.Fatalf("alice was ticked %d times", n)
	}

	m.Absent("net", "alice", "", presence.Timeout) // went quiet, tab still open
	if !m.IsOnline(key) || log.has(EventOffline, key) {
		t.Fatal("alice dropped while her tab is open")
	}
	m.AbsentHero(key)
	if m.IsOnline(key) || !log.has(EventOffline, key) {
		t.Fatal("alice still online with no chat and no tab")
	}
}

// With RequireTab, chat enrolls but only the tab puts a hero online.
func TestRequireTab(t *testing.T) {
	m, _, _ := newMgr()
	m.RequireTab(func(network, _ string) bool { return network == "net" })
	enrollOnline(m, "alice")
	if _, ok := m.HeroLevel("net|alice"); !ok {
		t.Fatal("chat should still enroll")
	}
	m.Present("net", "alice", "", "#chan")
	if m.IsOnline("net|alice") {
		t.Fatal("chat alone put alice online")
	}
	if _, ok := m.speaker(chanMsg("alice", "hi")); ok {
		t.Fatal("alice is offline but counted as a speaker")
	}
	m.PresentHero("net|alice", "net", "#chan")
	if !m.IsOnline("net|alice") {
		t.Fatal("the tab didn't put alice online")
	}
	if p, ok := m.speaker(chanMsg("alice", "hi")); !ok || p.nick != "alice" {
		t.Fatalf("speaker = %+v, %v; want alice through her tab", p, ok)
	}
}
