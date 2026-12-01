package action

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/expr"
)

// Runner executes actions. Its zero value refuses everything that needs a
// Host (http, exec, builtin).
type Runner struct {
	Host   Host
	Client *http.Client // nil = default; never follows redirects to other hosts
}

// stepEnv builds the expression environment for a run: a copy of env with
// `inputs` set to the action's coerced inputs; the caller's own `inputs`
// (the install's) move to install.inputs.
func stepEnv(env expr.Env, inputs map[string]any) expr.Env {
	e := make(expr.Env, len(env)+2)
	for k, v := range env {
		e[k] = v
	}
	install := map[string]any{}
	if m, ok := env["install"].(map[string]any); ok {
		for k, v := range m {
			install[k] = v
		}
	}
	if v, ok := env["inputs"]; ok {
		if _, has := install["inputs"]; !has {
			install["inputs"] = v
		}
	}
	e["install"] = install
	if inputs == nil {
		inputs = map[string]any{}
	}
	e["inputs"] = inputs
	return e
}

// Run executes a button action (or a toggle's on/off when toggleTo is
// non-nil) with env (the caller's expression environment: port, model,
// install_dir, binary, facts...). The coerced inputs are exposed as `inputs`
// (the install's own inputs stay available as `install.inputs`). Output lines
// stream to logf. Sequences run the named actions from list in order.
func (r *Runner) Run(ctx context.Context, list []Action, a *Action, env expr.Env, inputs map[string]any, toggleTo *bool, logf func(string)) (*Result, error) {
	if a == nil {
		return nil, errors.New("action: nil action")
	}
	if logf == nil {
		logf = func(string) {}
	}
	res, err := r.runAction(ctx, list, a, env, inputs, toggleTo, logf, 0)
	if res != nil {
		res.Output = a.Output
		if a.Output != "json" && a.Output != "table" {
			res.JSON = nil
		}
	}
	return res, err
}

func (r *Runner) runAction(ctx context.Context, list []Action, a *Action, env expr.Env, inputs map[string]any, toggleTo *bool, logf func(string), depth int) (*Result, error) {
	if depth > maxSeqDepth {
		return nil, fmt.Errorf("action %s: sequences nested too deeply", a.Name)
	}
	in, err := CoerceInputs(a, inputs)
	if err != nil {
		return nil, err
	}
	e := stepEnv(env, in)
	var st *Step
	switch {
	case a.Type == "toggle":
		if toggleTo == nil {
			return nil, fmt.Errorf("action %s: a toggle needs a target state", a.Name)
		}
		if *toggleTo {
			st = a.On
		} else {
			st = a.Off
		}
		if st == nil {
			return nil, fmt.Errorf("action %s: toggle is incomplete", a.Name)
		}
	case toggleTo != nil:
		return nil, fmt.Errorf("action %s is not a toggle", a.Name)
	default:
		st = &a.Step
	}
	res, err := r.runStep(ctx, list, *st, e, in, logf, depth)
	if res != nil {
		res.Output = a.Output
	}
	if err != nil {
		return res, fmt.Errorf("action %s: %w", a.Name, err)
	}
	return res, nil
}

func (r *Runner) runStep(ctx context.Context, list []Action, s Step, env expr.Env, inputs map[string]any, logf func(string), depth int) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case s.HTTP != nil:
		return r.runHTTP(ctx, s.HTTP, env, logf)
	case s.Exec != nil:
		out, _, err := r.runExec(ctx, s.Exec, env, true, maxTextBytes, logf)
		res := &Result{Text: out.String()}
		if err != nil {
			return res, err
		}
		var j any
		if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &j) == nil {
			res.JSON = j
		}
		return res, nil
	case s.Builtin != nil:
		if r.Host == nil {
			return nil, errors.New("builtins are not available")
		}
		b := Builtin{Name: s.Builtin.Name}
		if len(s.Builtin.Args) > 0 {
			b.Args = make(map[string]string, len(s.Builtin.Args))
			for k, v := range s.Builtin.Args {
				ev, err := expr.Interpolate(v, env)
				if err != nil {
					return nil, fmt.Errorf("builtin arg %s: %w", k, err)
				}
				b.Args[k] = ev
			}
		}
		msg, err := r.Host.Builtin(ctx, b)
		if msg != "" {
			logf(msg)
		}
		return &Result{Text: boundText(msg)}, err
	case len(s.Sequence) > 0:
		var last *Result
		var texts []string
		for _, name := range s.Sequence {
			sub := Find(list, name)
			if sub == nil {
				return nil, fmt.Errorf("sequence: unknown action %q", name)
			}
			logf("== " + name)
			subIn := map[string]any{}
			for _, d := range sub.Inputs {
				if v, ok := inputs[d.Name]; ok && v != nil {
					subIn[d.Name] = v
				}
			}
			// env here already carries `inputs`; strip back to the caller's view.
			base := restoreEnv(env)
			res, err := r.runAction(ctx, list, sub, base, subIn, nil, logf, depth+1)
			if res != nil {
				last = res
				if res.Text != "" {
					texts = append(texts, strings.TrimRight(res.Text, "\n"))
				}
			}
			if err != nil {
				out := &Result{Text: boundText(strings.Join(texts, "\n"))}
				return out, err
			}
		}
		out := &Result{Text: boundText(strings.Join(texts, "\n"))}
		if last != nil {
			out.JSON, out.Status = last.JSON, last.Status
		}
		return out, nil
	}
	return nil, errors.New("empty step")
}

