package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

// Options configures a Service. Zero values select defaults.
type Options struct {
	SessionIdle     time.Duration    // default 7d
	SessionLifetime time.Duration    // default 30d
	Now             func() time.Time // default time.Now (tests inject)
}

// Service is the entry point for all auth operations.
type Service struct {
	db       *store.DB
	idle     time.Duration
	lifetime time.Duration
	now      func() time.Time
	lim      *Limiter // per IP, per (user, IP), per key-IP
	userLim  *Limiter // per user across all IPs: looser, stops distributed guessing
	setupLim *Limiter // setup code (global; the code has ≥80 bits, so this only slows abuse)

	onChange func(kind, id string) // mesh capture hook; nil = none
}

// SetOnChange registers a hook called after every committed write to a
// mesh-replicated row: kind is "account", "role" or "key". Set it before
// serving.
func (s *Service) SetOnChange(f func(kind, id string)) { s.onChange = f }

func (s *Service) changed(kind, id string) {
	if s.onChange != nil {
		s.onChange(kind, id)
	}
}

// New creates a Service backed by db.
func New(db *store.DB, opts Options) *Service {
	if opts.SessionIdle <= 0 {
		opts.SessionIdle = 7 * 24 * time.Hour
	}
	if opts.SessionLifetime <= 0 {
		opts.SessionLifetime = 30 * 24 * time.Hour
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Service{
		db: db, idle: opts.SessionIdle, lifetime: opts.SessionLifetime, now: opts.Now,
		lim:      NewLimiter(5, time.Second, 15*time.Minute, opts.Now),
		userLim:  NewLimiter(50, time.Second, 15*time.Minute, opts.Now),
		setupLim: NewLimiter(20, time.Second, time.Minute, opts.Now),
	}
}

// Limiter exposes the service's failure limiter (shared with other gates).
func (s *Service) Limiter() *Limiter { return s.lim }

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

func msToTime(ms int64) time.Time { return time.UnixMilli(ms) }

func msPtr(v *int64) *time.Time {
	if v == nil {
		return nil
	}
	t := msToTime(*v)
	return &t
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// randBytes returns n bytes from crypto/rand. A failing system RNG is
// unrecoverable for a security service, so it panics rather than risk
// emitting predictable secrets.
func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("auth: crypto/rand failed: " + err.Error())
	}
	return b
}

// randID returns prefix plus n lowercase base32 characters.
func randID(prefix string, n int) string {
	raw := strings.ToLower(b32.EncodeToString(randBytes((n*5 + 7) / 8)))
	return prefix + raw[:n]
}

func randToken() string { return base64.RawURLEncoding.EncodeToString(randBytes(32)) }

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func hexEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// limiterIP normalizes a client address for limiter keys. IPv6 clients are
// keyed by their /64, since one host can trivially rotate addresses inside
// it. Unparseable input is truncated so it can't bloat the limiter map.
func limiterIP(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		if ap, err2 := netip.ParseAddrPort(ip); err2 == nil {
			a = ap.Addr()
		} else {
			if len(ip) > 64 {
				ip = ip[:64]
			}
			return ip
		}
	}
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}
