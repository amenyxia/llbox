package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"syscall"
	"time"

	"github.com/amenyxia/llbox/internal/installer"
)

const handoffVersion = 1

var adoptPollInterval = 2 * time.Second

// HandoffEntry records one live instance preserved across a binary hotswap.
type HandoffEntry struct {
	ID        string       `json:"id"`
	InstallID string       `json:"install_id"`
	Kind      string       `json:"kind"`
	Model     *Model       `json:"model,omitempty"`
	Port      int          `json:"port"`
	PID       int          `json:"pid"`
	Started   time.Time    `json:"started"`
	Freed     bool         `json:"freed,omitempty"`
	LogPath   string       `json:"log_path,omitempty"`
	Req       StartRequest `json:"req"`
}

// HandoffFile is the on-disk JSON state written during a hotswap shutdown and
// consumed once by the replacement process on startup.
type HandoffFile struct {
	Version   int            `json:"version"`
	SavedAt   time.Time      `json:"saved_at"`
	Instances []HandoffEntry `json:"instances"`
}

// SetPreserveOnShutdown controls whether Shutdown leaves running instances
// alive and writes a handoff file instead of stopping them.
func (m *Manager) SetPreserveOnShutdown(v bool) {
	m.mu.Lock()
	m.preserveOnShutdown = v
	m.mu.Unlock()
}

// SetHandoffPath sets the file path where Shutdown writes handoff state when
// preserve-on-shutdown is enabled.
func (m *Manager) SetHandoffPath(path string) {
	m.mu.Lock()
	m.handoffPath = path
	m.mu.Unlock()
}

