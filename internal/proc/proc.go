// Package proc supervises child processes: it starts them in their own
// process group (so stopping one also stops anything it spawned), captures
// merged stdout/stderr to a log file and an in-memory ring, and offers
// health-check and free-port helpers.
package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	ringLines    = 1000
	maxRingLine  = 8192 // bound memory per ring line; the log file keeps raw bytes
	healthPoll   = 250 * time.Millisecond
	healthReqTTL = time.Second
)

// Spec describes a process to run.
type Spec struct {
	Name    string            // for logs and error messages
	Argv    []string          // Argv[0] is the executable
	Env     map[string]string // added to os.Environ()
	Dir     string
	LogPath string // appended (0600); output is also kept in a 1000-line ring
}

// Process is a running (or exited) supervised process.
type Process struct {
	name string
	cmd  *exec.Cmd
	done chan struct{}
	out  *output

	mu      sync.Mutex
	exitErr error
}

// Start launches the process. Output (stdout and stderr merged) is captured
// until it exits.
func Start(s Spec) (*Process, error) {
	if len(s.Argv) == 0 || s.Argv[0] == "" {
		return nil, errors.New("proc: empty argv")
	}
	out := &output{}
	if s.LogPath != "" {
		f, err := os.OpenFile(s.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, fmt.Errorf("proc: open log: %w", err)
		}
		out.file = f
	}
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = os.Environ()
	for k, v := range s.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	// One shared writer for both streams: exec then uses a single pipe, so
	// interleaving matches what the process wrote.
	cmd.Stdout, cmd.Stderr = out, out
	// If a surviving grandchild holds the pipe open, do not hang Wait.
	cmd.WaitDelay = 2 * time.Second
	setProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		out.close()
		return nil, fmt.Errorf("proc: start %s: %w", nameOr(s), err)
	}
	p := &Process{name: s.Name, cmd: cmd, done: make(chan struct{}), out: out}
	go func() {
		err := cmd.Wait()
		out.close()
		p.mu.Lock()
		p.exitErr = err
		p.mu.Unlock()
		close(p.done)
	}()
	return p, nil
}

// Confine puts cmd in its own process group (job on Windows) and makes
// cancelling its context kill the whole tree, not only the leader. Call it
// before Start; it replaces cmd.SysProcAttr, so add other attributes after.
func Confine(cmd *exec.Cmd) {
	setProcAttr(cmd)
	cmd.Cancel = func() error { return signalGroup(cmd, "KILL") }
}

func nameOr(s Spec) string {
	if s.Name != "" {
		return s.Name
	}
	return s.Argv[0]
}

// PID returns the process ID.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Done is closed once the process has exited and its output is drained.
func (p *Process) Done() <-chan struct{} { return p.done }

// ExitErr returns the exit error (nil for a clean exit or while running).
func (p *Process) ExitErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitErr
}

// Tail returns up to n most recent output lines.
func (p *Process) Tail(n int) []string { return p.out.tail(n) }

// OnLine subscribes fn to each future output line. fn runs on the output
// goroutine and must not block.
func (p *Process) OnLine(fn func(string)) { p.out.subscribe(fn) }

// Stop asks the process group to exit with sig ("TERM", "INT" or "KILL",
// case-insensitive, optional "SIG" prefix; "" means TERM), waits up to grace,
// then kills the whole group. It returns once the process is gone.
func (p *Process) Stop(sig string, grace time.Duration) error {
	select {
	case <-p.done:
		return nil
	default:
	}
	sig = strings.TrimPrefix(strings.ToUpper(sig), "SIG")
	switch sig {
	case "", "TERM", "INT", "KILL":
	default:
		return fmt.Errorf("proc: unsupported signal %q", sig)
	}
	if sig != "KILL" {
		_ = signalGroup(p.cmd, sig)
		t := time.NewTimer(grace)
		select {
		case <-p.done:
			t.Stop()
		case <-t.C:
		}
	}
	// Always sweep: the leader may have exited while children linger.
	_ = signalGroup(p.cmd, "KILL")
	select {
	case <-p.done:
		return nil
	case <-time.After(10 * time.Second):
		return fmt.Errorf("proc: %s (pid %d) did not exit after kill", p.name, p.PID())
	}
}

// output fans merged process output to a file, a ring and subscribers.
type output struct {
	mu   sync.Mutex
	file *os.File
	ring []string
	buf  []byte
	subs []func(string)
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	if o.file != nil {
		_, _ = o.file.Write(b)
	}
	var lines []string
	for _, c := range b {
		if c == '\n' {
			lines = append(lines, o.take())
		} else if len(o.buf) < maxRingLine {
			o.buf = append(o.buf, c)
		}
	}
	subs := o.push(lines)
	o.mu.Unlock()
	for _, l := range lines {
		for _, fn := range subs {
			fn(l)
		}
	}
	return len(b), nil
}

