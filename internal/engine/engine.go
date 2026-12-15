// Package engine runs installed engines and services as supervised
// processes: it picks a port, builds the command line from the recipe,
// waits for health, and stops or frees them according to the recipe's
// lifecycle. Scheduling (which instance to evict for which) builds on top
// of this in a later phase.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/amenyxia/llbox/internal/detect"
	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/proc"
	"github.com/amenyxia/llbox/internal/recipe"
)

// Instance states.
const (
	StateStarting = "starting"
	StateReady    = "ready"
	StateStopping = "stopping"
	StateStopped  = "stopped"
	StateFailed   = "failed"
)

// Errors.
var (
	ErrNotFound   = errors.New("instance not found")
	ErrNotReady   = errors.New("install is not ready")
	ErrRunning    = errors.New("already running")
	ErrNoFree     = errors.New("this engine has no free action; it can only be stopped")
	ErrBadRequest = errors.New("invalid start request")
)

// Model identifies what a runner instance serves.
type Model struct {
	ID   string `json:"id"`
	Path string `json:"path,omitempty"`
}

// Instance is one running (or recently stopped) process.
type Instance struct {
	ID        string    `json:"id"` // install id, or install id + "/" + model id
	InstallID string    `json:"install_id"`
	Kind      string    `json:"kind"`
	Model     *Model    `json:"model,omitempty"`
	Port      int       `json:"port"`
	PID       int       `json:"pid"`
	State     string    `json:"state"`
	Error     string    `json:"error,omitempty"`
	Output    string    `json:"output,omitempty"` // last output lines when it failed to start
	Started   time.Time `json:"started"`
	Ready     time.Time `json:"ready,omitzero"`
	Freed     bool      `json:"freed,omitempty"` // free action ran; process still up

	proc      *proc.Process
	logPath   string
	recipe    *recipe.Recipe
	env       expr.Env
	req       StartRequest
	host      *hostProcess
	done      chan struct{} // closed by watch() once final state is written
	cleanedUp bool
}

// StartRequest configures a start.
type StartRequest struct {
	Model  *Model         // runners: required
	Params []recipe.Param // extra engine flags
}

// Publisher receives instance events.
type Publisher interface{ Publish(typ string, data any) }

// Manager owns all instances on this node.
type Manager struct {
	inst   *installer.Service
	facts  *detect.Cache
	events Publisher
	logDir string
	log    *slog.Logger
	http   *http.Client
	models string // the models folder, ${{ models }} in recipes

	mu                 sync.Mutex
	instances          map[string]*Instance
	hosts              map[string]*hostProcess
	preserveOnShutdown bool
	handoffPath        string
	stopCh             chan struct{}
}

// SetModelsDir sets the models folder recipes see as ${{ models }}.
func (m *Manager) SetModelsDir(dir string) { m.models = dir }

// New creates a Manager. logDir receives one log file per instance.
func New(inst *installer.Service, facts *detect.Cache, events Publisher, logDir string, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{
		inst: inst, facts: facts, events: events, logDir: logDir, log: log,
		http: &http.Client{
			Timeout:   30 * time.Second,
			Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 8},
		},
		instances: map[string]*Instance{},
		hosts:     map[string]*hostProcess{},
		stopCh:    make(chan struct{}),
	}
}

func instanceID(installID string, m *Model) string {
	if m == nil {
		return installID
	}
	return installID + "/" + m.ID
}

// InstanceID returns the id an instance of installID serving modelID ("" for
// services) has.
func InstanceID(installID, modelID string) string {
	if modelID == "" {
		return installID
	}
	return installID + "/" + modelID
}

