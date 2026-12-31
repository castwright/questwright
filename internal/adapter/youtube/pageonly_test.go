package youtube

import (
	"testing"
	"time"

	"github.com/castwright/questwright/game"
)

func paid(id, author, name string, at time.Time, micros, currency string, tier int) map[string]any {
	return map[string]any{"id": id, "snippet": map[string]any{
		"createdAt": at.Format("2006-01-02T15:04:05.000-07:00"), "amountMicros": micros, "currency": currency, "messageType": tier,
		"supporterDetails": map[string]string{"channelId": author, "displayName": name},
	}}
}

// pay puts a Super Chat at the top of the channel's list.
func (f *fakeYouTube) pay(p map[string]any) {
	f.set(func(f *fakeYouTube) { f.paid = append([]map[string]any{p}, f.paid...) })
}

func (f *fakeYouTube) paidLooks() (n int) {
	f.set(func(f *fakeYouTube) { n = f.paidAsked })
	return n
}

// A page-only channel goes live and off without its chat being read or written
// in, and Super Chats sent since we came count, once.
func TestPageOnly(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	now := time.Now()
	f.set(func(f *fakeYouTube) { f.live = true })
	f.pay(paid("old", "UCold", "Old Timer", now.Add(-time.Hour), "5000000", "USD", 3))
	hub := streamerHub()
	hub.pageOnly = true
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	waitFor(t, "a first look", func() bool { return f.paidLooks() > 1 })
	a.Say("youtube", "UCstreamer", "hello")
	f.say(text("UCviewer", "Ann", "!rpg"))
	f.pay(paid("a", "UCann", "@Ann B", now.Add(time.Second), "2500000", "USD", 2))
	f.pay(paid("b", "UCbo", "Bo", now.Add(2*time.Second), "90000000", "SEK", 3))
	waitFor(t, "both Super Chats", func() bool { _, ev := hub.snapshot(); return len(ev) >= 2 })
	looks := f.paidLooks()
	waitFor(t, "more looks", func() bool { return f.paidLooks() > looks+3 })

	lines, ev := hub.snapshot()
	want := []game.StreamEvent{
		{Kind: game.SuperChat, Channel: "UCstreamer", Actor: "Ann_B", Account: "UCann", Count: 1, Amount: 250},
		{Kind: game.SuperChat, Channel: "UCstreamer", Actor: "Bo", Account: "UCbo", Count: 1, Amount: 500},
	}
	if len(ev) != 2 || ev[0] != want[0] || ev[1] != want[1] {
		t.Errorf("events = %+v; want %+v", ev, want)
	}
	if len(lines) != 0 || f.pages() != 0 || f.get(func(f *fakeYouTube) bool { return len(f.inserted) > 0 }) {
		t.Errorf("%d lines, %d chat reads, replies %q; want its chat left alone", len(lines), f.pages(), f.inserted)
	}
	f.set(func(f *fakeYouTube) { f.live = false })
	waitFor(t, "off", func() bool { return hub.lastLive() == "UCstreamer:false" })
}

// The list of Super Chats not working doesn't stop us following the stream. When it
// comes back, what was already in it still isn't new.
func TestPageOnlyWithoutSuperChats(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live, f.noPaid = true, true })
	f.pay(paid("old", "UCold", "Old Timer", time.Now().Add(-time.Hour), "5000000", "USD", 3))
	hub := streamerHub()
	hub.pageOnly = true
	start(t, f, hub, onlyWhenTold)
	waitFor(t, "a few looks", func() bool { return f.paidLooks() > 3 })
	if hub.lastLive() != "UCstreamer:true" {
		t.Errorf("last status %s", hub.lastLive())
	}
	f.set(func(f *fakeYouTube) { f.noPaid = false })
	looks := f.paidLooks()
	waitFor(t, "more looks", func() bool { return f.paidLooks() > looks+2 })
	if _, ev := hub.snapshot(); len(ev) != 0 {
		t.Errorf("events = %+v from before we came", ev)
	}
	f.set(func(f *fakeYouTube) { f.live = false })
	waitFor(t, "off", func() bool { return hub.lastLive() == "UCstreamer:false" })
}

// Keeping the bot out in the middle of a stream carries on from the last chat
// read: no Super Chat is lost or counted twice.
func TestPageOnlyMidStream(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "reading", func() bool { return f.pages() > 1 })
	counted := paid("a", "UCann", "Ann", time.Now().Add(-time.Second), "2500000", "USD", 2)
	hub.mu.Lock()
	hub.pageOnly = true
	hub.mu.Unlock()
	f.pay(counted)
	f.pay(paid("b", "UCbo", "Bo", time.Now().Add(time.Second), "1000000", "USD", 1))
	a.Rebind("UCstreamer")
	waitFor(t, "a Super Chat", func() bool { _, ev := hub.snapshot(); return len(ev) > 0 })
	looks := f.paidLooks()
	waitFor(t, "more looks", func() bool { return f.paidLooks() > looks+2 })
	if _, ev := hub.snapshot(); len(ev) != 1 || ev[0].Account != "UCbo" {
		t.Errorf("events = %+v; want only the one since the last read", ev)
	}
	if hub.lastLive() != "UCstreamer:true" {
		t.Errorf("last status %s", hub.lastLive())
	}
}

// Super Chats keep counting when there's too little quota left to read chat.
func TestSuperChatsWithoutReads(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	a.quota.mu.Lock()
	a.quota.used = a.quota.readMax()
	a.quota.mu.Unlock()
	waitFor(t, "a look", func() bool { return f.paidLooks() > 0 })
	f.pay(paid("a", "UCann", "Ann", time.Now().Add(time.Second), "1000000", "USD", 1))
	waitFor(t, "a Super Chat", func() bool { _, ev := hub.snapshot(); return len(ev) == 1 })
}

func TestFollowGap(t *testing.T) {
	q, _ := testQuota(10_000, "2026-12-31T08:00:00Z")
	q.followingOne(1)
	if g := q.followGap(); g > time.Minute {
		t.Errorf("one broadcast waits %s, want no more than a minute", g)
	}
	q.followingOne(49)
	if g := q.followGap(); g != maxReadGap {
		t.Errorf("fifty wait %s, want %s", g, maxReadGap)
	}
}
