package hf

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/proc"
)

// DownloadSpec describes one `hf download` run.
type DownloadSpec struct {
	Repo, Revision string
	Include        []string // exact paths or globs → one `--include` each (required)
	Dest           string   // absolute local dir
	Expected       int64    // total bytes of the selected files (for progress); 0 = unknown
	Token          string   // passed as HF_TOKEN env (never on the command line)
	HighPerf       bool     // HF_XET_HIGH_PERFORMANCE=1
}

// pollInterval is how often progress is sampled from disk.
var pollInterval = time.Second

// downloadArgv builds the exact argument vector (no shell involved). The
// `--include=` form keeps a pattern that starts with "-" from being read as a
// flag.
func downloadArgv(hfPath string, s DownloadSpec) []string {
	argv := []string{hfPath, "download", s.Repo, "--local-dir", s.Dest}
	if s.Revision != "" {
		argv = append(argv, "--revision", s.Revision)
	}
	for _, inc := range s.Include {
		argv = append(argv, "--include="+inc)
	}
	return argv
}

// downloadEnv returns the environment additions. The token travels only here,
// never in argv (visible in `ps`).
func downloadEnv(s DownloadSpec) map[string]string {
	env := map[string]string{
		"HF_HUB_DISABLE_TELEMETRY":     "1",
		"HF_HUB_DISABLE_PROGRESS_BARS": "1", // tqdm's \r spam is useless in logs; we report progress ourselves
	}
	if s.Token != "" {
		env["HF_TOKEN"] = s.Token
	}
	if s.HighPerf {
		env["HF_XET_HIGH_PERFORMANCE"] = "1"
	}
	return env
}

func (s DownloadSpec) validate() error {
	if !repoRe.MatchString(s.Repo) {
		return fmt.Errorf("hf: invalid repo id %q", s.Repo)
	}
	if !filepath.IsAbs(s.Dest) {
		return fmt.Errorf("hf: destination %q must be absolute", s.Dest)
	}
	if strings.HasPrefix(s.Revision, "-") || strings.ContainsAny(s.Revision, "\x00\r\n") {
		return fmt.Errorf("hf: invalid revision %q", s.Revision)
	}
	if len(s.Include) == 0 {
		return errors.New("hf: no files selected (refusing to download a whole repository)")
	}
	for _, inc := range s.Include {
		if inc == "" || strings.HasPrefix(inc, "/") || strings.ContainsAny(inc, "\x00\r\n") {
			return fmt.Errorf("hf: invalid include pattern %q", inc)
		}
		for _, seg := range strings.Split(inc, "/") {
			if seg == ".." {
				return fmt.Errorf("hf: invalid include pattern %q", inc)
			}
		}
	}
	return nil
}

// Download runs `hf download <repo> --local-dir <dest> [--revision r]
// --include=… ` and streams its output lines to logf. Progress (0..1) comes
// from bytes on disk under Dest: files matching the includes plus hf's
// .cache/huggingface/download/*.incomplete files, polled every second. When
// ctx is canceled the process group is stopped (hf resumes next time) and
// ctx.Err() is returned. logf and progress may be nil.
func Download(ctx context.Context, hfPath string, spec DownloadSpec, logf func(string), progress func(float64)) error {
	if err := spec.validate(); err != nil {
		return err
	}
	if logf == nil {
		logf = func(string) {}
	}
	if progress == nil {
		progress = func(float64) {}
	}
	if err := os.MkdirAll(spec.Dest, 0o755); err != nil {
		return fmt.Errorf("hf: create destination: %w", err)
	}
	p, err := proc.Start(proc.Spec{
		Name: "hf download",
		Argv: downloadArgv(hfPath, spec),
		Env:  downloadEnv(spec),
		Dir:  spec.Dest,
	})
	if err != nil {
		return err
	}
	p.OnLine(logf)

	report := func() {
		if spec.Expected <= 0 {
			return
		}
		f := float64(bytesOnDisk(spec.Dest, spec.Include)) / float64(spec.Expected)
		if f > 0.999 {
			f = 0.999 // 1 only when hf says it is done
		}
		progress(f)
	}
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			report()
		case <-p.Done():
			if err := p.ExitErr(); err != nil {
				return fmt.Errorf("hf download failed: %w: %s", err, strings.Join(p.Tail(5), " | "))
			}
			progress(1)
			return nil
		case <-ctx.Done():
			_ = p.Stop("TERM", 5*time.Second)
			return ctx.Err()
		}
	}
}

// bytesOnDisk sums the size of finished files matching includes plus hf's
// in-flight .incomplete files.
func bytesOnDisk(dest string, includes []string) int64 {
	var total int64
	var globs []string
	for _, inc := range includes {
		if !strings.ContainsAny(inc, "*?[") {
			if st, err := os.Stat(filepath.Join(dest, filepath.FromSlash(inc))); err == nil && st.Mode().IsRegular() {
				total += st.Size()
			}
			continue
		}
		globs = append(globs, inc)
	}
	if len(globs) > 0 {
		_ = filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, rerr := filepath.Rel(dest, p)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel == ".cache" {
					return filepath.SkipDir
				}
				return nil
			}
			for _, g := range globs {
				if globMatch(g, rel) {
					if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
						total += info.Size()
					}
					break
				}
			}
			return nil
		})
	}
	inc := filepath.Join(dest, ".cache", "huggingface", "download")
	_ = filepath.WalkDir(inc, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".incomplete") {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func globMatch(pattern, name string) bool { return GlobMatch(pattern, name) }

// GlobMatch implements fnmatch as Python's huggingface_hub uses it: "*"
// matches any run of characters including "/", "?" matches one character,
// everything else is literal ("[...]" classes are not supported and are
// compared literally). Runs in O(len(pattern)*len(name)) worst case without
// exponential backtracking.
func GlobMatch(pattern, name string) bool {
	px, nx := 0, 0
	star, mark := -1, 0
	for nx < len(name) {
		switch {
		case px < len(pattern) && pattern[px] == '*':
			star, mark = px, nx
			px++
		case px < len(pattern) && (pattern[px] == '?' || pattern[px] == name[nx]):
			px++
			nx++
		case star >= 0:
			px = star + 1
			mark++
			nx = mark
		default:
			return false
		}
	}
	for px < len(pattern) && pattern[px] == '*' {
		px++
	}
	return px == len(pattern)
}