// restoreEnv undoes stepEnv so a nested action sees the original caller env.
func restoreEnv(env expr.Env) expr.Env {
	e := make(expr.Env, len(env))
	for k, v := range env {
		e[k] = v
	}
	if m, ok := env["install"].(map[string]any); ok {
		if v, ok := m["inputs"]; ok {
			e["inputs"] = v
		} else {
			delete(e, "inputs")
		}
	}
	return e
}

// boundText keeps the tail of s within maxTextBytes and makes it valid UTF-8.
func boundText(s string) string {
	if len(s) > maxTextBytes {
		s = s[len(s)-maxTextBytes:]
		for len(s) > 0 && !utf8.RuneStart(s[0]) {
			s = s[1:]
		}
	}
	return strings.ToValidUTF8(s, "�")
}

// ---- http ----

func (r *Runner) runHTTP(ctx context.Context, h *HTTP, env expr.Env, logf func(string)) (*Result, error) {
	body, status, truncated, err := r.doHTTP(ctx, h, env, logf)
	if err != nil {
		return nil, err
	}
	res := &Result{Status: status, Text: boundText(string(body))}
	if !statusOK(status, h.Expect) {
		return res, fmt.Errorf("http status %d: %s", status, snippet(body))
	}
	if !truncated {
		var j any
		if json.Unmarshal(bytes.TrimSpace(body), &j) == nil {
			res.JSON = j
		}
	}
	return res, nil
}

func statusOK(status int, expect []int) bool {
	if len(expect) == 0 {
		return status >= 200 && status < 300
	}
	return slices.Contains(expect, status)
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return strings.ToValidUTF8(s, "�")
}

// doHTTP evaluates and performs one http step. The body is bounded at
// maxFetchBytes (truncated reports an overflow).
func (r *Runner) doHTTP(ctx context.Context, h *HTTP, env expr.Env, logf func(string)) (body []byte, status int, truncated bool, err error) {
	if r.Host == nil {
		return nil, 0, false, errors.New("http is not available")
	}
	raw, err := expr.Interpolate(h.URL, env)
	if err != nil {
		return nil, 0, false, fmt.Errorf("http url: %w", err)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, 0, false, fmt.Errorf("http url: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, 0, false, errors.New("http url must be absolute http or https")
	}
	if u.User != nil {
		return nil, 0, false, errors.New("http url must not embed credentials")
	}
	if err := r.Host.AllowURL(u); err != nil {
		return nil, 0, false, fmt.Errorf("request refused: %w", err)
	}
	method := h.Method
	if method == "" {
		method = http.MethodPost
	}
	var payload []byte
	hasJSON := false
	switch {
	case h.JSON != nil:
		v, err := evalTree(h.JSON, env)
		if err != nil {
			return nil, 0, false, fmt.Errorf("http json: %w", err)
		}
		if payload, err = json.Marshal(v); err != nil {
			return nil, 0, false, fmt.Errorf("http json: %w", err)
		}
		hasJSON = true
	case h.Body != "":
		b, err := expr.Interpolate(h.Body, env)
		if err != nil {
			return nil, 0, false, fmt.Errorf("http body: %w", err)
		}
		payload = []byte(b)
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	if timeout > maxHTTPTimeout {
		timeout = maxHTTPTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, 0, false, fmt.Errorf("http request: %w", err)
	}
	req.Header.Set("User-Agent", "llbox-action")
	if hasJSON {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range h.Headers {
		ev, err := expr.Interpolate(v, env)
		if err != nil {
			return nil, 0, false, fmt.Errorf("http header %s: %w", k, err)
		}
		if strings.ContainsAny(ev, "\r\n\x00") {
			return nil, 0, false, fmt.Errorf("http header %s: invalid value", k)
		}
		req.Header.Set(k, ev)
	}
	logf(method + " " + redactURL(u))
	resp, err := r.client().Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, 0, false, fmt.Errorf("http request timed out after %s", timeout)
		}
		return nil, 0, false, fmt.Errorf("http request: %s", urlErrMsg(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, 0, false, fmt.Errorf("http request timed out after %s", timeout)
		}
		return nil, 0, false, fmt.Errorf("http read: %w", err)
	}
	if len(data) > maxFetchBytes {
		data, truncated = data[:maxFetchBytes], true
	}
	logf(fmt.Sprintf("-> %d", resp.StatusCode))
	return data, resp.StatusCode, truncated, nil
}

func urlErrMsg(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

func redactURL(u *url.URL) string {
	c := *u
	c.RawQuery = ""
	c.Fragment = ""
	if u.RawQuery != "" {
		return c.String() + "?..."
	}
	return c.String()
}

// client returns a copy of the configured client whose redirects are policed:
// at most maxRedirects hops, same host only, AllowURL on every hop.
func (r *Runner) client() *http.Client {
	var c http.Client
	if r.Client != nil {
		c = *r.Client
	}
	orig := c.CheckRedirect
	host := r.Host
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("redirect to a non-http URL refused")
		}
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return fmt.Errorf("redirect to a different host (%s) refused", req.URL.Host)
		}
		if err := host.AllowURL(req.URL); err != nil {
			return fmt.Errorf("redirect refused: %w", err)
		}
		if orig != nil {
			return orig(req, via)
		}
		return nil
	}
	return &c
}