// Unfree marks a freed instance as holding its memory again (it reloads on
// its next request). It is a no-op for instances that aren't freed.
func (m *Manager) Unfree(id string) error {
	m.mu.Lock()
	x, ok := m.instances[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	changed := x.Freed
	x.Freed = false
	m.mu.Unlock()
	if changed {
		m.publish(x)
	}
	return nil
}

// ActionEnv returns a copy of a live instance's expression environment
// (port, model, install_dir, binary, facts…) and its recipe, for running the
// recipe's actions against it.
func (m *Manager) ActionEnv(id string) (expr.Env, *recipe.Recipe, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.instances[id]
	if !ok || (x.State != StateReady && x.State != StateStarting) {
		return nil, nil, ErrNotFound
	}
	env := make(expr.Env, len(x.env))
	for k, v := range x.env {
		env[k] = v
	}
	return env, x.recipe, nil
}

// Meta reports an instance's recipe lifecycle: whether it can free memory
// without stopping, and its preferred eviction mode.
func (m *Manager) Meta(id string) (canFree bool, prefer string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.instances[id]
	if !ok {
		return false, "", ErrNotFound
	}
	return x.recipe.Lifecycle.Free.Kind != 0 || x.recipe.Lifecycle.Unload.Kind != 0, x.recipe.Lifecycle.Prefer, nil
}

// Start launches an install. It returns once the process is running; the
// instance becomes ready (or failed) in the background.
func (m *Manager) Start(ctx context.Context, installID string, req StartRequest) (*Instance, error) {
	in, err := m.inst.Get(ctx, installID)
	if err != nil {
		return nil, err
	}
	if in.Status != installer.StatusReady {
		return nil, fmt.Errorf("%w (%s)", ErrNotReady, in.Status)
	}
	r, err := in.Recipe()
	if err != nil {
		return nil, err
	}
	if in.Kind == "runner" && (req.Model == nil || req.Model.ID == "") {
		return nil, fmt.Errorf("%w: a runner needs a model", ErrBadRequest)
	}
	if in.Kind == "service" {
		req.Model = nil
	}
	if in.Kind == "runner" && r.Lifecycle.SupportsHotSwitch() {
		return m.startHotSwitch(ctx, in, r, req)
	}
	id := instanceID(installID, req.Model)

	m.mu.Lock()
	if cur, ok := m.instances[id]; ok && (cur.State == StateStarting || cur.State == StateReady || cur.State == StateStopping) {
		m.mu.Unlock()
		return nil, ErrRunning
	}
	exclude := map[int]bool{}
	for _, x := range m.instances {
		if x.State != StateStopped && x.State != StateFailed {
			exclude[x.Port] = true
		}
	}
	port, err := proc.FreePort(exclude)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	x := &Instance{ID: id, InstallID: installID, Kind: in.Kind, Model: req.Model, Port: port,
		State: StateStarting, Started: time.Now(), recipe: r, req: cloneStartRequest(req), done: make(chan struct{})}
	m.instances[id] = x
	m.mu.Unlock()

	env := m.buildEnv(ctx, in, port, req.Model)
	m.mu.Lock()
	x.env = env
	if x.State == StateStopping {
		x.State = StateStopped
		close(x.done)
		m.mu.Unlock()
		return nil, context.Canceled
	}
	m.mu.Unlock()

	var cliParams []recipe.Param
	if req.Model != nil && req.Model.Path != "" && !launchUsesModelPath(r.Launch.Run) {
		cliParams = append(cliParams, recipe.Param{Key: "model", Value: req.Model.Path})
	}
	var extraEnv map[string]string
	for _, p := range req.Params {
		if strings.HasPrefix(p.Key, "env.") {
			k := strings.TrimPrefix(p.Key, "env.")
			if k == "" || strings.ContainsAny(k, "=\x00") {
				return nil, m.fail(x, fmt.Errorf("%w: invalid env parameter %q", ErrBadRequest, p.Key))
			}
			if extraEnv == nil {
				extraEnv = map[string]string{}
			}
			extraEnv[k] = p.Value
			continue
		}
		cliParams = append(cliParams, p)
	}
	argv, environ, err := r.LaunchArgv(env, cliParams)
	if err != nil {
		return nil, m.fail(x, err)
	}
	if len(extraEnv) > 0 {
		if environ == nil {
			environ = map[string]string{}
		}
		for k, v := range extraEnv {
			environ[k] = v
		}
	}
	healthURL, expect, err := r.HealthURL(env)
	if err != nil {
		return nil, m.fail(x, err)
	}
	if healthURL != "" {
		if err := checkLoopbackURL(healthURL); err != nil {
			return nil, m.fail(x, err)
		}
	}
	if err := os.MkdirAll(m.logDir, 0o700); err != nil {
		return nil, m.fail(x, err)
	}
	logPath := filepath.Join(m.logDir, sanitize(id)+".log")
	m.log.Info("starting", "instance", id, "port", port, "argv", argv)
	p, err := proc.Start(proc.Spec{
		Name:    id,
		Argv:    argv,
		Env:     environ,
		Dir:     in.Dir,
		LogPath: logPath,
	})
	if err != nil {
		return nil, m.fail(x, err)
	}
	m.mu.Lock()
	x.proc, x.PID, x.logPath = p, p.PID(), logPath
	aborted := x.State == StateStopping
	m.mu.Unlock()
	if aborted {
		_ = p.Stop("TERM", 5*time.Second)
		<-p.Done()
		m.runCleanup(context.Background(), x)
		m.mu.Lock()
		x.State = StateStopped
		close(x.done)
		m.mu.Unlock()
		m.publish(x)
		return nil, context.Canceled
	}
	m.publish(x)

	timeout := r.Launch.ReadyTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	go m.watch(x, p, healthURL, expect, timeout)
	return m.snapshot(x), nil
}

func checkLoopbackURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("health URL %q must be http(s) on loopback", raw)
	}
	h := strings.ToLower(u.Hostname())
	ip := net.ParseIP(h)
	if h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("health URL %q must target loopback (127.0.0.1/localhost), not %s", raw, u.Host)
	}
	return nil
}

