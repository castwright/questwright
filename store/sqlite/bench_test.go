package sqlite

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/store"
)

type mute struct{}

func (mute) Say(_, _, _ string)    {}
func (mute) Action(_, _, _ string) {}

// BenchmarkTick is one game tick with 300 heroes online, on each store. Set
// QUESTWRIGHT_TEST_REDIS to a disposable server to measure a real Redis too.
func BenchmarkTick(b *testing.B) {
	const heroes = 300
	redis := func(addr string) func(*testing.B) store.Store {
		return func(*testing.B) store.Store {
			return store.NewRedis(addr, "", fmt.Sprintf("bench:%d:", time.Now().UnixNano()))
		}
	}
	type backend struct {
		name string
		open func(*testing.B) store.Store
	}
	backends := []backend{
		{"memory", func(*testing.B) store.Store { return store.NewMem() }},
		{"sqlite", func(b *testing.B) store.Store {
			s, err := Open(filepath.Join(b.TempDir(), "q.db"))
			if err != nil {
				b.Fatal(err)
			}
			return s
		}},
		{"miniredis", func(b *testing.B) store.Store { return redis(miniredis.RunT(b).Addr())(b) }},
	}
	if addr := os.Getenv("QUESTWRIGHT_TEST_REDIS"); addr != "" {
		backends = append(backends, backend{"redis", redis(addr)})
	}
	for _, be := range backends {
		b.Run(be.name, func(b *testing.B) {
			base := be.open(b)
			defer base.Close()
			m := game.New(store.Scoped(base, store.DefaultWorld), mute{}, nil,
				10*time.Second, 2*time.Minute, 6*time.Hour, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
			for i := range heroes {
				m.Handle(chat.Message{Network: "tw", Channel: "#c", Nick: fmt.Sprintf("hero%d", i), Text: "!rpg"})
			}
			for b.Loop() {
				m.Tick()
			}
		})
	}
}
