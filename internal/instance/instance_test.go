package instance

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAcquireTwiceFails(t *testing.T) {
	p := filepath.Join(t.TempDir(), "llbox.lock")
	l, err := Acquire(p)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()

	// Same process, separate open file description: must still conflict.
	l2, err := Acquire(p)
	if err == nil {
		l2.Release()
		t.Fatal("second Acquire succeeded")
	}
	var are *AlreadyRunningError
	if !errors.As(err, &are) {
		t.Fatalf("want AlreadyRunningError, got %T %v", err, err)
	}
	if are.Holder.PID != os.Getpid() || are.Holder.Started.IsZero() {
		t.Fatalf("bad holder %+v", are.Holder)
	}
}

func TestReleaseThenReacquire(t *testing.T) {
	p := filepath.Join(t.TempDir(), "llbox.lock")
	for i := 0; i < 3; i++ {
		l, err := Acquire(p)
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		if err := l.Release(); err != nil {
			t.Fatal(err)
		}
		if err := l.Release(); err != nil {
			t.Fatalf("double release: %v", err)
		}
	}
}

func TestProbe(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "llbox.lock")

	held, _, err := Probe(p)
	if err != nil || held {
		t.Fatalf("missing: held=%v err=%v", held, err)
	}

	l, err := Acquire(p)
	if err != nil {
		t.Fatal(err)
	}
	held, h, err := Probe(p)
	if err != nil || !held || h.PID != os.Getpid() {
		t.Fatalf("held: held=%v h=%+v err=%v", held, h, err)
	}
	// Probing must not have disturbed the holder.
	if _, err := Acquire(p); err == nil {
		t.Fatal("holder was disturbed by Probe")
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}

	held, _, err = Probe(p)
	if err != nil || held {
		t.Fatalf("free: held=%v err=%v", held, err)
	}
	// Probe must leave the file free for a real Acquire.
	l, err = Acquire(p)
	if err != nil {
		t.Fatalf("acquire after probe: %v", err)
	}
	l.Release()
}

func TestStaleContentIgnored(t *testing.T) {
	p := filepath.Join(t.TempDir(), "llbox.lock")
	if err := os.WriteFile(p, []byte(`{"pid":1,"started":"2020-01-01T00:00:00Z"} garbage garbage garbage`), 0o600); err != nil {
		t.Fatal(err)
	}
	held, _, err := Probe(p)
	if err != nil || held {
		t.Fatalf("stale file reported held: %v %v", held, err)
	}
	l, err := Acquire(p)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	_, h, _ := Probe(p)
	if h.PID != os.Getpid() {
		t.Fatalf("holder not rewritten: %+v", h)
	}
}

func TestAcquireBadPath(t *testing.T) {
	if _, err := Acquire(filepath.Join(t.TempDir(), "no", "such", "dir", "x.lock")); err == nil {
		t.Fatal("expected error")
	}
}