// evalTree evaluates every string leaf of a json template tree. A leaf that
// is exactly one template keeps the expression's type.
func evalTree(v any, env expr.Env) (any, error) {
	switch x := v.(type) {
	case string:
		return expr.Value(x, env)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			r, err := evalTree(e, env)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			r, err := evalTree(e, env)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	}
	return v, nil
}

// ---- state & fetch ----

// State reads a toggle's real state via its probe.
func (r *Runner) State(ctx context.Context, a *Action, env expr.Env) (bool, error) {
	if a == nil || a.State == nil {
		return false, errors.New("action has no state probe")
	}
	in, _ := CoerceInputs(a, nil) // defaults only; missing required inputs stay empty
	if in == nil {
		in = map[string]any{}
	}
	e := stepEnv(env, in)
	p := a.State
	var text string
	switch {
	case p.HTTP != nil:
		body, status, trunc, err := r.doHTTP(ctx, p.HTTP, e, func(string) {})
		if err != nil {
			return false, err
		}
		if !statusOK(status, p.HTTP.Expect) {
			return false, fmt.Errorf("state probe: http status %d", status)
		}
		if trunc {
			return false, errors.New("state probe: response too large")
		}
		text = string(body)
	case p.Exec != nil:
		out, _, err := r.runExec(ctx, p.Exec, e, true, maxFetchBytes, nil)
		if err != nil {
			return false, fmt.Errorf("state probe: %w", err)
		}
		text = out.String()
	default:
		return false, errors.New("state probe needs http or exec")
	}
	if p.Path != "" {
		var doc any
		if err := json.Unmarshal(bytes.TrimSpace([]byte(text)), &doc); err != nil {
			return false, fmt.Errorf("state probe: output is not JSON: %w", err)
		}
		v, ok, err := jsonPath(doc, p.Path)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
		return formatAny(v) == p.Equals, nil
	}
	re, err := regexp.Compile(p.Match)
	if err != nil {
		return false, fmt.Errorf("state probe: %w", err)
	}
	return re.MatchString(text), nil
}

func formatAny(v any) string {
	if s, err := expr.Format(v); err == nil {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Fetch runs a probe-like step and returns its raw output (http body or
// exec stdout), for widgets (bounded at 4 MiB). The int is the http status or
// the exec exit code; http statuses are not judged, a failing exec is an error.
func (r *Runner) Fetch(ctx context.Context, s Step, env expr.Env) ([]byte, int, error) {
	e := stepEnv(env, nil)
	if v, ok := env["inputs"]; ok { // widgets keep their own inputs visible as `inputs`
		e["inputs"] = v
	}
	switch {
	case s.HTTP != nil:
		body, status, trunc, err := r.doHTTP(ctx, s.HTTP, e, func(string) {})
		if err != nil {
			return nil, 0, err
		}
		if trunc {
			return nil, status, fmt.Errorf("response exceeds %d MiB", maxFetchBytes>>20)
		}
		return body, status, nil
	case s.Exec != nil:
		out, code, err := r.runExec(ctx, s.Exec, e, false, maxFetchBytes, nil)
		if err != nil {
			return nil, code, err
		}
		if out.truncated() {
			return nil, code, fmt.Errorf("output exceeds %d MiB", maxFetchBytes>>20)
		}
		return out.Bytes(), code, nil
	}
	return nil, 0, errors.New("fetch needs an http or exec step")
}
