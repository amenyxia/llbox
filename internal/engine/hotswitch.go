package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/proc"
	"github.com/amenyxia/llbox/internal/recipe"
)

// hostProcess is a long-lived runner process shared across model loads for
// recipes that declare lifecycle.load (in-process model switching).
type hostProcess struct {
	installID string
	proc      *proc.Process
	port      int
	pid       int
	logPath   string
	recipe    *recipe.Recipe
	env       expr.Env
	readyCh   chan struct{}
	readyErr  error
	done      chan struct{}
	stopping  bool

	// switchMu serializes in-process load/unload calls on this host process.
	switchMu sync.Mutex
}

func (m *Manager) startHotSwitch(ctx context.Context, in *installer.Install, r *recipe.Recipe, req StartRequest) (*Instance, error) {
	installID := in.ID
	id := instanceID(installID, req.Model)

	m.mu.Lock()
	if cur, ok := m.instances[id]; ok && (cur.State == StateStarting || cur.State == StateReady || cur.State == StateStopping) {
		m.mu.Unlock()
		return nil, ErrRunning
	}

	h := m.hosts[installID]
	needSpawn := h == nil || h.stopping || isClosed(h.done)
	var port int
	if needSpawn {
		exclude := map[int]bool{}
		for _, x := range m.instances {
			if x.State != StateStopped && x.State != StateFailed {
				exclude[x.Port] = true
			}
		}
		for _, oh := range m.hosts {
			if !oh.stopping && !isClosed(oh.done) {
				exclude[oh.port] = true
			}
		}
		var err error
		port, err = proc.FreePort(exclude)
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		h = &hostProcess{
			installID: installID,
			port:      port,
			recipe:    r,
			readyCh:   make(chan struct{}),
			done:      make(chan struct{}),
		}
		m.hosts[installID] = h
	} else {
		port = h.port
	}

	x := &Instance{
		ID:        id,
		InstallID: installID,
		Kind:      in.Kind,
		Model:     cloneModel(req.Model),
		Port:      port,
		PID:       h.pid,
		State:     StateStarting,
		Started:   time.Now(),
		recipe:    r,
		req:       cloneStartRequest(req),
		proc:      h.proc,
		logPath:   h.logPath,
		host:      h,
		done:      make(chan struct{}),
	}
	m.instances[id] = x
	m.mu.Unlock()

	env := m.buildEnv(ctx, in, port, req.Model)
	env["params"] = paramsMap(req.Params)
	m.mu.Lock()
	x.env = env
	if x.State == StateStopping {
		x.State = StateStopped
		closeOnce(x.done)
		m.mu.Unlock()
		return nil, context.Canceled
	}
	m.mu.Unlock()

	timeout := r.Launch.ReadyTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}

	if needSpawn {
		if err := m.spawnHostProcess(ctx, in, r, h, timeout); err != nil {
			m.mu.Lock()
			if m.hosts[installID] == h {
				delete(m.hosts, installID)
			}
			closeOnce(h.done)
			m.mu.Unlock()
			return nil, m.fail(x, err)
		}
		m.mu.Lock()
		x.proc, x.PID, x.logPath = h.proc, h.pid, h.logPath
		m.mu.Unlock()
	}

	m.publish(x)
	go m.runHotLoad(x, h, env, timeout)
	return m.snapshot(x), nil
}

func (m *Manager) spawnHostProcess(ctx context.Context, in *installer.Install, r *recipe.Recipe, h *hostProcess, timeout time.Duration) error {
	hostEnv := m.buildEnv(ctx, in, h.port, nil)
	h.env = hostEnv

	argv, environ, err := r.LaunchArgv(hostEnv, nil)
	if err != nil {
		h.readyErr = err
		closeOnce(h.readyCh)
		return err
	}
	healthURL, expect, err := r.HealthURL(hostEnv)
	if err != nil {
		h.readyErr = err
		closeOnce(h.readyCh)
		return err
	}
	if healthURL != "" {
		if err := checkLoopbackURL(healthURL); err != nil {
			h.readyErr = err
			closeOnce(h.readyCh)
			return err
		}
	}
	if err := os.MkdirAll(m.logDir, 0o700); err != nil {
		h.readyErr = err
		closeOnce(h.readyCh)
		return err
	}
	logPath := filepath.Join(m.logDir, sanitize(h.installID)+".log")
	m.log.Info("starting host process", "install", h.installID, "port", h.port, "argv", argv)
	p, err := proc.Start(proc.Spec{
		Name:    h.installID,
		Argv:    argv,
		Env:     environ,
		Dir:     in.Dir,
		LogPath: logPath,
	})
	if err != nil {
		h.readyErr = err
		closeOnce(h.readyCh)
		return err
	}
	m.mu.Lock()
	h.proc, h.pid, h.logPath = p, p.PID(), logPath
	m.mu.Unlock()

	go m.watchHost(h, p, healthURL, expect, timeout)
	return nil
}

