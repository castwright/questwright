package irc

import (
	"sync"
	"time"
)

// limiter is a token bucket: burst lines at once, then perSecond.
type limiter struct {
	mu        sync.Mutex
	tokens    float64
	burst     float64
	perSecond float64
	last      time.Time
	now       func() time.Time
}

func newLimiter(burst int, perSecond float64, now func() time.Time) *limiter {
	return &limiter{tokens: float64(burst), burst: float64(burst), perSecond: perSecond, last: now(), now: now}
}

// reserve takes a token and returns how long to wait before using it.
func (l *limiter) reserve() time.Duration {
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
