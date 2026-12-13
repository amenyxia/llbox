// Package svc installs, removes, queries and runs llbox as an OS service.
//
// There is exactly one persistence mechanism per OS, created only by an
// explicit `llbox install`: a systemd unit on Linux, a launchd job on macOS
// and a real Windows service on Windows (never a scheduled task, so no
// console window ever appears). Running the binary never installs anything.
package svc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/kardianos/service"

	"github.com/amenyxia/llbox/internal/fsperm"
	"github.com/amenyxia/llbox/internal/paths"
)

// ServiceName is the name under which llbox registers with the OS.
const ServiceName = "llbox"

// ErrAlreadyInstalled is returned by Install when a service named llbox
// already exists in the requested scope.
var ErrAlreadyInstalled = errors.New("llbox is already installed as a service")

// ErrBinaryKept is wrapped by the error Uninstall returns when the service was
// removed but the installed binary could not be deleted (for example because
// it is the executable that is running the uninstall).
var ErrBinaryKept = errors.New("installed binary was not removed")

// InstallOptions controls Install.
type InstallOptions struct {
	Scope   paths.Scope // User or System; Windows is always System (services are machine-wide)
	Here    bool        // keep the binary where it is (portable install)
	DataDir string      // "" = paths.DataDir(Scope)
	// RunAs is the account a Linux/macOS system service runs as; "" = the
	// user who invoked sudo. Ignored on Windows (LocalSystem) and for user
	// installs (which run as the current user).
	RunAs string
}

// Result describes a completed installation.
type Result struct{ BinaryPath, DataDir, ServiceName, Manager string }

// UninstallOptions controls Uninstall.
type UninstallOptions struct {
	Scope   paths.Scope
	Purge   bool
	DataDir string
}

// Status is the state of the llbox service in a scope.
type Status struct {
	Installed, Running bool
	Manager, Detail    string
}

// serviceCtl is the subset of service.Service that this package drives. It is
// an interface so tests can substitute a fake and never touch a real manager.
type serviceCtl interface {
	Install() error
	Uninstall() error
	Start() error
	Stop() error
	Status() (service.Status, error)
}

// env bundles every side effect so the install/uninstall logic can be tested
// without root, a service manager or touching real system paths.
type env struct {
	goos         string
	executable   func() (string, error)
	isPrivileged func() bool
	manager      func() string
	binaryPath   func(paths.Scope) string
	dataDir      func(paths.Scope) string
	newCtl       func(*service.Config) (serviceCtl, error)
	copyBinary   func(src, dst string) error
	runAsUser    func(runAs string) (string, error) // system scope, non-windows
	chownTree    func(dir, user string) error
	secureDir    func(dir string) error
	guiSession   func() bool // macOS: this user is logged in at the screen
}

func defaultEnv() *env {
	return &env{
		goos:         runtime.GOOS,
		executable:   os.Executable,
		isPrivileged: isPrivileged,
		manager:      service.Platform,
		binaryPath:   paths.BinaryPath,
		dataDir:      paths.DataDir,
		newCtl: func(c *service.Config) (serviceCtl, error) {
			return service.New(noopProgram{}, c)
		},
		copyBinary: atomicCopy,
		runAsUser:  invokingUser,
		chownTree:  chownTo,
		secureDir:  fsperm.SecureDir,
		guiSession: func() bool {
			return exec.Command("launchctl", "print", fmt.Sprintf("gui/%d", os.Getuid())).Run() == nil
		},
	}
}

type noopProgram struct{}

func (noopProgram) Start(service.Service) error { return nil }
func (noopProgram) Stop(service.Service) error  { return nil }

// effectiveScope applies the OS rule that Windows services are always
// machine-wide.
func effectiveScope(goos string, s paths.Scope) paths.Scope {
	if goos == "windows" {
		return paths.System
	}
	return s
}

// needsPrivilege reports whether managing a service in this scope needs
// root/administrator.
func needsPrivilege(goos string, s paths.Scope) bool {
	return effectiveScope(goos, s) == paths.System
}

func privilegeError(goos string) error {
	if goos == "windows" {
		return errors.New("installing a Windows service requires administrator rights: run this command from an elevated (Run as administrator) terminal")
	}
	return errors.New("a system-wide install requires root: re-run with sudo, or use --user for a per-user install")
}

