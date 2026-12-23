package game

import (
	"context"
	"testing"
	"time"

	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/presence"
)

// A channel join through the presence source brings an enrolled idler back
// online.
func TestJoinThroughChannelSourceOnlines(t *testing.T) {
	m, _, _ := newMgr()
	m.Handle(chanMsg("alice", "!rpg"))
	m.Absent("net", "alice", "", presence.Timeout)
	if _, ok := m.onlinePlayer("net", "alice", ""); ok {
		t.Fatal("alice should be offline after going absent")
	}
	channelSource(m).Emit(event.Event{Kind: event.Join, Network: "net", Channel: "#chan", Nick: "alice"})
	if _, ok := m.onlinePlayer("net", "alice", ""); !ok {
		t.Fatal("a join should bring alice back online")
	}
}

// Going quiet under the chat-activity source takes a hero offline with no
// penalty and leaves an active quest alone.
func TestActivityTimeoutIsPenaltyFree(t *testing.T) {
	m, _, st := newMgr()
	ctx := context.Background()
	enrollOnline(m, "alice")
	enrollOnline(m, "bob")
	m.startQuest(ctx)
	if m.quest == nil {
		t.Fatal("expected a quest")
	}

	now := time.Unix(0, 0)
	act := presence.NewActivity(10*time.Minute, func() time.Time { return now })
	defer act.Attach(m)()
	act.Observe(chanMsg("alice", "hi")) // present again; already online
	st.HSet(ctx, sheetKey("net|alice"), "ttl", 1000)

	now = now.Add(10 * time.Minute)
	act.Sweep()
	if _, ok := m.onlinePlayer("net", "alice", ""); ok {
		t.Fatal("alice should be offline after a window of silence")
	}
	if s, _ := st.HGetAll(ctx, sheetKey("net|alice")); s["ttl"] != 1000 {
		t.Fatalf("timeout penalized alice: ttl = %d; want 1000", s["ttl"])
	}
	if m.quest == nil {
		t.Fatal("a timeout must not ruin the quest")
	}
}
