package studio

import (
	"io"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/store"
)

// A grant that couldn't be crossed off, because another change took too long, is
// tried again later.
func TestGrantIsTriedAgainAfterALongTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := New(t.Context(), Config{Store: store.NewMem(), Key: make([]byte, 32), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.owe(Channel{Platform: "twitch", ID: "1"}, connections.Token{})
		if err != nil {
			t.Fatal(err)
		}
		s.st.Owed = []owed{w}
		all := func(owed) bool { return true }
		ws := s.owing(all)
		if len(ws) != 1 || len(s.owing(all)) != 0 {
			t.Fatal("it should be taken once")
		}
		free, err := s.lock(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			time.Sleep(changeTimeout + time.Second)
			free()
		}()
		s.cancel(t.Context(), ws)
		time.Sleep(2 * time.Second)
		if len(s.owing(all)) != 1 {
			t.Error("nobody can try it again")
		}
	})
}