// watch waits for health, then for the process to exit.
func (m *Manager) watch(x *Instance, p *proc.Process, healthURL string, expect int, timeout time.Duration) {
	defer close(x.done)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-p.Done(); cancel() }()
	var err error
	if healthURL != "" {
		err = proc.WaitHealthy(ctx, p, healthURL, expect, timeout)
	}
	if err != nil {
		// Stop the failed process before exposing StateFailed so a new Start
		// cannot collide on VRAM or port while the old process is still exiting.
		_ = p.Stop("TERM", 5*time.Second)
		<-p.Done()
	}
	m.mu.Lock()
	if x.State == StateStarting {
		if err != nil {
			x.State = StateFailed
			x.Error, x.Output = startFailure(err)
		} else {
			x.State, x.Ready = StateReady, time.Now()
		}
	}
	m.mu.Unlock()
	m.publish(x)

	<-p.Done()
	cancel()
	m.runCleanup(context.Background(), x)
	m.mu.Lock()
	switch x.State {
	case StateStopping:
		x.State = StateStopped
	case StateReady, StateStarting:
		x.State = StateFailed
		if e := p.ExitErr(); e != nil {
			x.Error = "exited: " + e.Error()
		} else {
			x.Error = "exited unexpectedly"
		}
	}
	m.mu.Unlock()
	m.publish(x)
}

// startFailure turns a start error into a short message for people plus the
// engine's last output (when it exited on its own).
func startFailure(err error) (msg, output string) {
	var ee *proc.ExitedError
	if !errors.As(err, &ee) {
		return err.Error(), ""
	}
	msg = "The engine stopped while starting"
	if ee.Exit != nil {
		msg += " (" + ee.Exit.Error() + ")"
	}
	if r := ee.Reason(); r != "" {
		msg += ": " + r
	} else {
		msg += "."
	}
	return msg, strings.Join(ee.Tail, "\n")
}

func (m *Manager) fail(x *Instance, err error) error {
	msg, output := startFailure(err)
	m.mu.Lock()
	x.State, x.Error, x.Output = StateFailed, msg, output
	if x.done != nil {
		select {
		case <-x.done:
		default:
			close(x.done)
		}
	}
	m.mu.Unlock()
	m.publish(x)
	return err
}

// Stop ends an instance with the recipe's stop signal and grace period.
// For a hot-switchable runner model instance, Stop unloads the model without
// killing the shared host process; passing the install ID itself stops the
// shared host process.
func (m *Manager) Stop(ctx context.Context, id string) error {
	m.mu.Lock()
	x, ok := m.instances[id]
	if !ok {
		_, isHost := m.hosts[id]
		m.mu.Unlock()
		if isHost {
			return m.StopHost(ctx, id)
		}
		return ErrNotFound
	}
	if x.State == StateStopped || x.State == StateFailed {
		m.mu.Unlock()
		return nil
	}
	alreadyStopping := x.State == StateStopping
	x.State = StateStopping
	if x.host != nil {
		m.mu.Unlock()
		if !alreadyStopping {
			m.publish(x)
		}
		return m.stopHotSwitchInstance(ctx, x)
	}
	p := x.proc
	pid := x.PID
	done := x.done
	var sig string
	var grace time.Duration
	if x.recipe != nil {
		sig, grace = x.recipe.Lifecycle.Stop.Signal, x.recipe.Lifecycle.Stop.Grace
	}
	m.mu.Unlock()
	if !alreadyStopping {
		m.publish(x)
	}
	if sig == "" {
		sig = "TERM"
	}
	if grace <= 0 {
		grace = 10 * time.Second
	}
	var err error
	if p != nil {
		err = p.Stop(sig, grace)
	} else if pid > 0 && !alreadyStopping {
		return m.stopAdopted(ctx, x, pid, sig, grace)
	}
	if done != nil {
		select {
		case <-done:
			cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			m.runCleanup(cleanCtx, x)
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
		}
	} else {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		m.runCleanup(cleanCtx, x)
	}
	return err
}

