package httpx

import (
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

const (
	maxTrackedIPs = 100_000
	sweepEvery    = time.Minute
)

type bucket struct {
	tokens float64
	last   time.Time
}

// IPRateLimiter is a token-bucket limiter keyed by client IP. IPv6 clients
// are keyed by /64 because a single host usually owns the whole prefix and
// could otherwise mint unlimited identities.
type IPRateLimiter struct {
	rate  float64
	burst float64
	now   func() time.Time

	mu        sync.Mutex
	buckets   map[netip.Addr]*bucket
	lastSweep time.Time
}

// NewIPRateLimiter allows perSecond sustained requests per IP with the given
// burst. Non-positive burst is treated as 1.
func NewIPRateLimiter(perSecond float64, burst int) *IPRateLimiter {
	if burst < 1 {
		burst = 1
	}
	return &IPRateLimiter{rate: perSecond, burst: float64(burst), now: time.Now, buckets: make(map[netip.Addr]*bucket)}
}

func limiterKey(ip netip.Addr) netip.Addr {
	ip = normalizeAddr(ip)
	if ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.Addr()
		}
	}
	return ip
}

// Allow consumes a token for ip, reporting whether the request may proceed.
// The zero Addr (unknown client) shares one bucket.
func (l *IPRateLimiter) Allow(ip netip.Addr) bool {
	key := limiterKey(ip)
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.lastSweep) >= sweepEvery {
		l.sweepLocked(now)
	}
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxTrackedIPs {
			l.sweepLocked(now)
		}
		if len(l.buckets) >= maxTrackedIPs {
			// Still full of active entries (a flood of distinct IPs): evict an
			// arbitrary one rather than refuse new clients outright.
			for k := range l.buckets {
				delete(l.buckets, k)
				break
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	} else if el := now.Sub(b.last); el > 0 {
		b.tokens = math.Min(l.burst, b.tokens+el.Seconds()*l.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}

// sweepLocked drops buckets that have been idle long enough to be full again,
// since a full bucket is indistinguishable from a new one.
func (l *IPRateLimiter) sweepLocked(now time.Time) {
	l.lastSweep = now
	idle := time.Minute
	if l.rate > 0 {
		if refill := time.Duration(l.burst / l.rate * float64(time.Second)); refill > idle {
			idle = refill
		}
	}
	for k, b := range l.buckets {
		if now.Sub(b.last) > idle {
			delete(l.buckets, k)
		}
	}
}

// Middleware rejects over-limit requests with 429 "rate_limited" and a
// Retry-After header. It keys on Info(r).ClientIP.
func (l *IPRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.Allow(Info(r).ClientIP) {
			retry := 1
			if l.rate > 0 {
				retry = int(math.Ceil(1 / l.rate))
			}
			w.Header().Set("Retry-After", strconv.Itoa(max(retry, 1)))
			WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		next.ServeHTTP(w, r)
	})
}