func (o *output) take() string {
	s := strings.TrimSuffix(string(o.buf), "\r")
	o.buf = o.buf[:0]
	return s
}

// push appends lines to the ring; caller holds o.mu. Returns a subscriber snapshot.
func (o *output) push(lines []string) []func(string) {
	o.ring = append(o.ring, lines...)
	if len(o.ring) > 2*ringLines {
		o.ring = append(make([]string, 0, 2*ringLines+64), o.ring[len(o.ring)-ringLines:]...)
	}
	return append(make([]func(string), 0, len(o.subs)), o.subs...)
}

// close flushes a trailing partial line and closes the file.
func (o *output) close() {
	o.mu.Lock()
	var lines []string
	var subs []func(string)
	if len(o.buf) > 0 {
		lines = []string{o.take()}
		subs = o.push(lines)
	}
	if o.file != nil {
		o.file.Close()
		o.file = nil
	}
	o.mu.Unlock()
	for _, l := range lines {
		for _, fn := range subs {
			fn(l)
		}
	}
}

func (o *output) tail(n int) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	r := o.ring
	if len(r) > ringLines {
		r = r[len(r)-ringLines:]
	}
	if n >= 0 && n < len(r) {
		r = r[len(r)-n:]
	}
	return append(make([]string, 0, len(r)), r...)
}

func (o *output) subscribe(fn func(string)) {
	o.mu.Lock()
	o.subs = append(o.subs, fn)
	o.mu.Unlock()
}

// WaitHealthy polls url with GET every 250ms until it answers with status
// expect. It fails early if the process exits (the error carries the last
// 20 output lines), or when ctx is done or timeout elapses. p may be nil.
func WaitHealthy(ctx context.Context, p *Process, url string, expect int, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{
		Timeout: healthReqTTL,
		Transport: &http.Transport{
			Proxy: nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var done <-chan struct{}
	if p != nil {
		done = p.done
	}
	exited := func() error {
		return &ExitedError{Name: p.name, Exit: p.ExitErr(), Tail: p.Tail(40)}
	}
	var last string
	tick := time.NewTicker(healthPoll)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return exited()
		default:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if resp.StatusCode == expect {
				return nil
			}
			last = fmt.Sprintf("status %d", resp.StatusCode)
		} else {
			last = err.Error()
		}
		select {
		case <-done:
			return exited()
		case <-ctx.Done():
			if p != nil {
				select {
				case <-done:
					return exited()
				default:
				}
			}
			return fmt.Errorf("not healthy at %s: %s (%w)", url, last, ctx.Err())
		case <-tick.C:
		}
	}
}

// FreePort returns a free TCP port on 127.0.0.1 from the OS dynamic range
// (Linux 32768-60999, elsewhere 49152-65535), skipping ports in exclude. The
// port is bind-tested, so it can still be raced by another process.
func FreePort(exclude map[int]bool) (int, error) {
	lo, hi := 49152, 65535
	if runtime.GOOS == "linux" {
		lo, hi = 32768, 60999
	}
	for range 500 {
		port := lo + rand.IntN(hi-lo+1)
		if exclude[port] {
			continue
		}
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		l.Close()
		return port, nil
	}
	return 0, errors.New("proc: no free port found")
}

// ExitedError is returned by WaitHealthy when the process exits before it
// becomes healthy. Tail holds its last output lines.
type ExitedError struct {
	Name string
	Exit error
	Tail []string
}

func (e *ExitedError) Error() string {
	return fmt.Sprintf("process %s exited before becoming healthy (%v); last output:\n%s",
		e.Name, e.Exit, strings.Join(e.Tail, "\n"))
}

var (
	logPrefixRE = regexp.MustCompile(`^\s*(\[[^\]]*\]\s*|[\d.:T-]+\s+([A-Z]\s+)?)*`)
	specificRE  = regexp.MustCompile(`(?i)no such file|out of memory|cuda error|not enough memory|permission denied|address already in use|unknown argument|invalid argument|not found|unsupported|invalid magic|unknown model architecture|corrupt|truncated`)
	errorRE     = regexp.MustCompile(`(?i)\berror\b|failed|exception|traceback|fatal`)
)

// Reason picks the line of the output most likely to explain the failure,
// with timestamps and level markers stripped ("" if none stands out).
func (e *ExitedError) Reason() string {
	pick := func(re *regexp.Regexp) string {
		for _, l := range e.Tail {
			if re.MatchString(l) {
				l = strings.TrimSpace(logPrefixRE.ReplaceAllString(l, ""))
				if len(l) > 300 {
					l = l[:300] + "…"
				}
				return l
			}
		}
		return ""
	}
	if r := pick(specificRE); r != "" {
		return r
	}
	return pick(errorRE)
}
