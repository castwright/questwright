package live

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
	}
}

// asked says whether s has a reading going on, with another lined up behind it if
// next is true.
func (s *shared[T]) asked(next bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reading && (s.next != nil) == next
}

func TestSharedReading(t *testing.T) {
	var s shared[int64]
	var reads atomic.Int64
	gate := make(chan struct{})
	read := func(context.Context) (int64, error) {
		n := reads.Add(1)
		<-gate
		return n, nil
	}
	first := make(chan int64, 1)
	go func() { v, _ := s.get(t.Context(), read); first <- v }()
	eventually(t, func() bool { return reads.Load() == 1 })

	// The first reading began before any of these asked, so it isn't theirs.
	const crowd = 50
	var wg sync.WaitGroup
	got := make([]int64, crowd)
	for i := range crowd {
		wg.Go(func() { got[i], _ = s.get(t.Context(), read) })
	}
	eventually(t, func() bool { return s.asked(true) })

	// Someone who leaves doesn't wait, or stop it for the rest.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.get(gone, read); !errors.Is(err, context.Canceled) {
		t.Errorf("leaving got %v", err)
	}
	close(gate)
	wg.Wait()
	if v := <-first; v != 1 {
		t.Errorf("the first got reading %d", v)
	}
	for _, v := range got {
		if v < 2 {
			t.Fatalf("got reading %d, from before they asked", v)
		}
	}
	eventually(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return !s.reading })

	before := reads.Load()
	if v, _ := s.get(t.Context(), read); v != before+1 {
		t.Errorf("later got reading %d, want a new one", v)
	}
}

// One lined up behind another does what its own caller asked for.
func TestSharedReadingIsYours(t *testing.T) {
	var s shared[string]
	gate := make(chan struct{})
	says := func(what string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { <-gate; return what, nil }
	}
	first := make(chan string, 1)
	go func() { v, _ := s.get(t.Context(), says("theirs")); first <- v }()
	eventually(t, func() bool { return s.asked(false) })
	second := make(chan string, 1)
	go func() { v, _ := s.get(t.Context(), says("mine")); second <- v }()
	eventually(t, func() bool { return s.asked(true) })
	close(gate)
	if a, b := <-first, <-second; a != "theirs" || b != "mine" {
		t.Errorf("got %q and %q", a, b)
	}
}

func TestSharedReadingFails(t *testing.T) {
	var s shared[int]
	if _, err := s.get(t.Context(), func(context.Context) (int, error) { panic("no") }); err == nil {
		t.Error("a panic is no error")
	}
	if v, err := s.get(t.Context(), func(context.Context) (int, error) { return 7, nil }); v != 7 || err != nil {
		t.Errorf("after a panic: %d, %v", v, err)
	}
}

// slowStore holds the map's first read until it's let go, and counts them.
type slowStore struct {
	store.Store
	reads atomic.Int64
	gate  chan struct{}
}

func (s *slowStore) ZTop(ctx context.Context, key string, n int) ([]store.Entry, error) {
	s.reads.Add(1)
	<-s.gate
	return s.Store.ZTop(ctx, key, n)
}

// However many pages ask at once, the world is only read for the first and once
// more for the rest.
func TestCrowdSharesTheWorld(t *testing.T) {
	st := &slowStore{gate: make(chan struct{})}
	r := newRig(t, func(c *Config) { st.Store = c.Store; c.Store = st })
	for path, waiting := range map[string]func(bool) bool{"/api/world": r.api.worlds.asked, "/api/boards": r.api.tops.asked} {
		gate := make(chan struct{})
		st.gate = gate
		open := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(open) // or a failure would hang on what's still reading
		st.reads.Store(0)
		var wg sync.WaitGroup
		var ok atomic.Int64
		ask := func() {
			resp, err := http.Get(r.srv.URL + path)
			if err != nil {
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ok.Add(1)
			}
		}
		wg.Go(ask)
		eventually(t, func() bool { return st.reads.Load() == 1 })
		for range 30 {
			wg.Go(ask)
		}
		eventually(t, func() bool { return waiting(true) })
		time.Sleep(100 * time.Millisecond) // for the rest of them to get here
		open()
		wg.Wait()
		if ok.Load() != 31 {
			t.Errorf("%s: %d of 31 got an answer", path, ok.Load())
		}
		if n := st.reads.Load(); n < 2 || n > 15 { // 2, unless some still got here late
			t.Errorf("%s: read %d times for 31 requests", path, n)
		}
	}
}