func (m *Manager) stopAdopted(ctx context.Context, x *Instance, pid int, sig string, grace time.Duration) error {
	var err error
	p, findErr := os.FindProcess(pid)
	if findErr != nil {
		err = findErr
	} else if runtime.GOOS == "windows" {
		if kerr := p.Kill(); kerr != nil && !errors.Is(kerr, os.ErrProcessDone) {
			err = kerr
		}
	} else {
		normSig := strings.TrimPrefix(strings.ToUpper(sig), "SIG")
		if normSig == "KILL" {
			if kerr := p.Signal(syscall.SIGKILL); kerr != nil && !errors.Is(kerr, os.ErrProcessDone) && !errors.Is(kerr, syscall.ESRCH) {
				err = kerr
			}
		} else {
			termSig := syscall.SIGTERM
			if normSig == "INT" {
				termSig = syscall.SIGINT
			}
			serr := p.Signal(termSig)
			if serr != nil && !errors.Is(serr, os.ErrProcessDone) && !errors.Is(serr, syscall.ESRCH) {
				err = serr
			} else if serr == nil {
				deadline := time.Now().Add(grace)
				tick := time.NewTicker(50 * time.Millisecond)
				defer tick.Stop()
				exited := false
				for {
					if sigErr := p.Signal(syscall.Signal(0)); sigErr != nil && !errors.Is(sigErr, syscall.EPERM) {
						exited = true
						break
					}
					if time.Now().After(deadline) {
						break
					}
					select {
					case <-ctx.Done():
						err = ctx.Err()
					case <-tick.C:
						continue
					}
					break
				}
				if !exited {
					_ = p.Signal(syscall.SIGKILL)
					killDeadline := time.Now().Add(2 * time.Second)
					for time.Now().Before(killDeadline) {
						if sigErr := p.Signal(syscall.Signal(0)); sigErr != nil && !errors.Is(sigErr, syscall.EPERM) {
							break
						}
						time.Sleep(25 * time.Millisecond)
					}
				}
			}
		}
	}

	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	m.runCleanup(cleanCtx, x)
	m.mu.Lock()
	x.State = StateStopped
	if x.done != nil {
		select {
		case <-x.done:
		default:
			close(x.done)
		}
	}
	m.mu.Unlock()
	m.publish(x)
	return err
}

// Restart stops an instance (if running) and starts it again with its
// original install, model, and parameters.
func (m *Manager) Restart(ctx context.Context, id string) (*Instance, error) {
	m.mu.Lock()
	x, ok := m.instances[id]
	if !ok {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	installID := x.InstallID
	req := cloneStartRequest(x.req)
	m.mu.Unlock()

	if err := m.Stop(ctx, id); err != nil {
		return nil, err
	}
	return m.Start(ctx, installID, req)
}

type lifecycleExecSpec struct {
	Argv    []string `yaml:"argv"`
	Timeout string   `yaml:"timeout"`
}

func runLifecycleExec(ctx context.Context, kind string, spec *lifecycleExecSpec, env expr.Env) error {
	if len(spec.Argv) == 0 {
		return fmt.Errorf("%s exec action has empty argv", kind)
	}
	argv := make([]string, len(spec.Argv))
	for i, a := range spec.Argv {
		s, err := expr.Interpolate(a, env)
		if err != nil {
			return err
		}
		argv[i] = s
	}
	// Never allow unapproved privilege escalation from lifecycle hooks.
	for _, tok := range argv {
		base := strings.ToLower(filepath.Base(tok))
		switch strings.TrimSuffix(base, ".exe") {
		case "sudo", "doas", "pkexec", "su", "runas":
			return fmt.Errorf("%s exec action may not invoke %s", kind, base)
		}
	}
	timeout := 30 * time.Second
	if spec.Timeout != "" {
		if d, err := time.ParseDuration(spec.Timeout); err == nil && d > 0 && d <= 2*time.Minute {
			timeout = d
		}
	}
	ectx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ectx, argv[0], argv[1:]...)
	if dir, ok := env["install_dir"].(string); ok && dir != "" {
		cmd.Dir = dir
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if msg != "" {
			return fmt.Errorf("%s exec action: %w (%s)", kind, err, msg)
		}
		return fmt.Errorf("%s exec action: %w", kind, err)
	}
	return nil
}