func (m *Manager) watchHost(h *hostProcess, p *proc.Process, healthURL string, expect int, timeout time.Duration) {
	defer closeOnce(h.done)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-p.Done(); cancel() }()
	var err error
	if healthURL != "" {
		err = proc.WaitHealthy(ctx, p, healthURL, expect, timeout)
	}
	if err != nil {
		_ = p.Stop("TERM", 5*time.Second)
		<-p.Done()
	}
	h.readyErr = err
	closeOnce(h.readyCh)

	<-p.Done()
	cancel()

	var toPublish []*Instance
	m.mu.Lock()
	if m.hosts[h.installID] == h {
		delete(m.hosts, h.installID)
	}
	stopping := h.stopping
	for _, x := range m.instances {
		if x.host != h {
			continue
		}
		if x.State == StateReady || x.State == StateStarting || x.State == StateStopping {
			if stopping || x.State == StateStopping {
				x.State = StateStopped
			} else {
				x.State = StateFailed
				if e := p.ExitErr(); e != nil {
					x.Error = "exited: " + e.Error()
				} else {
					x.Error = "exited unexpectedly"
				}
			}
			closeOnce(x.done)
			toPublish = append(toPublish, x)
		}
	}
	m.mu.Unlock()
	for _, x := range toPublish {
		m.publish(x)
	}
}

func (m *Manager) runHotLoad(x *Instance, h *hostProcess, env expr.Env, timeout time.Duration) {
	<-h.readyCh
	if h.readyErr != nil {
		_ = m.fail(x, h.readyErr)
		return
	}

	h.switchMu.Lock()
	defer h.switchMu.Unlock()

	// Check if x was stopped or the host died while waiting for the lock.
	m.mu.Lock()
	if x.State != StateStarting || h.stopping || isClosed(h.done) {
		if x.State == StateStopping {
			x.State = StateStopped
		}
		closeOnce(x.done)
		m.mu.Unlock()
		m.publish(x)
		return
	}
	// For single-model hot-switch engines, unload any other currently loaded
	// model on the same host process before loading the new one.
	var prev []*Instance
	if !x.recipe.Lifecycle.MultiModel {
		for _, other := range m.instances {
			if other != x && other.host == h && other.State == StateReady {
				prev = append(prev, other)
			}
		}
	}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	for _, other := range prev {
		if x.recipe.Lifecycle.Unload.Kind != 0 {
			otherEnv := m.copyEnv(other)
			if err := m.runLifecycleNode(ctx, "unload", x.recipe.Lifecycle.Unload, h.port, otherEnv); err != nil {
				m.log.Warn("in-process unload before switch failed", "instance", other.ID, "err", err)
			}
		}
		m.mu.Lock()
		if other.State == StateReady {
			other.State = StateStopped
			closeOnce(other.done)
		}
		m.mu.Unlock()
		m.publish(other)
	}

	if x.recipe.Lifecycle.Load.Kind != 0 {
		if err := m.runLifecycleNode(ctx, "load", x.recipe.Lifecycle.Load, h.port, env); err != nil {
			_ = m.fail(x, err)
			return
		}
	}

	m.mu.Lock()
	if x.State == StateStarting && !h.stopping && !isClosed(h.done) {
		x.State = StateReady
		x.Ready = time.Now()
		x.Freed = false
	} else if x.State == StateStopping {
		x.State = StateStopped
		closeOnce(x.done)
	}
	m.mu.Unlock()
	m.publish(x)
}

