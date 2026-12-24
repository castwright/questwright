package live

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
)

// Every tick says where everyone online is, by public ID, and isn't kept.
func TestStreamMoves(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.enroll("bob")
	_, frames := r.stream(t, nil)
	r.subscribed(t, 1)
	r.g.Tick() // the first tick puts them on the map
	f := waitFor(t, frames, "moves", 2*time.Second)
	var got struct {
		Secs   float64
		Heroes []struct {
			Key  string
			X, Y int
		}
	}
	if err := json.Unmarshal([]byte(f.data), &got); err != nil {
		t.Fatal(err)
	}
	if got.Secs != 1 || len(got.Heroes) != 2 {
		t.Fatalf("moves = %s", f.data)
	}
	ids := map[string]bool{r.id("net|alice"): true, r.id("net|bob"): true}
	for _, h := range got.Heroes {
		if !ids[h.Key] || h.X < 1 || h.Y < 1 {
			t.Errorf("moves has %+v", h)
		}
	}
	if strings.Contains(f.data, "net|") {
		t.Error("a hero's key is private")
	}
	r.api.mu.Lock()
	defer r.api.mu.Unlock()
	for _, k := range r.api.ring {
		if k.event == "moves" {
			t.Error("moves was kept for resume")
		}
	}
}

// The online list has what it takes to draw someone.
func TestOnlineHasFigures(t *testing.T) {
	r := newRig(t, nil)
	r.enroll("alice")
	r.g.Handle(chat.Message{Network: "net", Channel: "#chan", Nick: "alice", Text: "!rpg class wizard"})
	r.g.Tick() // onto the map
	// A monster can down a hero, who then can't level that tick.
	for range 100 {
		if c, _ := game.ReadFigure(context.Background(), r.api.c.Store, "net|alice"); c.Level > 0 {
			break
		}
		r.g.Tick()
	}
	var w struct {
		Online []struct {
			Key, Class string
			Level      int64
			X, Y       int
		}
	}
	if err := json.NewDecoder(r.get(t, "/api/world", "").Body).Decode(&w); err != nil {
		t.Fatal(err)
	}
	if len(w.Online) != 1 || w.Online[0].Key != r.id("net|alice") || w.Online[0].Class != "wizard" || w.Online[0].Level < 1 || w.Online[0].X < 1 {
		t.Errorf("online = %+v", w.Online)
	}
}