func (m *Manager) runCleanup(ctx context.Context, x *Instance) {
	m.mu.Lock()
	if x.cleanedUp || x.recipe == nil || x.recipe.Lifecycle.Cleanup.Kind == 0 {
		m.mu.Unlock()
		return
	}
	x.cleanedUp = true
	node := x.recipe.Lifecycle.Cleanup
	id := x.ID
	env := make(expr.Env, len(x.env))
	for k, v := range x.env {
		env[k] = v
	}
	m.mu.Unlock()

	var spec struct {
		Exec *lifecycleExecSpec `yaml:"exec"`
	}
	if err := node.Decode(&spec); err != nil || spec.Exec == nil {
		m.log.Warn("lifecycle cleanup failed", "instance", id, "err", fmt.Errorf("unsupported cleanup hook (expected exec): %v", err))
		return
	}
	if err := runLifecycleExec(ctx, "cleanup", spec.Exec, env); err != nil {
		m.log.Warn("lifecycle cleanup failed", "instance", id, "err", err)
	}
}

// Free runs the recipe's free action (release memory, keep the process).
func (m *Manager) Free(ctx context.Context, id string) error {
	m.mu.Lock()
	x, ok := m.instances[id]
	if !ok || (x.proc == nil && x.PID <= 0) || x.State != StateReady {
		m.mu.Unlock()
		return ErrNotFound
	}
	node := x.recipe.Lifecycle.Free
	kind := "free"
	if node.Kind == 0 && x.recipe.Lifecycle.Unload.Kind != 0 {
		node = x.recipe.Lifecycle.Unload
		kind = "unload"
	}
	port := x.Port
	env := make(expr.Env, len(x.env))
	for k, v := range x.env {
		env[k] = v
	}
	h := x.host
	m.mu.Unlock()
	if node.Kind == 0 {
		return ErrNoFree
	}
	if h != nil {
		h.switchMu.Lock()
		err := m.runLifecycleNode(ctx, kind, node, port, env)
		h.switchMu.Unlock()
		if err != nil {
			return err
		}
	} else if err := m.runLifecycleNode(ctx, kind, node, port, env); err != nil {
		return err
	}
	m.mu.Lock()
	ready := m.instances[id] == x && x.State == StateReady
	if ready {
		x.Freed = true
	}
	m.mu.Unlock()
	if ready {
		m.publish(x)
	}
	return nil
}

// Evict frees or stops an instance per its recipe's preference (or mode
// "free"/"stop" when given).
func (m *Manager) Evict(ctx context.Context, id, mode string) error {
	m.mu.Lock()
	x, ok := m.instances[id]
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	if mode == "" {
		mode = x.recipe.Lifecycle.Prefer
	}
	if mode == "free" {
		if err := m.Free(ctx, id); err == nil || !errors.Is(err, ErrNoFree) {
			return err
		}
	}
	return m.Stop(ctx, id)
}

