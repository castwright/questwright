package store_test

import (
	"context"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/store"
)

// wire passes everything on to a Redis, until told to lose a reply.
type wire struct {
	net.Listener
	redis string

	hang bool // a lost reply leaves the connection open

	mu    sync.Mutex
	lose  string // the next command with this in it gets no reply
	conns []net.Conn
}

func newWire(t *testing.T, redis string) *wire {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w := &wire{Listener: ln, redis: redis}
	t.Cleanup(func() { _ = ln.Close(); w.drop() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go w.serve(c)
		}
	}()
	return w
}

func (w *wire) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	up, err := net.Dial("tcp", w.redis)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	w.mu.Lock()
	w.conns = append(w.conns, c)
	w.mu.Unlock()
	var lost atomic.Bool
	go func() {
		defer func() { _ = up.Close() }()
		in := make([]byte, 4096)
		for {
			n, err := c.Read(in)
			if err != nil {
				return
			}
			w.mu.Lock()
			if w.lose != "" && strings.Contains(strings.ToLower(string(in[:n])), w.lose) {
				w.lose = ""
				lost.Store(true)
			}
			w.mu.Unlock()
			if _, err := up.Write(in[:n]); err != nil {
				return
			}
		}
	}()
	out := make([]byte, 4096)
	for {
		n, err := up.Read(out)
		if err != nil {
			return
		}
		if !lost.Load() {
			if _, err := c.Write(out[:n]); err != nil {
				return
			}
			continue
		}
		if w.hang {
			_, _ = up.Read(out) // until the client gives up
		}
		return
	}
}

// drop closes every connection, as a restarting Redis does.
func (w *wire) drop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.conns {
		_ = c.Close()
	}
	w.conns = nil
}

var adds = map[string]func(context.Context, store.Store) (int64, error){
	"incrby":  func(ctx context.Context, s store.Store) (int64, error) { return s.Incr(ctx, "n", 50) },
	"hincrby": func(ctx context.Context, s store.Store) (int64, error) { return s.HIncr(ctx, "h", "gold", 50) },
	"zincrby": func(ctx context.Context, s store.Store) (int64, error) { return s.ZIncr(ctx, "z", "bob", 50) },
}

// Redis did the work, but the reply never came. That's an error: doing it again
// would count it twice.
func TestLostReplyCountsOnce(t *testing.T) {
	for cmd, add := range adds {
		t.Run(cmd, func(t *testing.T) {
			ctx := context.Background()
			w := newWire(t, miniredis.RunT(t).Addr())
			s := store.NewRedis(w.Addr().String(), "", "")
			defer func() { _ = s.Close() }()
			if n, err := add(ctx, s); n != 50 || err != nil {
				t.Fatalf("add = %d, %v; want 50", n, err)
			}
			w.mu.Lock()
			w.lose = cmd
			w.mu.Unlock()
			if n, err := add(ctx, s); err == nil {
				t.Errorf("add said %d with its reply lost; want an error", n)
			}
			if n, err := add(ctx, s); n != 150 || err != nil {
				t.Errorf("then add = %d, %v; want 150: three of them", n, err)
			}
		})
	}
}

// A connection that closed while nobody was using it costs nothing.
func TestAddsAfterRedisHungUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("go-redis can't tell there, so the first add is an error: better than adding twice")
	}
	for cmd, add := range adds {
		t.Run(cmd, func(t *testing.T) {
			ctx := context.Background()
			w := newWire(t, miniredis.RunT(t).Addr())
			s := store.NewRedis(w.Addr().String(), "", "")
			defer func() { _ = s.Close() }()
			if _, err := add(ctx, s); err != nil {
				t.Fatal(err)
			}
			w.drop()
			time.Sleep(50 * time.Millisecond) // for the news to arrive
			if n, err := add(ctx, s); n != 100 || err != nil {
				t.Errorf("add = %d, %v; want 100", n, err)
			}
		})
	}
}

// A Redis that's gone quiet doesn't hold the game for longer than opTimeout.
func TestQuietRedisTimesOut(t *testing.T) {
	t.Parallel()
	w := newWire(t, miniredis.RunT(t).Addr())
	w.lose, w.hang = "hincrby", true
	s := store.NewRedis(w.Addr().String(), "", "")
	defer func() { _ = s.Close() }()
	start := time.Now()
	if n, err := s.HIncr(context.Background(), "h", "gold", 50); err == nil {
		t.Errorf("HIncr said %d; want an error", n)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("gave up after %v; want 3s", took)
	}
}
