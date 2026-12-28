package game

import (
	"context"
	"sync"
	"testing"

	"github.com/castwright/questwright/presence"
)

type pubLog struct {
	mu sync.Mutex
	ev []Event
}

func (p *pubLog) add(e Event) { p.mu.Lock(); p.ev = append(p.ev, e); p.mu.Unlock() }

func (p *pubLog) has(kind, hero string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.ev {
		if e.Kind == kind && (hero == "" || e.Hero == hero) {
			return true
		}
	}
	return false
}

func (p *pubLog) count(kind, hero string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.ev {
		if e.Kind == kind && e.Hero == hero {
			n++
		}
	}
	return n
}

func TestPublishHook(t *testing.T) {
	m, _, _ := newMgr()
	var log pubLog
	m.SetPublisher(log.add)

	enrollOnline(m, "alice")
	if !log.has(EventOnline, "net|alice") {
		t.Fatal("no online event on enrol")
	}
	m.record("hello realm")
	if !log.has(EventFeed, "") {
		t.Fatal("record published no feed event")
	}
	m.Tick()
	if log.count(EventHero, "net|alice") != 1 {
		t.Fatalf("want one hero event per online hero per tick, got %d", log.count(EventHero, "net|alice"))
	}
	m.boss = &worldBoss{Name: "x"}
	m.saveBoss(context.Background())
	m.clearBoss(context.Background())
	if !log.has(EventBoss, "") {
		t.Fatal("no boss event")
	}
	m.Absent("net", "alice", "", presence.Part)
	if !log.has(EventOffline, "net|alice") {
		t.Fatal("no offline event")
	}
	if got := m.Online(); len(got) != 0 {
		t.Fatalf("Online = %v after alice left", got)
	}
}

func TestPublishLevelUp(t *testing.T) {
	m, _, st := newMgr()
	var log pubLog
	m.SetPublisher(log.add)
	enrollOnline(m, "alice")
	_ = st.HSet(context.Background(), sheetKey("net|alice"), "ttl", 0)
	m.Tick()
	if !log.has(EventLevel, "net|alice") {
		t.Fatal("level-up published no level event")
	}
}

func TestOnlineDedupesNicks(t *testing.T) {
	m, _, _ := newMgr()
	var log pubLog
	m.SetPublisher(log.add)
	m.setOnline("net", "a", "", "#c", "acct")
	m.setOnline("irc", "a", "", "#c", "acct") // same hero, second network
	if log.count(EventOnline, "acct") != 1 {
		t.Fatalf("online published %d times for one hero", log.count(EventOnline, "acct"))
	}
	if got := m.Online(); len(got) != 1 || !m.IsOnline("acct") {
		t.Fatalf("Online = %v", got)
	}
	m.Absent("net", "a", "", presence.Part)
	if log.has(EventOffline, "acct") {
		t.Fatal("offline published while still online on another network")
	}
	m.Absent("irc", "a", "", presence.Part)
	if !log.has(EventOffline, "acct") {
		t.Fatal("no offline once every nick left")
	}
}