// buildConfig is the kardianos configuration for llbox. It is pure so the
// per-OS decisions can be unit-tested.
func buildConfig(goos string, scope paths.Scope, exe, dataDir, runAs string) *service.Config {
	scope = effectiveScope(goos, scope)
	opt := service.KeyValue{
		"UserService": scope == paths.User && goos != "windows",
	}
	cfg := &service.Config{
		Name:        ServiceName,
		DisplayName: "llbox",
		Description: "llbox local LLM server manager",
		Executable:  exe,
		Arguments:   []string{"serve", "--data-dir", dataDir},
		Option:      opt,
	}
	switch goos {
	case "windows":
		// Restart after a crash; runs as LocalSystem with no console.
		opt["OnFailure"] = "restart"
		opt["OnFailureDelayDuration"] = "5s"
		opt["OnFailureResetPeriod"] = 60
	case "darwin":
		opt["RunAtLoad"] = true
		opt["KeepAlive"] = true
		// launchd opens the service's output files as the account it runs as,
		// which can't write to the default /var/log: the service would never
		// start (exit 78).
		opt["LogDirectory"] = filepath.Join(dataDir, "logs")
		if scope == paths.System {
			cfg.UserName = runAs
		}
	default:
		opt["Restart"] = "on-failure"
		wantedBy := "multi-user.target"
		if scope == paths.User {
			wantedBy = "default.target"
		} else {
			cfg.UserName = runAs
		}
		// kardianos/service hardcodes WantedBy=multi-user.target (which doesn't
		// exist on systemd --user instances, preventing auto-start on boot) and
		// RestartSec=120. Provide a clean unit template with RestartSec=5 and
		// the right target for the scope.
		opt["SystemdScript"] = systemdUnitTemplate(wantedBy)
	}
	return cfg
}

func systemdUnitTemplate(wantedBy string) string {
	return `[Unit]
Description={{.Description}}
ConditionFileIsExecutable={{.Path|cmdEscape}}
{{range $i, $dep := .Dependencies}}
{{$dep}} {{end}}
StartLimitIntervalSec=60
StartLimitBurst=10

[Service]
ExecStart={{.Path|cmdEscape}}{{range .Arguments}} {{.|cmd}}{{end}}
{{if .ChRoot}}RootDirectory={{.ChRoot|cmd}}
{{end}}{{if .WorkingDirectory}}WorkingDirectory={{.WorkingDirectory|cmdEscape}}
{{end}}{{if .UserName}}User={{.UserName}}
{{end}}{{if .ReloadSignal}}ExecReload=/bin/kill -{{.ReloadSignal}} "$MAINPID"
{{end}}{{if .PIDFile}}PIDFile={{.PIDFile|cmd}}
{{end}}{{if .Restart}}Restart={{.Restart}}
{{end}}RestartSec=5
EnvironmentFile=-/etc/sysconfig/{{.Name}}

[Install]
WantedBy=` + wantedBy + "\n"
}

// installed reports whether the service exists. Unknown states are errors
// rather than "not installed", so a flaky query can't lead to duplicates.
func installed(ctl serviceCtl) (bool, service.Status, error) {
	st, err := ctl.Status()
	switch {
	case err == nil:
		return true, st, nil
	case errors.Is(err, service.ErrNotInstalled):
		return false, service.StatusUnknown, nil
	default:
		return false, service.StatusUnknown, err
	}
}

// Check reports, without changing anything, why Install could not work here:
// missing rights, no account to run as, or (macOS) nobody logged in to run a
// per-user service for. Callers that prepare things first should ask.
func Check(o InstallOptions) error { return check(defaultEnv(), o) }

func check(e *env, o InstallOptions) error {
	scope := effectiveScope(e.goos, o.Scope)
	if needsPrivilege(e.goos, scope) && !e.isPrivileged() {
		return privilegeError(e.goos)
	}
	if e.goos == "darwin" && scope == paths.User && !e.guiSession() {
		return errors.New("a per-user service on a Mac only runs while you're logged in at its own screen, and you aren't (a remote login doesn't count). Log in there first, or make it a service of the whole Mac, which also runs when nobody is logged in: run the same command with sudo in front and --system at the end")
	}
	if scope == paths.System && e.goos != "windows" {
		if _, err := e.runAsUser(o.RunAs); err != nil {
			return err
		}
	}
	return nil
}

// Install registers llbox as a service and starts it. A failure after any
// step rolls back everything done so far.
func Install(o InstallOptions) (*Result, error) { return install(defaultEnv(), o) }

