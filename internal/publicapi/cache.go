package publicapi

import (
	"errors"
	"sync"
	"time"
)

// cache keeps answers for ttl, max of them at most. Callers that ask for the
// same thing at once share one build.
type cache[K comparable, V any] struct {
	ttl time.Duration
	max int

	mu    sync.Mutex
	m     map[K]*cached[V]
	swept time.Time
}

type cached[V any] struct {
	at   time.Time
	once sync.Once
	v    V
	err  error
}

var errUnbuilt = errors.New("building the answer failed")

// get returns the answer for k, building it if there's no fresh one. Failures
// aren't kept.
func (c *cache[K, V]) get(k K, now time.Time, build func() (V, error)) (V, error) {
	e := c.entry(k, now)
	e.once.Do(func() {
		e.err = errUnbuilt // what anyone waiting gets if build panics
		e.v, e.err = build()
	})
	if e.err != nil {
		c.mu.Lock()
		if c.m[k] == e {
			delete(c.m, k)
		}
		c.mu.Unlock()
	}
	return e.v, e.err
}

func (c *cache[K, V]) entry(k K, now time.Time) *cached[V] {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[k]; e != nil && c.fresh(e, now) {
		return e
	}
	if c.m == nil {
		c.m = map[K]*cached[V]{}
	}
	if age := now.Sub(c.swept); age >= c.ttl || age < 0 {
		c.swept = now
		for old, e := range c.m {
			if !c.fresh(e, now) {
				delete(c.m, old)
			}
		}
	}
	e := &cached[V]{at: now}
	if _, had := c.m[k]; had || len(c.m) < c.max {
		c.m[k] = e
	}
	return e // when full, this one just isn't kept
}

func (c *cache[K, V]) fresh(e *cached[V], now time.Time) bool {
	age := now.Sub(e.at)
	return age >= 0 && age < c.ttl
}