func (m *Manager) stopHotSwitchInstance(ctx context.Context, x *Instance) error {
	h := x.host
	unloadNode := x.recipe.Lifecycle.Unload
	env := m.copyEnv(x)

	if unloadNode.Kind != 0 && h != nil && !h.stopping && !isClosed(h.done) {
		h.switchMu.Lock()
		err := m.runLifecycleNode(ctx, "unload", unloadNode, h.port, env)
		h.switchMu.Unlock()
		if err != nil {
			m.log.Warn("in-process unload failed", "instance", x.ID, "err", err)
		}
	}

	m.mu.Lock()
	x.State = StateStopped
	closeOnce(x.done)
	m.mu.Unlock()
	m.publish(x)
	return nil
}

// StopHost terminates the shared host process for a hot-switchable install
// (and marks any attached model instances stopped).
func (m *Manager) StopHost(ctx context.Context, installID string) error {
	m.mu.Lock()
	h, ok := m.hosts[installID]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	h.stopping = true
	p := h.proc
	done := h.done
	sig, grace := h.recipe.Lifecycle.Stop.Signal, h.recipe.Lifecycle.Stop.Grace
	m.mu.Unlock()

	if sig == "" {
		sig = "TERM"
	}
	if grace <= 0 {
		grace = 10 * time.Second
	}
	var err error
	if p != nil {
		err = p.Stop(sig, grace)
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
		}
	}
	return err
}

// runLifecycleNode executes a lifecycle HTTP or exec action node (used by
// free, load, and unload). String values inside http.json are recursively
// interpolated against env, and HTTP URLs are strictly confined to loopback
// on the instance's own port (DESIGN.md §12.6).
func (m *Manager) runLifecycleNode(ctx context.Context, kind string, node yaml.Node, port int, env expr.Env) error {
	var spec struct {
		HTTP *struct {
			Method string         `yaml:"method"`
			URL    string         `yaml:"url"`
			JSON   map[string]any `yaml:"json"`
		} `yaml:"http"`
		Exec *lifecycleExecSpec `yaml:"exec"`
	}
	if err := node.Decode(&spec); err != nil || (spec.HTTP == nil && spec.Exec == nil) {
		return fmt.Errorf("unsupported %s action (expected http or exec): %v", kind, err)
	}
	if spec.Exec != nil {
		return runLifecycleExec(ctx, kind, spec.Exec, env)
	}
	rawURL, err := expr.Interpolate(spec.HTTP.URL, env)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(rawURL, fmt.Sprintf("http://127.0.0.1:%d/", port)) {
		return fmt.Errorf("%s action URL %q must target this instance", kind, rawURL)
	}
	method := strings.ToUpper(spec.HTTP.Method)
	if method == "" {
		method = http.MethodPost
	}
	var body io.Reader
	if spec.HTTP.JSON != nil {
		resolved, err := interpolateAny(spec.HTTP.JSON, env)
		if err != nil {
			return fmt.Errorf("%s action json: %w", kind, err)
		}
		b, err := json.Marshal(resolved)
		if err != nil {
			return fmt.Errorf("%s action json: %w", kind, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := m.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		detail := strings.TrimSpace(string(msg))
		if detail != "" {
			return fmt.Errorf("%s action: %s (%s)", kind, res.Status, detail)
		}
		return fmt.Errorf("%s action: %s", kind, res.Status)
	}
	return nil
}

func interpolateAny(v any, env expr.Env) (any, error) {
	switch x := v.(type) {
	case string:
		if !expr.HasTemplate(x) {
			return x, nil
		}
		return expr.Interpolate(x, env)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			r, err := interpolateAny(val, env)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			r, err := interpolateAny(val, env)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	default:
		return v, nil
	}
}

func paramsMap(ps []recipe.Param) map[string]any {
	out := make(map[string]any, len(ps))
	for _, p := range ps {
		if p.Flag {
			out[p.Key] = true
		} else {
			out[p.Key] = p.Value
		}
	}
	return out
}

func (m *Manager) copyEnv(x *Instance) expr.Env {
	m.mu.Lock()
	defer m.mu.Unlock()
	env := make(expr.Env, len(x.env))
	for k, v := range x.env {
		env[k] = v
	}
	return env
}

func isClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func closeOnce(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// stopAllHosts stops every live shared host process during Shutdown.
func (m *Manager) stopAllHosts(ctx context.Context) {
	m.mu.Lock()
	ids := make([]string, 0, len(m.hosts))
	for id := range m.hosts {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(installID string) {
			defer wg.Done()
			_ = m.StopHost(ctx, installID)
		}(id)
	}
	wg.Wait()
}
