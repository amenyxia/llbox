package httpx

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/history"
)

// RequestInfo describes the current request as resolved by WithRequestInfo.
type RequestInfo struct {
	ClientIP           netip.Addr
	Scheme, Host, Port string // Port = "llbox" | "gateway" | "mesh"
	Start              time.Time
}

// reqState is the mutable per-request record shared through the context.
// Handlers deep in the stack call SetActor/SetOp/SetSummary on it and
// WithHistory reads it once the handler returns.
type reqState struct {
	mu                            sync.Mutex
	info                          RequestInfo
	infoSet                       bool
	actorKind, actorID, actorName string
	operation, target, summary    string
	path                          string // history path override
}

type ctxKey struct{}

func stateFrom(r *http.Request) *reqState {
	s, _ := r.Context().Value(ctxKey{}).(*reqState)
	return s
}

// ensureState returns the request's state, installing a fresh one in the
// returned request if absent. This is what makes WithRequestInfo and
// WithHistory tolerant of either nesting order.
func ensureState(r *http.Request) (*reqState, *http.Request) {
	if s := stateFrom(r); s != nil {
		return s, r
	}
	s := &reqState{}
	return s, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s))
}

// WithRequestInfo resolves the client identity via c and stores a mutable
// request record in the context. Middleware order: WithRequestInfo must be
// outermost, then WithHistory, then everything else (see Chain). If
// WithHistory happens to be outer, it creates the record itself and this
// middleware fills it in, so history is still correct, but AllowCIDRs and
// friends must sit inside WithRequestInfo to see the client IP.
func WithRequestInfo(c *ClientIP, port string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, r := ensureState(r)
			ip, scheme, host := c.Resolve(r)
			s.mu.Lock()
			if !s.infoSet {
				s.info.Start = time.Now()
			}
			s.info.ClientIP, s.info.Scheme, s.info.Host, s.info.Port = ip, scheme, host, port
			s.infoSet = true
			s.mu.Unlock()
			next.ServeHTTP(w, r)
		})
	}
}

// Info returns the request's resolved info. It never returns nil: without
// WithRequestInfo it falls back to the raw peer address and no trust in
// forwarding headers.
func Info(r *http.Request) *RequestInfo {
	if s := stateFrom(r); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.infoSet {
			cp := s.info
			return &cp
		}
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return &RequestInfo{ClientIP: peerAddr(r), Scheme: scheme, Host: r.Host}
}

// SetActor records who made the request (kind: anonymous|account|key|node).
// It is a no-op when no history state is in the context.
func SetActor(r *http.Request, kind, id, name string) {
	if s := stateFrom(r); s != nil {
		s.mu.Lock()
		s.actorKind, s.actorID, s.actorName = kind, id, name
		s.mu.Unlock()
	}
}

// SetOp records the logical operation (e.g. "model.load") and its target.
func SetOp(r *http.Request, operation, target string) {
	if s := stateFrom(r); s != nil {
		s.mu.Lock()
		s.operation, s.target = operation, target
		s.mu.Unlock()
	}
}

// SetPath replaces the path stored in the request history. Routes whose
// path carries a credential (share tokens) use it to keep that out of the log.
func SetPath(r *http.Request, path string) {
	if s := stateFrom(r); s != nil {
		s.mu.Lock()
		s.path = path
		s.mu.Unlock()
	}
}

// SetSummary records a short human-readable description of what changed.
func SetSummary(r *http.Request, summary string) {
	if s := stateFrom(r); s != nil {
		s.mu.Lock()
		s.summary = summary
		s.mu.Unlock()
	}
}

// Recorder receives finished-request entries.
type Recorder interface{ Record(history.Entry) }

// statusWriter captures the response status while staying transparent to
// http.ResponseController (via Unwrap) and the optional Flusher/Hijacker
// interfaces used by SSE and websockets.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	// Informational 1xx (except 101) are interim; the real status follows.
	if w.status == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush implements http.Flusher.
func (w *statusWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack implements http.Hijacker (websocket upgrades).
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil && w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}

// WithHistory records every request that skip does not exclude (skip may be
// nil) after its handler returns. Place it directly inside WithRequestInfo.
// The path is stored without the query string, which may carry secrets.
func WithHistory(rec Recorder, skip func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rec == nil || (skip != nil && skip(r)) {
				next.ServeHTTP(w, r)
				return
			}
			s, r := ensureState(r)
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w}
			defer func() {
				p := recover()
				status := sw.status
				if status == 0 {
					status = http.StatusOK
					if p != nil {
						status = http.StatusInternalServerError
					}
				}
				rec.Record(buildEntry(s, r, start, status))
				if p != nil {
					panic(p) // let net/http's own recovery log and close the connection
				}
			}()
			next.ServeHTTP(sw, r)
		})
	}
}

func buildEntry(s *reqState, r *http.Request, start time.Time, status int) history.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	ip := s.info.ClientIP
	if !s.infoSet {
		ip = peerAddr(r)
	}
	e := history.Entry{
		TS:        start,
		Port:      s.info.Port,
		ActorKind: s.actorKind,
		ActorID:   s.actorID,
		ActorName: s.actorName,
		Method:    r.Method,
		Path:      r.URL.Path,
		Operation: s.operation,
		Target:    s.target,
		Status:    status,
		Duration:  time.Since(start),
		Summary:   s.summary,
	}
	if s.path != "" {
		e.Path = s.path
	}
	if e.ActorKind == "" {
		e.ActorKind = "anonymous"
	}
	if ip.IsValid() {
		e.IP = ip.String()
	}
	return e
}