func install(e *env, o InstallOptions) (res *Result, err error) {
	scope := effectiveScope(e.goos, o.Scope)
	if err := check(e, o); err != nil {
		return nil, err
	}
	self, err := e.executable()
	if err != nil {
		return nil, fmt.Errorf("locate running executable: %w", err)
	}
	if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil {
		self = resolved
	}
	if o.Here && scope == paths.System {
		// A system service must run a binary only administrators can
		// replace; a user-writable path would let any local user swap in
		// code that runs with the service's privileges.
		return nil, errors.New("--here is only for per-user installs; system installs copy the binary to " + e.binaryPath(scope))
	}
	dataDir := o.DataDir
	if dataDir == "" {
		dataDir = e.dataDir(scope)
	}
	if dataDir, err = filepath.Abs(dataDir); err != nil {
		return nil, err
	}
	if err = checkDataDirCandidate(dataDir); err != nil {
		return nil, err
	}
	binPath := self
	if !o.Here {
		binPath = e.binaryPath(scope)
	}

	runAs := ""
	if scope == paths.System && e.goos != "windows" {
		if runAs, err = e.runAsUser(o.RunAs); err != nil {
			return nil, err
		}
	}
	cfg := buildConfig(e.goos, scope, binPath, dataDir, runAs)
	ctl, err := e.newCtl(cfg)
	if err != nil {
		return nil, fmt.Errorf("service manager: %w", err)
	}
	exists, _, err := installed(ctl)
	if err != nil {
		return nil, fmt.Errorf("check existing service: %w", err)
	}
	if exists {
		return nil, ErrAlreadyInstalled
	}

	// Undo actions run in reverse order if a later step fails.
	var undo []func()
	defer func() {
		if err == nil {
			return
		}
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}()

	if !o.Here && !sameFile(self, binPath) {
		_, statErr := os.Lstat(binPath)
		preexisting := statErr == nil
		if err = os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", filepath.Dir(binPath), err)
		}
		if err = e.copyBinary(self, binPath); err != nil {
			return nil, fmt.Errorf("install binary to %s: %w", binPath, err)
		}
		if !preexisting {
			undo = append(undo, func() { _ = os.Remove(binPath) })
		}
	}

	_, statErr := os.Stat(dataDir)
	if err = os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", dataDir, err)
	}
	if os.IsNotExist(statErr) {
		undo = append(undo, func() { _ = os.RemoveAll(dataDir) })
	}
	if err = e.secureDir(dataDir); err != nil {
		return nil, fmt.Errorf("secure data dir: %w", err)
	}
	if e.goos == "darwin" { // launchd writes the service's output there
		if err = os.MkdirAll(filepath.Join(dataDir, "logs"), 0o700); err != nil {
			return nil, fmt.Errorf("create log dir: %w", err)
		}
	}

	if runAs != "" {
		if err = e.chownTree(dataDir, runAs); err != nil {
			return nil, fmt.Errorf("chown data dir to %s: %w", runAs, err)
		}
	}

	if err = ctl.Install(); err != nil {
		return nil, fmt.Errorf("register service: %w", err)
	}
	undo = append(undo, func() { _ = ctl.Stop(); _ = ctl.Uninstall() })
	if err = ctl.Start(); err != nil {
		return nil, fmt.Errorf("start service: %w", err)
	}
	return &Result{BinaryPath: binPath, DataDir: dataDir, ServiceName: ServiceName, Manager: e.manager()}, nil
}

// Uninstall stops and removes the service and the installed binary. If the
// binary is the running executable it is kept and an error wrapping
// ErrBinaryKept is returned after everything else has been done.
func Uninstall(o UninstallOptions) error { return uninstall(defaultEnv(), o) }

func uninstall(e *env, o UninstallOptions) error {
	scope := effectiveScope(e.goos, o.Scope)
	if needsPrivilege(e.goos, scope) && !e.isPrivileged() {
		return privilegeError(e.goos)
	}
	dataDir := o.DataDir
	if dataDir == "" {
		dataDir = e.dataDir(scope)
	}
	binPath := e.binaryPath(scope)
	ctl, err := e.newCtl(buildConfig(e.goos, scope, binPath, dataDir, ""))
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	exists, _, err := installed(ctl)
	if err != nil {
		return fmt.Errorf("check existing service: %w", err)
	}
	if exists {
		_ = ctl.Stop() // may already be stopped
		if err := ctl.Uninstall(); err != nil && !errors.Is(err, service.ErrNotInstalled) {
			return fmt.Errorf("remove service: %w", err)
		}
	}

	var keptErr error
	if _, err := os.Lstat(binPath); err == nil {
		self, _ := e.executable()
		if sameFile(self, binPath) {
			keptErr = fmt.Errorf("%w: %s is the running executable; delete it manually", ErrBinaryKept, binPath)
		} else if err := os.Remove(binPath); err != nil {
			keptErr = fmt.Errorf("%w: %v", ErrBinaryKept, err)
		}
	}

	if o.Purge {
		if err := safeToPurge(dataDir); err != nil {
			return err
		}
		if err := checkDataDirCandidate(dataDir); err != nil {
			return err
		}
		if err := os.RemoveAll(dataDir); err != nil {
			return fmt.Errorf("purge data dir: %w", err)
		}
	}
	return keptErr
}

// QueryStatus reports whether the service exists and is running. It needs no
// elevated rights.
func QueryStatus(scope paths.Scope) (Status, error) { return queryStatus(defaultEnv(), scope) }

func queryStatus(e *env, scope paths.Scope) (Status, error) {
	scope = effectiveScope(e.goos, scope)
	st := Status{Manager: e.manager()}
	ctl, err := e.newCtl(buildConfig(e.goos, scope, e.binaryPath(scope), e.dataDir(scope), ""))
	if err != nil {
		return st, fmt.Errorf("service manager: %w", err)
	}
	ok, s, err := installed(ctl)
	if err != nil {
		return st, err
	}
	if !ok {
		st.Detail = "not installed"
		return st, nil
	}
	st.Installed = true
	switch s {
	case service.StatusRunning:
		st.Running = true
		st.Detail = "running"
	case service.StatusStopped:
		st.Detail = "stopped"
	default:
		st.Detail = "unknown state"
	}
	return st, nil
}

// runCmd runs a command and folds its output into the error.
func runCmd(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %w: %s", name, args, err, out)
	}
	return nil
}