// List returns all known instances (running first, then by id).
func (m *Manager) List() []Instance {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Instance, 0, len(m.instances))
	for _, x := range m.instances {
		out = append(out, *m.snapshotLocked(x))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns one instance.
func (m *Manager) Get(id string) (*Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.instances[id]
	if !ok {
		return nil, ErrNotFound
	}
	return m.snapshotLocked(x), nil
}

// Logs returns the last n output lines of an instance.
func (m *Manager) Logs(id string, n int) ([]string, error) {
	m.mu.Lock()
	x, ok := m.instances[id]
	var p *proc.Process
	var logPath string
	if ok {
		p = x.proc
		logPath = x.logPath
	}
	m.mu.Unlock()
	if !ok {
		return nil, ErrNotFound
	}
	if p != nil {
		return p.Tail(n), nil
	}
	if logPath == "" {
		return nil, ErrNotFound
	}
	return tailLogFile(logPath, n)
}

const maxLogTailBytes = 2 << 20

func tailLogFile(path string, n int) ([]string, error) {
	if n == 0 {
		return []string{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	truncated := false
	if size := fi.Size(); size > maxLogTailBytes {
		if _, err := f.Seek(size-maxLogTailBytes, io.SeekStart); err != nil {
			return nil, err
		}
		truncated = true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLogTailBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLogTailBytes {
		data = data[len(data)-maxLogTailBytes:]
		truncated = true
	}
	if truncated {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	text := string(data)
	if text == "" {
		return []string{}, nil
	}
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	const maxRing = 1000
	if len(lines) > maxRing {
		lines = lines[len(lines)-maxRing:]
	}
	if n > 0 && n < len(lines) {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// Running reports whether any instance of install id is up.
func (m *Manager) Running(installID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.instances {
		if x.InstallID == installID && (x.State == StateStarting || x.State == StateReady || x.State == StateStopping) {
			return true
		}
	}
	if h, ok := m.hosts[installID]; ok && !h.stopping && !isClosed(h.done) {
		return true
	}
	return false
}

// Forget drops an install's stopped and failed instances from the list (the
// install is being removed). Live ones are left; stop them first.
func (m *Manager) Forget(installID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, x := range m.instances {
		if x.InstallID == installID && (x.State == StateStopped || x.State == StateFailed) {
			delete(m.instances, id)
		}
	}
}

// Shutdown stops every instance (used when the node stops), unless
// preserve-on-shutdown is enabled, in which case ready instances are saved to
// the handoff file and left running for the replacement process.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	preserve := m.preserveOnShutdown
	handoffPath := m.handoffPath
	if m.stopCh != nil {
		select {
		case <-m.stopCh:
		default:
			close(m.stopCh)
		}
	}
	m.mu.Unlock()
	if preserve {
		if handoffPath != "" {
			if err := m.SaveHandoff(handoffPath); err != nil {
				m.log.Error("save handoff failed", "path", handoffPath, "err", err)
			}
		} else {
			m.log.Warn("preserve-on-shutdown enabled without handoff path; leaving instances running without saving handoff")
		}
		var wg sync.WaitGroup
		for _, x := range m.List() {
			if x.State == StateStarting || x.State == StateStopping {
				wg.Add(1)
				go func(id string) { defer wg.Done(); _ = m.Stop(ctx, id) }(x.ID)
			}
		}
		wg.Wait()
		return
	}
	var wg sync.WaitGroup
	for _, x := range m.List() {
		if x.State == StateStarting || x.State == StateReady || x.State == StateStopping {
			wg.Add(1)
			go func(id string) { defer wg.Done(); _ = m.Stop(ctx, id) }(x.ID)
		}
	}
	wg.Wait()
	m.stopAllHosts(ctx)
}

func (m *Manager) buildEnv(ctx context.Context, in *installer.Install, port int, model *Model) expr.Env {
	env := installer.Env(m.facts.Get(ctx), in)
	env["port"] = port
	env["models"] = m.models
	if model != nil {
		mm := map[string]any{"id": model.ID, "path": model.Path, "file": model.Path, "dir": ""}
		if model.Path != "" {
			mm["dir"] = filepath.Dir(model.Path)
		}
		env["model"] = mm
	} else {
		env["model"] = map[string]any{}
	}
	return env
}

func cloneModel(m *Model) *Model {
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

func (m *Manager) snapshot(x *Instance) *Instance {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(x)
}

func cloneStartRequest(req StartRequest) StartRequest {
	return StartRequest{
		Model:  cloneModel(req.Model),
		Params: append([]recipe.Param(nil), req.Params...),
	}
}

func (m *Manager) snapshotLocked(x *Instance) *Instance {
	c := *x
	c.proc, c.logPath, c.recipe, c.env, c.done, c.req, c.host = nil, "", nil, nil, nil, StartRequest{}, nil
	c.cleanedUp = false
	return &c
}

func (m *Manager) publish(x *Instance) {
	if m.events != nil {
		m.events.Publish("instance.updated", m.snapshot(x))
	}
}

func sanitize(id string) string {
	return strings.NewReplacer("/", "__", `\`, "__", ":", "_").Replace(id)
}

func launchUsesModelPath(run []recipe.Arg) bool {
	for _, arg := range run {
		for _, v := range arg.Values {
			if strings.Contains(v, "model.path") || strings.Contains(v, "model.file") {
				return true
			}
		}
	}
	return false
}
