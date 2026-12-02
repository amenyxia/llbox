package mesh

import (
	"context"
	"io"
	"testing"
	"time"
)

type slowReader struct {
	ctx   context.Context
	n     int
	pause time.Duration
}

func (s *slowReader) Read(p []byte) (int, error) {
	if s.n == 0 {
		return 0, io.EOF
	}
	select {
	case <-time.After(s.pause):
	case <-s.ctx.Done():
		return 0, s.ctx.Err()
	}
	s.n--
	p[0] = 'x'
	return 1, nil
}

// A transfer that keeps making progress outlives the idle time; one that
// stalls is cut off.
func TestIdleGuardFollowsProgress(t *testing.T) {
	run := func(pause time.Duration) error {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g := newIdleGuard(cancel, 150*time.Millisecond)
		defer g.stop()
		_, err := io.ReadAll(&idleReader{r: &slowReader{ctx: ctx, n: 20, pause: pause}, g: g})
		return err
	}
	start := time.Now()
	if err := run(30 * time.Millisecond); err != nil || time.Since(start) < 500*time.Millisecond {
		t.Fatalf("a steady transfer was cut off: %v after %v", err, time.Since(start))
	}
	if err := run(2 * time.Second); err == nil {
		t.Fatal("a stalled transfer wasn't cut off")
	}
}
