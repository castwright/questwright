package game

import (
	"context"
	"testing"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
)

func TestRecheckMovesOnlyWhoeverLeft(t *testing.T) {
	ctx := context.Background()
	for _, hasHero := range []bool{false, true} {
		m, _, st := newMgr()
		on := map[string]string{"bob": "acct", "bobd": "acct", "carol": "net|carol"}
		m.resolve = func(_, _, nick string) string { return on[nick] }
		for _, nick := range []string{"bob", "bobd", "carol"} {
			enrollOnline(m, nick)
		}
		m.PresentHero("acct", "net", "#chan")
		m.OnNick(event.Event{Kind: event.Nick, Network: "net", Nick: "bob", Text: "bob_away"}) // still on acct
		if hasHero {
			m.enroll(ctx, "net|bobd")
		}
		_ = st.HSet(ctx, sheetKey("acct"), "ttl", 500)

		on["bobd"] = "net|bobd" // unlinked
		m.Recheck("acct")

		p, here := m.onlinePlayer("net", "bobd", "")
		if here != hasHero || here && p.key != "net|bobd" {
			t.Errorf("own hero %v: bobd is online %v, as %q", hasHero, here, p.key)
		}
		if p, _ := m.onlinePlayer("net", "bob_away", ""); p.key != "acct" {
			t.Errorf("bob stayed, but is %q", p.key)
		}
		if p, _ := m.onlinePlayer("net", "carol", ""); p.key != "net|carol" {
			t.Errorf("carol is %q", p.key)
		}
		if !m.IsOnline("acct") {
			t.Error("the account's hero went offline")
		}
		m.Handle(chat.Message{Network: "net", Channel: "#chan", Nick: "bobd", Text: "talking"})
		if s, _ := st.HGetAll(ctx, sheetKey("acct")); s["ttl"] != 500 {
			t.Errorf("the account paid for what bobd did: ttl %d", s["ttl"])
		}
	}
}

func TestRecheckTakesAHeroNobodyElseHasOffline(t *testing.T) {
	m, _, _ := newMgr()
	key := "acct"
	m.resolve = func(_, _, _ string) string { return key }
	enrollOnline(m, "bob")
	var log []Event
	m.SetPublisher(func(e Event) { log = append(log, e) })
	key = "net|bob"
	m.Recheck("acct")
	if m.IsOnline("acct") || len(log) != 1 || log[0].Kind != EventOffline || log[0].Hero != "acct" {
		t.Errorf("online %v; published %+v", m.IsOnline("acct"), log)
	}
}
