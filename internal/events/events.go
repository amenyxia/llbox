// Package events is a small in-process publish/subscribe broker with a
// Server-Sent Events endpoint. Slow consumers are cut off (and told to
// resync) rather than allowed to block publishers or grow memory.
package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// MaxSubscribers bounds concurrent subscriptions so a client opening streams
// in a loop cannot exhaust memory.
const MaxSubscribers = 256

const defaultBuffer = 64

// ErrTooManySubscribers is returned by Subscribe at the subscriber cap.
var ErrTooManySubscribers = errors.New("events: too many subscribers")

// pingInterval is a variable so tests can shorten it.
var pingInterval = 15 * time.Second

// Event is one published message.
type Event struct {
	ID   uint64 `json:"id"`
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Broker fans events out to subscribers. The zero value is not usable; use NewBroker.
type Broker struct {
	mu     sync.Mutex
	nextID uint64
	subs   map[*Subscription]struct{}
}

// NewBroker creates an empty broker.
func NewBroker() *Broker {
	return &Broker{subs: make(map[*Subscription]struct{})}
}

// Subscription receives events on C until closed.
type Subscription struct {
	C <-chan Event

	b          *Broker
	ch         chan Event
	filter     func(Event) bool
	closed     bool // guarded by b.mu
	overflowed bool // guarded by b.mu
}

// Publish delivers an event to every matching subscriber without blocking.
// A subscriber whose buffer is full is closed and flagged as overflowed.
func (b *Broker) Publish(typ string, data any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	ev := Event{ID: b.nextID, Type: typ, Data: data}
	for s := range b.subs {
		if s.filter != nil && !s.filter(ev) {
			continue
		}
		select {
		case s.ch <- ev:
		default:
			s.overflowed = true
			b.closeLocked(s)
		}
	}
}

// Subscribe registers a subscriber. filter may be nil (everything). buffer <= 0
// uses a default. The filter runs under the broker lock and must be cheap and
// must not call back into the broker.
func (b *Broker) Subscribe(filter func(Event) bool, buffer int) (*Subscription, error) {
	if buffer <= 0 {
		buffer = defaultBuffer
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subs) >= MaxSubscribers {
		return nil, ErrTooManySubscribers
	}
	ch := make(chan Event, buffer)
	s := &Subscription{C: ch, b: b, ch: ch, filter: filter}
	b.subs[s] = struct{}{}
	return s, nil
}

func (b *Broker) closeLocked(s *Subscription) {
	if s.closed {
		return
	}
	s.closed = true
	delete(b.subs, s)
	close(s.ch)
}

// Close unsubscribes and closes C. It is safe to call more than once.
func (s *Subscription) Close() {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.b.closeLocked(s)
}

// Overflowed reports whether the subscription was closed because the
// consumer fell behind.
func (s *Subscription) Overflowed() bool {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	return s.overflowed
}

// ServeSSE streams matching events to the client until it disconnects. If
// the consumer is too slow it sends "event: resync" and ends, telling the
// client to refetch state.
func (b *Broker) ServeSSE(w http.ResponseWriter, r *http.Request, filter func(Event) bool) {
	sub, err := b.Subscribe(filter, 0)
	if err != nil {
		http.Error(w, "too many event streams", http.StatusServiceUnavailable)
		return
	}
	defer sub.Close()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // stop nginx-style proxies buffering the stream
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	// Streams outlive any server WriteTimeout; ignore failure (unsupported writers).
	_ = rc.SetWriteDeadline(time.Time{})
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	if rc.Flush() != nil {
		return
	}

	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		case ev, ok := <-sub.C:
			if !ok {
				if sub.Overflowed() {
					fmt.Fprint(w, "event: resync\ndata: {}\n\n")
					_ = rc.Flush()
				}
				return
			}
			data, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, sanitize(ev.Type), data); err != nil {
				return
			}
		}
		if rc.Flush() != nil {
			return
		}
	}
}

// sanitize strips line breaks so an event type cannot inject SSE fields.
func sanitize(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\n' && s[i] != '\r' {
			out = append(out, s[i])
		}
	}
	return string(out)
}
