// Package pace is a token bucket for outbound chat: a burst at once, then a
// steady rate, so adapters stay under each platform's flood limits.
package pace

import (
	"context"
	"sync"
	"time"
)

// Limiter lets burst lines through at once, then perSecond.
type Limiter struct {
	mu        sync.Mutex
	tokens    float64
	burst     float64
	perSecond float64
	last      time.Time
	now       func() time.Time
}

// New returns a full bucket. now is the clock (time.Now outside tests).
func New(burst int, perSecond float64, now func() time.Time) *Limiter {
	return &Limiter{tokens: float64(burst), burst: float64(burst), perSecond: perSecond, last: now(), now: now}
}

// Reserve takes a token and returns how long to wait before using it.
func (l *Limiter) Reserve() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.perSecond)
	l.last = now
	l.tokens--
	if l.tokens >= 0 {
		return 0
	}
	return time.Duration(-l.tokens / l.perSecond * float64(time.Second))
}

// Wait takes a token and sleeps until it can be used. It returns false if ctx
// ends first.
func (l *Limiter) Wait(ctx context.Context) bool {
	d := l.Reserve()
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
