package live

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"
)

// readTime is how long one shared reading may take.
const readTime = 10 * time.Second

// shared reads something once for everybody who asks at the same time. What you
// get was always read after you asked, so it's as fresh as reading it yourself,
// and there's only ever one reading going on. The zero value is ready to use.
type shared[T any] struct {
	mu      sync.Mutex
	reading bool
	next    *reading[T] // for whoever asked since the one going on began
}

type reading[T any] struct {
	read func(context.Context) (T, error)
	done chan struct{} // closed once val and err are set
	val  T
	err  error
}

// get returns what read does. Callers share the value, so they mustn't change it.
func (s *shared[T]) get(ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	s.mu.Lock()
	r := s.next
	if r == nil {
		r = &reading[T]{read: read, done: make(chan struct{})}
		if s.reading {
			s.next = r
		} else {
			s.reading = true
			go s.run(r)
		}
	}
	s.mu.Unlock()
	select {
	case <-r.done:
		return r.val, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// run does r, then whatever was asked for meanwhile.
func (s *shared[T]) run(r *reading[T]) {
	for r != nil {
		r.val, r.err = guarded(r.read)
		close(r.done)
		s.mu.Lock()
		r, s.next = s.next, nil
		s.reading = r != nil
		s.mu.Unlock()
	}
}

// guarded turns a panic into an error. The HTTP server does as much for a handler,
// but this isn't running in one. Nor does it stop when whoever asked first leaves.
func guarded[T any](read func(context.Context) (T, error)) (val T, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), readTime)
	defer cancel()
	return read(ctx)
}
