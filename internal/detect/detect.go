// Package detect gathers hardware and toolchain facts (OS, CPU, RAM, GPUs,
// SDK versions, build tools) used by recipe expressions.
//
// Detection never fails as a whole: every probe runs under its own short
// timeout and a failed probe becomes a warning in Facts.Warnings. All external
// commands and file reads are injectable so tests use recorded fixtures.
package detect

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// probeTimeout bounds every external command so a hung driver tool cannot
// stall startup.
const probeTimeout = 5 * time.Second

// goos/goarch are variables so tests can exercise other platforms' probes.
var goos, goarch = runtime.GOOS, runtime.GOARCH

// CPU describes the host processor.
type CPU struct {
	Model   string   `json:"model"`
	Cores   int      `json:"cores"`   // physical
	Threads int      `json:"threads"` // logical
	Flags   []string `json:"flags"`   // lowercased: avx2, avx512f, fma, f16c, neon, sve, ... (subset that matters for builds)
}

// GPU describes one accelerator.
type GPU struct {
	Index    int    `json:"index"`
	Vendor   string `json:"vendor"` // nvidia | amd | intel | apple
	Name     string `json:"name"`
	VRAM     uint64 `json:"vram"`      // bytes; Apple: recommended working set (≈ 2/3–3/4 of RAM), flag Unified
	Unified  bool   `json:"unified"`   // shares system RAM (Apple, iGPUs)
	CudaArch string `json:"cuda_arch"` // nvidia compute capability without dot, e.g. "89"; else ""
	Driver   string `json:"driver"`
}

// SDK lists detected GPU/compiler SDK versions; empty means absent.
type SDK struct {
	CUDA   string `json:"cuda"`   // nvcc version "12.8" or ""
	ROCm   string `json:"rocm"`   // "6.3" or ""
	Vulkan string `json:"vulkan"` // loader/SDK version or ""
	Metal  bool   `json:"metal"`  // darwin with Metal-capable GPU
	Xcode  string `json:"xcode"`  // xcode-select -p path or ""
}

// Facts is a snapshot of the host.
type Facts struct {
	OS       string            `json:"os"`   // runtime.GOOS
	Arch     string            `json:"arch"` // runtime.GOARCH
	CPU      CPU               `json:"cpu"`
	RAM      uint64            `json:"ram"` // bytes
	GPUs     []GPU             `json:"gpus"`
	SDK      SDK               `json:"sdk"`
	Tools    map[string]string `json:"tools"`     // name → absolute path, absent tools omitted
	DiskFree uint64            `json:"disk_free"` // bytes free at Options.DataDir
	Warnings []string          `json:"warnings,omitempty"`
	At       time.Time         `json:"at"`
}

// Runner executes a command and returns its stdout. Tests inject fakes.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	LookPath(name string) (string, error)
}

