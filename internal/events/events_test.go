package events

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func recv(t *testing.T, s *Subscription) Event {
	t.Helper()
	select {
	case e, ok := <-s.C:
		if !ok {
			t.Fatal("channel closed")
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("timeout")
	}
	return Event{}
}

func TestPublishSubscribe(t *testing.T) {
	b := NewBroker()
	a, _ := b.Subscribe(nil, 4)
	only, _ := b.Subscribe(func(e Event) bool { return e.Type == "x" }, 4)
	b.Publish("y", 1)
	b.Publish("x", 2)
	if e := recv(t, a); e.Type != "y" || e.ID != 1 {
		t.Fatalf("%+v", e)
	}
	if e := recv(t, a); e.Type != "x" || e.ID != 2 {
		t.Fatalf("%+v", e)
	}
	if e := recv(t, only); e.Type != "x" || e.Data != 2 {
		t.Fatalf("%+v", e)
	}
	select {
	case e := <-only.C:
		t.Fatalf("filtered event delivered: %+v", e)
	default:
	}
	a.Close()
	a.Close() // idempotent
	if _, ok := <-a.C; ok {
		t.Fatal("expected closed")
	}
	if a.Overflowed() {
		t.Fatal("explicit close is not overflow")
	}
	b.Publish("x", 3) // must not panic on closed sub
}

func TestOverflow(t *testing.T) {
	b := NewBroker()
	s, _ := b.Subscribe(nil, 2)
	for i := 0; i < 3; i++ {
		b.Publish("e", i)
	}
	if !s.Overflowed() {
		t.Fatal("expected overflow")
	}
	n := 0
	for range s.C {
		n++
	}
	if n != 2 {
		t.Fatalf("drained %d", n)
	}
}

func TestMaxSubscribers(t *testing.T) {
	b := NewBroker()
	var subs []*Subscription
	for i := 0; i < MaxSubscribers; i++ {
		s, err := b.Subscribe(nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		subs = append(subs, s)
	}
	if _, err := b.Subscribe(nil, 1); err != ErrTooManySubscribers {
		t.Fatalf("err = %v", err)
	}
	subs[0].Close()
	if _, err := b.Subscribe(nil, 1); err != nil {
		t.Fatalf("after close: %v", err)
	}
}

func TestConcurrent(t *testing.T) {
	b := NewBroker()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				b.Publish("e", j)
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				s, err := b.Subscribe(nil, 8)
				if err == nil {
					s.Close()
				}
			}
		}()
	}
	wg.Wait()
}

func startSSE(t *testing.T, b *Broker, filter func(Event) bool) (*bufio.Reader, *http.Response, context.CancelFunc) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.ServeSSE(w, r, filter) }))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return bufio.NewReader(resp.Body), resp, cancel
}

func readBlock(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	var sb strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v (have %q)", err, sb.String())
		}
		if line == "\n" {
			return sb.String()
		}
		sb.WriteString(line)
	}
}

func waitSubs(t *testing.T, b *Broker, n int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		b.mu.Lock()
		got := len(b.subs)
		b.mu.Unlock()
		if got == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("subs never reached %d", n)
}

func TestServeSSE(t *testing.T) {
	b := NewBroker()
	r, resp, cancel := startSSE(t, b, func(e Event) bool { return e.Type != "hidden" })
	if got := readBlock(t, r); got != ": connected\n" {
		t.Fatalf("first block %q", got)
	}
	for k, want := range map[string]string{
		"Content-Type": "text/event-stream", "Cache-Control": "no-cache", "X-Accel-Buffering": "no",
	} {
		if resp.Header.Get(k) != want {
			t.Errorf("%s = %q", k, resp.Header.Get(k))
		}
	}
	b.Publish("hidden", "no")
	b.Publish("model.loaded", map[string]any{"id": "m1"})
	want := "id: 2\nevent: model.loaded\ndata: {\"id\":\"m1\"}\n"
	if got := readBlock(t, r); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	cancel()
	waitSubs(t, b, 0)
}

func TestServeSSEPing(t *testing.T) {
	old := pingInterval
	pingInterval = 20 * time.Millisecond
	t.Cleanup(func() { pingInterval = old })
	b := NewBroker()
	r, _, _ := startSSE(t, b, nil)
	readBlock(t, r)
	if got := readBlock(t, r); got != ": ping\n" {
		t.Fatalf("got %q", got)
	}
}

func TestServeSSEResync(t *testing.T) {
	b := NewBroker()
	gate := make(chan struct{})
	// A handler that never reads: emulate slow consumer by blocking in the filter-free path
	// is hard over a real socket, so drive ServeSSE with a writer that blocks on first data write.
	w := &blockingWriter{ResponseRecorder: httptest.NewRecorder(), gate: gate}
	req := httptest.NewRequest("GET", "/", nil)
	done := make(chan struct{})
	go func() { b.ServeSSE(w, req, nil); close(done) }()
	waitSubs(t, b, 1)
	b.Publish("e", 0) // picked up by loop, write blocks
	time.Sleep(50 * time.Millisecond)
	for i := 0; i < 200; i++ { // overflow the 64-slot buffer
		b.Publish("e", i)
	}
	close(gate)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ServeSSE did not end")
	}
	if !strings.Contains(w.Body.String(), "event: resync\ndata: {}\n\n") {
		t.Fatalf("no resync in %q", w.Body.String())
	}
}

type blockingWriter struct {
	*httptest.ResponseRecorder
	gate    chan struct{}
	blocked sync.Once
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	if strings.HasPrefix(string(p), "id:") {
		w.blocked.Do(func() { <-w.gate })
	}
	return w.ResponseRecorder.Write(p)
}