// SaveHandoff atomically writes all StateReady instances to path with mode 0600.
func (m *Manager) SaveHandoff(path string) error {
	if path == "" {
		return errors.New("handoff path is empty")
	}
	m.mu.Lock()
	entries := make([]HandoffEntry, 0, len(m.instances))
	for _, x := range m.instances {
		if x.State != StateReady || x.PID <= 0 {
			continue
		}
		entries = append(entries, HandoffEntry{
			ID:        x.ID,
			InstallID: x.InstallID,
			Kind:      x.Kind,
			Model:     cloneModel(x.Model),
			Port:      x.Port,
			PID:       x.PID,
			Started:   x.Started,
			Freed:     x.Freed,
			LogPath:   x.logPath,
			Req:       cloneStartRequest(x.req),
		})
	}
	m.mu.Unlock()

	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })

	hf := HandoffFile{
		Version:   handoffVersion,
		SavedAt:   time.Now().UTC(),
		Instances: entries,
	}
	data, err := json.MarshalIndent(hf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".handoff-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// AdoptHandoff reads a handoff file at path, deletes it immediately so stale
// entries cannot be re-used twice, verifies each live instance, and registers
// healthy ones in m.instances as StateReady.
func (m *Manager) AdoptHandoff(ctx context.Context, path string) (int, error) {
	if path == "" {
		return 0, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	// Delete immediately so stale entries are never re-adopted on a later crash.
	if remErr := os.Remove(path); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
		m.log.Warn("handoff: failed to remove handoff file", "path", path, "err", remErr)
	}

	var hf HandoffFile
	if err := json.Unmarshal(data, &hf); err != nil {
		return 0, fmt.Errorf("parse handoff: %w", err)
	}
	if hf.Version != 0 && hf.Version != handoffVersion {
		return 0, fmt.Errorf("unsupported handoff version %d", hf.Version)
	}

	adopted := 0
	for _, entry := range hf.Instances {
		if entry.ID == "" || entry.InstallID == "" || entry.Port <= 0 || entry.PID <= 0 {
			m.log.Warn("handoff: skipping invalid entry", "id", entry.ID, "install", entry.InstallID, "port", entry.Port, "pid", entry.PID)
			continue
		}
		// 1) Verify the install still exists and is ready.
		in, err := m.inst.Get(ctx, entry.InstallID)
		if err != nil || in.Status != installer.StatusReady {
			m.log.Warn("handoff: skipping instance (install not ready)", "id", entry.ID, "install", entry.InstallID, "err", err)
			continue
		}
		r, err := in.Recipe()
		if err != nil {
			m.log.Warn("handoff: skipping instance (invalid recipe)", "id", entry.ID, "install", entry.InstallID, "err", err)
			continue
		}

		// 2) Verify the PID is still alive (Unix only).
		if runtime.GOOS == "windows" {
			m.log.Warn("handoff: skipping instance on non-Unix platform", "id", entry.ID, "pid", entry.PID)
			continue
		}
		p, err := os.FindProcess(entry.PID)
		if err != nil {
			continue
		}
		if sigErr := p.Signal(syscall.Signal(0)); sigErr != nil && !errors.Is(sigErr, syscall.EPERM) {
			m.log.Warn("handoff: skipping dead instance", "id", entry.ID, "pid", entry.PID, "err", sigErr)
			continue
		}

		// 3) Verify the health URL responds within 2s.
		model := entry.Req.Model
		if model == nil {
			model = entry.Model
		}
		env := m.buildEnv(ctx, in, entry.Port, model)
		healthURL, expect, err := r.HealthURL(env)
		if err != nil {
			m.log.Warn("handoff: skipping instance (health URL error)", "id", entry.ID, "err", err)
			continue
		}
		if healthURL == "" {
			healthURL = fmt.Sprintf("http://127.0.0.1:%d/health", entry.Port)
			expect = http.StatusOK
		}
		if err := checkLoopbackURL(healthURL); err != nil {
			m.log.Warn("handoff: skipping instance (non-loopback health URL)", "id", entry.ID, "url", healthURL, "err", err)
			continue
		}
		if !checkHandoffHealth(ctx, healthURL, expect) {
			m.log.Warn("handoff: skipping unhealthy instance", "id", entry.ID, "pid", entry.PID, "url", healthURL)
			continue
		}

		kind := entry.Kind
		if kind == "" {
			kind = in.Kind
		}
		req := cloneStartRequest(entry.Req)
		if req.Model == nil && entry.Model != nil {
			req.Model = cloneModel(entry.Model)
		}

		logPath := entry.LogPath
		if logPath == "" && m.logDir != "" {
			logPath = filepath.Join(m.logDir, sanitize(entry.ID)+".log")
		}

		m.mu.Lock()
		if cur, exists := m.instances[entry.ID]; exists && (cur.State == StateStarting || cur.State == StateReady || cur.State == StateStopping) {
			m.mu.Unlock()
			continue
		}
		x := &Instance{
			ID:        entry.ID,
			InstallID: entry.InstallID,
			Kind:      kind,
			Model:     cloneModel(entry.Model),
			Port:      entry.Port,
			PID:       entry.PID,
			State:     StateReady,
			Started:   entry.Started,
			Ready:     time.Now(),
			Freed:     entry.Freed,
			proc:      nil,
			logPath:   logPath,
			recipe:    r,
			env:       env,
			req:       req,
			done:      make(chan struct{}),
		}
		m.instances[entry.ID] = x
		if m.stopCh == nil {
			m.stopCh = make(chan struct{})
		}
		stopCh := m.stopCh
		m.mu.Unlock()
		go m.watchAdopted(x, stopCh)
		m.publish(x)
		adopted++
	}
	return adopted, nil
}

func pidAlive(pid int) bool {
	if runtime.GOOS == "windows" || pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	sigErr := p.Signal(syscall.Signal(0))
	return sigErr == nil || errors.Is(sigErr, syscall.EPERM)
}

func (m *Manager) watchAdopted(x *Instance, stopCh <-chan struct{}) {
	tick := time.NewTicker(adoptPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-x.done:
			return
		case <-tick.C:
			if pidAlive(x.PID) {
				continue
			}
			m.mu.Lock()
			if m.instances[x.ID] != x || x.State != StateReady {
				m.mu.Unlock()
				return
			}
			m.mu.Unlock()
			m.runCleanup(context.Background(), x)
			m.mu.Lock()
			if m.instances[x.ID] != x || x.State != StateReady {
				m.mu.Unlock()
				return
			}
			x.State = StateFailed
			x.Freed = false
			x.Error = "exited unexpectedly"
			if x.done != nil {
				select {
				case <-x.done:
				default:
					close(x.done)
				}
			}
			m.mu.Unlock()
			m.publish(x)
			return
		}
	}
}

func checkHandoffHealth(ctx context.Context, rawURL string, expect int) bool {
	if expect == 0 {
		expect = http.StatusOK
	}
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode == expect
}