// Options configures Detect.
type Options struct {
	DataDir  string                       // for DiskFree
	Runner   Runner                       // nil = real exec
	ReadFile func(string) ([]byte, error) // nil = os.ReadFile (/proc/cpuinfo, /proc/meminfo)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

func (execRunner) LookPath(name string) (string, error) { return exec.LookPath(name) }

// toolNames maps Facts.Tools keys to the executable probed on PATH.
var toolNames = []struct{ key, exe string }{
	{"git", "git"}, {"cmake", "cmake"}, {"ninja", "ninja"}, {"make", "make"},
	{"cc", "cc"}, {"cxx", "c++"}, {"uv", "uv"}, {"python3", "python3"},
	{"hf", "hf"}, {"nvcc", "nvcc"},
}

// detector carries the injected dependencies for one Detect run.
type detector struct {
	r        Runner
	readFile func(string) ([]byte, error)
	f        *Facts
}

func (d *detector) warn(format string, a ...any) {
	d.f.Warnings = append(d.f.Warnings, fmt.Sprintf(format, a...))
}

// run executes a command with the per-probe timeout, skipping it quietly
// (ok=false, nil err) when the executable is not installed.
func (d *detector) run(ctx context.Context, name string, args ...string) (out string, found bool, err error) {
	if _, lerr := d.r.LookPath(name); lerr != nil {
		return "", false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	b, err := d.r.Run(cctx, name, args...)
	return string(b), true, err
}

// Detect probes the host. It never fails; problems are reported in
// Facts.Warnings.
func Detect(ctx context.Context, o Options) *Facts {
	d := &detector{r: o.Runner, readFile: o.ReadFile, f: &Facts{
		OS: goos, Arch: goarch,
		GPUs: []GPU{}, Tools: map[string]string{}, At: time.Now(),
	}}
	if d.r == nil {
		d.r = execRunner{}
	}
	if d.readFile == nil {
		d.readFile = os.ReadFile
	}
	f := d.f

	switch f.OS {
	case "linux":
		d.linuxCPURAM()
	case "darwin":
		d.darwinHost(ctx)
	case "windows":
		d.windowsHost(ctx)
	}
	if f.CPU.Threads <= 0 {
		f.CPU.Threads = runtime.NumCPU()
	}
	if f.CPU.Cores <= 0 {
		f.CPU.Cores = f.CPU.Threads
	}
	if len(f.CPU.Flags) == 0 {
		f.CPU.Flags = fallbackFlags()
	}

	d.nvidia(ctx)
	d.amd(ctx)
	d.vulkan(ctx)
	d.sdks(ctx)

	for _, t := range toolNames {
		if p, err := d.r.LookPath(t.exe); err == nil && p != "" {
			f.Tools[t.key] = p
		}
	}
	f.DiskFree = diskFree(o.DataDir)
	if f.DiskFree == 0 {
		d.warn("disk: could not determine free space for %q", o.DataDir)
	}
	f.At = time.Now()
	return f
}

func (d *detector) linuxCPURAM() {
	b, err := d.readFile("/proc/cpuinfo")
	if err != nil {
		d.warn("cpu: %v", err)
	} else {
		d.f.CPU = parseCPUInfo(string(b))
	}
	b, err = d.readFile("/proc/meminfo")
	if err != nil {
		d.warn("ram: %v", err)
	} else if v := parseMemInfo(string(b)); v > 0 {
		d.f.RAM = v
	} else {
		d.warn("ram: MemTotal not found in /proc/meminfo")
	}
}

func (d *detector) nvidia(ctx context.Context) {
	out, found, err := d.run(ctx, "nvidia-smi",
		"--query-gpu=index,name,memory.total,compute_cap,driver_version", "--format=csv,noheader,nounits")
	if !found {
		return
	}
	if err != nil {
		// Old drivers reject compute_cap; retry without it.
		out, _, err = d.run(ctx, "nvidia-smi",
			"--query-gpu=index,name,memory.total,driver_version", "--format=csv,noheader,nounits")
		if err != nil {
			d.warn("nvidia-smi: %v", err)
			return
		}
		out = insertEmptyCap(out)
	}
	gpus, err := parseNvidiaSMI(out)
	if err != nil {
		d.warn("nvidia-smi: %v", err)
	}
	d.addGPUs(gpus)
}

func (d *detector) amd(ctx context.Context) {
	out, found, err := d.run(ctx, "rocm-smi", "--showproductname", "--showmeminfo", "vram", "--showdriverversion", "--json")
	if found && err == nil {
		gpus, perr := parseROCmSMI(out)
		if perr == nil && len(gpus) > 0 {
			d.addGPUs(gpus)
			return
		}
		if perr != nil {
			d.warn("rocm-smi: %v", perr)
		}
	} else if found {
		d.warn("rocm-smi: %v", err)
	}
	out, found, err = d.run(ctx, "rocminfo")
	if !found {
		return
	}
	if err != nil {
		d.warn("rocminfo: %v", err)
		return
	}
	d.addGPUs(parseRocminfo(out))
}

// vulkan records the loader version and adds Intel/AMD GPUs the vendor tools
// did not report (the common case for Linux iGPUs and Mesa-only AMD setups).
func (d *detector) vulkan(ctx context.Context) {
	out, found, err := d.run(ctx, "vulkaninfo", "--summary")
	if !found {
		return
	}
	if err != nil && out == "" {
		d.warn("vulkaninfo: %v", err)
		return
	}
	ver, devs := parseVulkanSummary(out)
	d.f.SDK.Vulkan = ver
	haveAMD := false
	for _, g := range d.f.GPUs {
		if g.Vendor == "amd" {
			haveAMD = true
		}
	}
	var extra []GPU
	for _, g := range devs {
		switch g.Vendor {
		case "intel":
			extra = append(extra, g)
		case "amd":
			if !haveAMD {
				extra = append(extra, g)
			}
		}
	}
	d.addGPUs(extra)
}

func (d *detector) sdks(ctx context.Context) {
	if out, found, err := d.run(ctx, "nvcc", "--version"); found {
		if err != nil {
			d.warn("nvcc: %v", err)
		} else {
			d.f.SDK.CUDA = parseNvccVersion(out)
		}
	}
	if out, found, err := d.run(ctx, "hipconfig", "--version"); found {
		if err != nil {
			d.warn("hipconfig: %v", err)
		} else {
			d.f.SDK.ROCm = parseHipconfig(out)
		}
	}
	if d.f.SDK.ROCm == "" && d.f.OS == "linux" {
		if b, err := d.readFile("/opt/rocm/.info/version"); err == nil {
			d.f.SDK.ROCm = parseHipconfig(string(b))
		}
	}
	if d.f.OS == "darwin" {
		if out, found, err := d.run(ctx, "xcode-select", "-p"); found && err == nil {
			d.f.SDK.Xcode = strings.TrimSpace(out)
		}
	}
}

// addGPUs appends GPUs, renumbering indexes so they stay unique across
// vendors while keeping the vendor's own numbering for the first batch.
func (d *detector) addGPUs(gpus []GPU) {
	for _, g := range gpus {
		if len(d.f.GPUs) > 0 {
			g.Index = len(d.f.GPUs)
		}
		d.f.GPUs = append(d.f.GPUs, g)
	}
}

// Env returns the expression environment for recipes (snake_case keys):
// os, arch, cpu{model,cores,threads,flags}, ram, gpus[{index,vendor,name,
// vram,unified,cuda_arch,driver}], sdk{cuda,rocm,vulkan,metal,xcode},
// tools{git:"/usr/bin/git",...} (missing tools absent → falsy), disk_free.
//
// Sizes and counts are plain int/int64 (not uint64) because expression
// engines handle mixed int arithmetic and comparisons most predictably.
func (f *Facts) Env() map[string]any {
	flags := append([]string{}, f.CPU.Flags...)
	gpus := make([]any, 0, len(f.GPUs))
	for _, g := range f.GPUs {
		gpus = append(gpus, map[string]any{
			"index": g.Index, "vendor": g.Vendor, "name": g.Name,
			"vram": int64(g.VRAM), "unified": g.Unified,
			"cuda_arch": g.CudaArch, "driver": g.Driver,
		})
	}
	tools := make(map[string]any, len(f.Tools))
	for k, v := range f.Tools {
		tools[k] = v
	}
	return map[string]any{
		"os": f.OS, "arch": f.Arch,
		"cpu": map[string]any{
			"model": f.CPU.Model, "cores": f.CPU.Cores, "threads": f.CPU.Threads, "flags": flags,
		},
		"ram":  int64(f.RAM),
		"gpus": gpus,
		"sdk": map[string]any{
			"cuda": f.SDK.CUDA, "rocm": f.SDK.ROCm, "vulkan": f.SDK.Vulkan,
			"metal": f.SDK.Metal, "xcode": f.SDK.Xcode,
		},
		"tools":     tools,
		"disk_free": int64(f.DiskFree),
	}
}

// Cache holds the last Facts; Refresh re-detects. Safe for concurrent use.
type Cache struct {
	mu    sync.Mutex
	opts  Options
	facts *Facts
}

// NewCache returns a Cache that detects lazily with o.
func NewCache(o Options) *Cache { return &Cache{opts: o} }

// Get returns the cached Facts, detecting on first use.
func (c *Cache) Get(ctx context.Context) *Facts {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.facts == nil {
		c.facts = Detect(ctx, c.opts)
	}
	return c.facts
}

// Cached returns the Facts already detected, or nil if nothing has been
// detected yet. It never runs a detection.
func (c *Cache) Cached() *Facts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.facts
}

// Refresh re-detects and replaces the cached Facts.
func (c *Cache) Refresh(ctx context.Context) *Facts {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.facts = Detect(ctx, c.opts)
	return c.facts
}

func sortedKeys(m map[string]bool) []string {
	s := make([]string, 0, len(m))
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}
