package auth

import (
	"sync"
	"time"
)

const (
	limiterIdle       = time.Hour
	limiterMaxEntries = 100_000
)

// Limiter applies exponential backoff per key after a number of free
// failures. It lives in memory only: a restart forgives, which is acceptable
// because lockouts exist to slow online guessing, not as an audit trail.
type Limiter struct {
	mu    sync.Mutex
	free  int
	base  time.Duration
	max   time.Duration
	now   func() time.Time
	items map[string]*limEntry
	calls int
}

type limEntry struct {
	fails     int
	lockUntil time.Time
	last      time.Time
}

// NewLimiter creates a limiter allowing `free` failures before locking for
// base*2^(n-free), capped at max. now may be nil for time.Now.
func NewLimiter(free int, base, max time.Duration, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{free: free, base: base, max: max, now: now, items: map[string]*limEntry{}}
}

// Check reports whether key may attempt now; if not, how long to wait.
func (l *Limiter) Check(key string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.items[key]
	if e == nil {
		return 0, true
	}
	now := l.now()
	if now.Sub(e.last) > limiterIdle {
		delete(l.items, key)
		return 0, true
	}
	if now.Before(e.lockUntil) {
		return e.lockUntil.Sub(now), false
	}
	return 0, true
}

// Fail records a failure for key and locks it once past the free budget.
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.calls++
	if l.calls%256 == 0 {
		for k, v := range l.items {
			if now.Sub(v.last) > limiterIdle {
				delete(l.items, k)
			}
		}
	}
	e := l.items[key]
	if e == nil || now.Sub(e.last) > limiterIdle {
		if e == nil && len(l.items) >= limiterMaxEntries {
			// Sweep expired entries first; if still full, evict the stalest entry.
			var oldestKey string
			var oldestTime time.Time
			for k, v := range l.items {
				if now.Sub(v.last) > limiterIdle {
					delete(l.items, k)
					continue
				}
				if oldestKey == "" || v.last.Before(oldestTime) {
					oldestKey, oldestTime = k, v.last
				}
			}
			if len(l.items) >= limiterMaxEntries && oldestKey != "" {
				delete(l.items, oldestKey)
			}
		}
		e = &limEntry{}
		l.items[key] = e
	}
	e.fails++
	e.last = now
	if e.fails > l.free {
		e.lockUntil = now.Add(l.backoff(e.fails - l.free))
	}
}

// backoff returns base*2^(n-1), saturating at max without overflow.
func (l *Limiter) backoff(n int) time.Duration {
	d := l.base
	for i := 1; i < n; i++ {
		if d >= l.max || d > l.max/2 {
			return l.max
		}
		d *= 2
	}
	if d > l.max {
		return l.max
	}
	return d
}

// Success clears the failure history for key.
func (l *Limiter) Success(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.items, key)
}

// size reports the number of tracked keys (tests).
func (l *Limiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}
