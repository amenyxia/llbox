package hf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/proc"
)

// cliPackage is the pip/uv requirement; hf_xet enables the fast Xet transfer.
const cliPackage = "huggingface_hub[hf_xet]"

// FindCLI locates the `hf` executable: PATH first, then ~/.local/bin/hf (where
// `uv tool install` and `pip install --user` put it, often off PATH for a
// service).
func FindCLI() (string, bool) {
	return findCLI(exec.LookPath, os.UserHomeDir, fileExists)
}

func findCLI(lookPath func(string) (string, error), home func() (string, error), exists func(string) bool) (string, bool) {
	exe := "hf"
	if runtime.GOOS == "windows" {
		exe = "hf.exe"
	}
	if p, err := lookPath(exe); err == nil && p != "" {
		return p, true
	}
	if h, err := home(); err == nil && h != "" {
		p := filepath.Join(h, ".local", "bin", exe)
		if exists(p) {
			return p, true
		}
	}
	return "", false
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// runner executes argv to completion, streaming output lines to logf.
type runner func(ctx context.Context, argv []string, logf func(string)) error

// InstallCLI installs `hf` with uv (`uv tool install "huggingface_hub[hf_xet]"`)
// and, if uv is missing or fails, with `python3 -m pip install --user`. It
// returns the path of the installed executable.
func InstallCLI(ctx context.Context, logf func(string)) (string, error) {
	return installCLI(ctx, logf, runProc, exec.LookPath, FindCLI)
}

// installPlan returns the ordered install attempts for this machine.
func installPlan(lookPath func(string) (string, error)) [][]string {
	var plan [][]string
	if uv, err := lookPath("uv"); err == nil {
		plan = append(plan, []string{uv, "tool", "install", "--upgrade", cliPackage})
	}
	py := "python3"
	if runtime.GOOS == "windows" {
		py = "python"
	}
	if p, err := lookPath(py); err == nil {
		plan = append(plan, []string{p, "-m", "pip", "install", "--user", "--upgrade", cliPackage})
	}
	return plan
}

func installCLI(ctx context.Context, logf func(string), run runner, lookPath func(string) (string, error), find func() (string, bool)) (string, error) {
	if logf == nil {
		logf = func(string) {}
	}
	plan := installPlan(lookPath)
	if len(plan) == 0 {
		return "", errors.New("hf: cannot install the hf CLI: neither uv nor python3 found on PATH (install uv from https://docs.astral.sh/uv/)")
	}
	var errs []string
	for _, argv := range plan {
		logf("$ " + strings.Join(argv, " "))
		if err := run(ctx, argv, logf); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			logf(fmt.Sprintf("install with %s failed: %v", filepath.Base(argv[0]), err))
			errs = append(errs, fmt.Sprintf("%s: %v", filepath.Base(argv[0]), err))
			continue
		}
		if p, ok := find(); ok {
			return p, nil
		}
		errs = append(errs, filepath.Base(argv[0])+": installed but hf not found on PATH or in ~/.local/bin")
	}
	return "", fmt.Errorf("hf: installing the hf CLI failed (%s)", strings.Join(errs, "; "))
}

// runProc runs argv under internal/proc and waits; cancelling ctx stops the
// whole process group.
func runProc(ctx context.Context, argv []string, logf func(string)) error {
	p, err := proc.Start(proc.Spec{Name: filepath.Base(argv[0]), Argv: argv})
	if err != nil {
		return err
	}
	p.OnLine(logf)
	select {
	case <-p.Done():
		if err := p.ExitErr(); err != nil {
			return fmt.Errorf("%w: %s", err, strings.Join(p.Tail(5), " | "))
		}
		return nil
	case <-ctx.Done():
		_ = p.Stop("TERM", 5*time.Second)
		return ctx.Err()
	}
}
