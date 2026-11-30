// Package instance enforces that only one llbox runs per data directory.
//
// It uses an OS advisory lock (flock on unix, LockFileEx on Windows) on a
// file in the data directory. Unlike a pid file or marker file, the OS drops
// the lock when the process dies, so a crash can never leave a stale lock
// that blocks the next start.
package instance

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Holder describes the process that holds the lock. It is stored as JSON in
// the lock file so a second copy (and `llbox doctor`) can say who is running.
type Holder struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
}

// AlreadyRunningError is returned by Acquire when another process holds the
// lock.
type AlreadyRunningError struct {
	Holder Holder
}

// Error implements error.
func (e *AlreadyRunningError) Error() string {
	if e.Holder.PID == 0 {
		return "llbox is already running"
	}
	return fmt.Sprintf("llbox is already running (pid %d, started %s)",
		e.Holder.PID, e.Holder.Started.Local().Format(time.RFC3339))
}

// Lock is a held single-instance lock.
type Lock struct {
	f *os.File
}

// Acquire takes a non-blocking exclusive lock on path (creating the file if
// needed) and records the current process as the holder. If another process
// (or another Acquire in this process) holds it, it returns
// *AlreadyRunningError.
func Acquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	ok, err := tryLock(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if !ok {
		h, _ := readHolder(path)
		f.Close()
		return nil, &AlreadyRunningError{Holder: h}
	}
	h := Holder{PID: os.Getpid(), Started: time.Now().UTC()}
	if err := writeHolder(f, h); err != nil {
		_ = unlock(f)
		f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

func writeHolder(f *os.File, h Holder) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	// Truncate first so a shorter record never leaves trailing bytes from
	// a previous holder.
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("truncate lock file: %w", err)
	}
	if _, err := f.WriteAt(b, 0); err != nil {
		return fmt.Errorf("write lock file: %w", err)
	}
	return f.Sync()
}

// Release drops the lock. It is safe to call more than once.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	// Clear the record while still locked so a prober never reads a dead pid.
	_ = f.Truncate(0)
	err := unlock(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// readHolder reads the holder record via a fresh handle. A missing or
// unparsable record yields a zero Holder and an error.
func readHolder(path string) (Holder, error) {
	var h Holder
	b, err := os.ReadFile(path)
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return Holder{}, err
	}
	return h, nil
}

// Probe reports whether path is locked and by whom, without disturbing a
// holder. It briefly try-locks the file and releases it immediately if it
// succeeds; a concurrent Acquire in that instant may spuriously fail, which
// is acceptable for a diagnostic. A missing file means not held. A held lock
// with an unreadable record returns held=true with a zero Holder.
func Probe(path string) (held bool, h Holder, err error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, Holder{}, nil
		}
		return false, Holder{}, err
	}
	defer f.Close()
	ok, err := tryLock(f)
	if err != nil {
		return false, Holder{}, err
	}
	if ok {
		_ = unlock(f)
		return false, Holder{}, nil
	}
	h, _ = readHolder(path)
	return true, h, nil
}
