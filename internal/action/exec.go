package action

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/expr"
)

// tailWriter keeps the last max bytes written and streams complete lines to
// logf (each line bounded at maxLineBytes).
type tailWriter struct {
	mu   sync.Mutex
	max  int
	buf  []byte
	drop bool
	line []byte
	logf func(string)
}

func newTailWriter(max int, logf func(string)) *tailWriter {
	return &tailWriter{max: max, logf: logf}
}

func (w *tailWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, b...)
	if len(w.buf) > 2*w.max {
		w.buf = append([]byte(nil), w.buf[len(w.buf)-w.max:]...)
		w.drop = true
	}
	if w.logf != nil {
		for _, c := range b {
			if c == '\n' {
				w.flushLine()
			} else if len(w.line) < maxLineBytes {
				w.line = append(w.line, c)
			}
		}
	}
	return len(b), nil
}

func (w *tailWriter) flushLine() {
	w.logf(strings.ToValidUTF8(strings.TrimSuffix(string(w.line), "\r"), "�"))
	w.line = w.line[:0]
}

func (w *tailWriter) finish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.logf != nil && len(w.line) > 0 {
		w.flushLine()
	}
}

// Bytes returns the kept tail (at most max bytes, valid UTF-8 start).
func (w *tailWriter) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := w.buf
	if len(b) > w.max {
		b = b[len(b)-w.max:]
		w.drop = true
	}
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return append([]byte(nil), b...)
}

func (w *tailWriter) String() string {
	return strings.ToValidUTF8(string(w.Bytes()), "�")
}

func (w *tailWriter) truncated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.drop || len(w.buf) > w.max
}

// runExec evaluates and runs one exec step. Every argv element is
// interpolated on its own and handed to the program as exactly one argument:
// there is no shell and no word splitting. merged captures stderr into the
// output; otherwise only stdout is returned (stderr feeds error messages).
// The returned int is the exit code (-1 when it did not run or was killed).
func (r *Runner) runExec(ctx context.Context, e *Exec, env expr.Env, merged bool, limit int, logf func(string)) (*tailWriter, int, error) {
	out := newTailWriter(limit, logf)
	if r.Host == nil {
		return out, -1, errors.New("exec is not available")
	}
	if len(e.Argv) == 0 {
		return out, -1, errors.New("exec: empty argv")
	}
	argv := make([]string, len(e.Argv))
	for i, a := range e.Argv {
		s, err := expr.Interpolate(a, env)
		if err != nil {
			return out, -1, fmt.Errorf("exec argv[%d]: %w", i, err)
		}
		if strings.IndexByte(s, 0) >= 0 {
			return out, -1, fmt.Errorf("exec argv[%d]: NUL byte in argument", i)
		}
		argv[i] = s
	}
	if strings.TrimSpace(argv[0]) == "" {
		return out, -1, errors.New("exec: empty executable")
	}
	dir := ""
	if e.Dir != "" {
		d, err := expr.Interpolate(e.Dir, env)
		if err != nil {
			return out, -1, fmt.Errorf("exec dir: %w", err)
		}
		dir = d
	} else if d, ok := env["install_dir"].(string); ok {
		dir = d
	}
	envList := os.Environ()
	for k, v := range e.Env {
		if !envNameRe.MatchString(k) {
			return out, -1, fmt.Errorf("exec env: invalid name %q", k)
		}
		ev, err := expr.Interpolate(v, env)
		if err != nil {
			return out, -1, fmt.Errorf("exec env %s: %w", k, err)
		}
		if strings.IndexByte(ev, 0) >= 0 {
			return out, -1, fmt.Errorf("exec env %s: NUL byte", k)
		}
		envList = append(envList, k+"="+ev)
	}
	if err := r.Host.AllowExec(argv); err != nil {
		return out, -1, fmt.Errorf("exec refused: %w", err)
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	if timeout > maxExecTimeout {
		timeout = maxExecTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = envList
	var errBuf *tailWriter
	if merged {
		cmd.Stdout, cmd.Stderr = out, out
	} else {
		errBuf = newTailWriter(4096, nil)
		cmd.Stdout, cmd.Stderr = out, errBuf
	}
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = 2 * time.Second // a surviving grandchild must not hang Wait
	if logf != nil {
		logf("$ " + strings.Join(argv, " "))
	}
	err := cmd.Run()
	out.finish()
	if err == nil {
		return out, 0, nil
	}
	code := -1
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return out, code, fmt.Errorf("exec timed out after %s", timeout)
	case ctx.Err() != nil:
		return out, code, ctx.Err()
	}
	tail := out
	if errBuf != nil && len(errBuf.Bytes()) > 0 {
		tail = errBuf
	}
	msg := lastLines(tail.String(), 10)
	if code < 0 {
		msg = err.Error()
	} else {
		msg = fmt.Sprintf("exit status %d: %s", code, msg)
	}
	return out, code, fmt.Errorf("exec %s failed: %s", argv[0], strings.TrimSpace(msg))
}

func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\r\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	r := strings.Join(lines, "\n")
	if len(r) > 1000 {
		r = r[len(r)-1000:]
	}
	return strings.ToValidUTF8(r, "�")
}
