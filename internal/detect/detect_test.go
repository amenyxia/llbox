package detect

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func fixture(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeRunner serves canned outputs keyed by "name arg arg"; a tool is
// "installed" iff it appears in have.
type fakeRunner struct {
	have map[string]bool
	outs map[string]string
	errs map[string]error
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	if f.have[name] {
		return "/usr/bin/" + name, nil
	}
	return "", errors.New("not found")
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	k := strings.Join(append([]string{name}, args...), " ")
	if e, ok := f.errs[k]; ok {
		return []byte(f.outs[k]), e
	}
	if o, ok := f.outs[k]; ok {
		return []byte(o), nil
	}
	return nil, errors.New("unexpected command: " + k)
}

func setPlatform(t *testing.T, os_, arch string) {
	oo, oa := goos, goarch
	goos, goarch = os_, arch
	t.Cleanup(func() { goos, goarch = oo, oa })
}

const nvQuery = "nvidia-smi --query-gpu=index,name,memory.total,compute_cap,driver_version --format=csv,noheader,nounits"

func TestParseNvidiaSMI(t *testing.T) {
	tests := []struct {
		file    string
		want    []GPU
		wantErr bool
	}{
		{"nvidia_smi_single.csv", []GPU{{0, "nvidia", "NVIDIA GeForce RTX 4090", 24564 << 20, false, "89", "560.35.03"}}, false},
		{"nvidia_smi_multi.csv", []GPU{
			{0, "nvidia", "NVIDIA GeForce RTX 4090", 24564 << 20, false, "89", "560.35.03"},
			{1, "nvidia", "NVIDIA GeForce RTX 3090", 24576 << 20, false, "86", "560.35.03"},
		}, false},
		{"nvidia_smi_nocap.csv", []GPU{{0, "nvidia", "Tesla K80", 11441 << 20, false, "", "470.256.02"}}, false},
	}
	for _, tc := range tests {
		got, err := parseNvidiaSMI(fixture(t, tc.file))
		if (err != nil) != tc.wantErr || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v err=%v", tc.file, got, err)
		}
	}
	if gs, err := parseNvidiaSMI("garbage\n"); err == nil || len(gs) != 0 {
		t.Errorf("garbage: %v %v", gs, err)
	}
	if gs, err := parseNvidiaSMI("0, Weird, Name, 1000, 7.5, 1.0\n"); err != nil || gs[0].Name != "Weird, Name" || gs[0].CudaArch != "75" {
		t.Errorf("comma name: %+v %v", gs, err)
	}
	if gs, _ := parseNvidiaSMI(""); len(gs) != 0 {
		t.Error("empty should yield none")
	}
}

func TestParseROCmSMI(t *testing.T) {
	gpus, err := parseROCmSMI(fixture(t, "rocm_smi.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []GPU{
		{0, "amd", "Radeon RX 7900 XTX", 25753026560, false, "", "6.8.5"},
		{1, "amd", "Radeon RX 7900 XT", 21458059264, false, "", "6.8.5"},
	}
	if !reflect.DeepEqual(gpus, want) {
		t.Errorf("got %+v", gpus)
	}
	for _, bad := range []string{"", "no json", "{not json"} {
		if _, err := parseROCmSMI(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestParseRocminfo(t *testing.T) {
	in := `Agent 1
  Name:                    AMD Ryzen 9
  Marketing Name:          AMD Ryzen 9 7950X
  Device Type:             CPU
*******
Agent 2
  Name:                    gfx1100
  Marketing Name:          Radeon RX 7900 XTX
  Device Type:             GPU
  Pool Info:
    Pool 1
      Segment:                 GLOBAL; FLAGS: COARSE GRAINED
      Size:                    25149440(0x17fc000) KB
    Pool 2
      Segment:                 GLOBAL; FLAGS: FINE GRAINED
      Size:                    131072(0x20000) KB
`
	got := parseRocminfo(in)
	want := []GPU{{0, "amd", "Radeon RX 7900 XTX", 25149440 * 1024, false, "", ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestVersionParsers(t *testing.T) {
	if v := parseNvccVersion(fixture(t, "nvcc_version.txt")); v != "12.8" {
		t.Errorf("nvcc %q", v)
	}
	if v := parseNvccVersion("garbage"); v != "" {
		t.Errorf("nvcc garbage %q", v)
	}
	for in, want := range map[string]string{"6.3.42134-a9a80e791\n": "6.3", "6.3.1-66": "6.3", "": "", "x": ""} {
		if v := parseHipconfig(in); v != want {
			t.Errorf("hipconfig %q = %q want %q", in, v, want)
		}
	}
}

func TestParseVulkanSummary(t *testing.T) {
	ver, gpus := parseVulkanSummary(fixture(t, "vulkaninfo_summary.txt"))
	if ver != "1.3.280" {
		t.Errorf("ver %q", ver)
	}
	if len(gpus) != 2 { // llvmpipe dropped
		t.Fatalf("gpus %+v", gpus)
	}
	if gpus[0].Vendor != "intel" || !gpus[0].Unified || gpus[0].Name != "Intel(R) Iris(R) Xe Graphics (ADL GT2)" || gpus[0].Driver != "Mesa 24.0.5" {
		t.Errorf("gpu0 %+v", gpus[0])
	}
	if gpus[1].Vendor != "nvidia" || gpus[1].Unified {
		t.Errorf("gpu1 %+v", gpus[1])
	}
}

func TestParseMemInfo(t *testing.T) {
	if v := parseMemInfo(fixture(t, "meminfo.txt")); v != 65753372*1024 {
		t.Errorf("got %d", v)
	}
	if parseMemInfo("nothing") != 0 || parseMemInfo("MemTotal:") != 0 || parseMemInfo("MemTotal: x kB") != 0 {
		t.Error("bad input should be 0")
	}
}

func TestParseCPUInfo(t *testing.T) {
	x := parseCPUInfo(fixture(t, "cpuinfo_x86_avx512.txt"))
	if x.Model != "AMD Ryzen 9 7940HS w/ Radeon 780M Graphics" || x.Threads != 4 || x.Cores != 2 {
		t.Errorf("x86 %+v", x)
	}
	for _, f := range []string{"avx", "avx2", "avx512", "avx512f", "avx512bw", "avx512vl", "avx512_vnni", "avx512_bf16", "fma", "f16c", "bmi2"} {
		if !contains(x.Flags, f) {
			t.Errorf("missing flag %s in %v", f, x.Flags)
		}
	}
	if contains(x.Flags, "neon") || contains(x.Flags, "sse") {
		t.Errorf("unexpected flags %v", x.Flags)
	}
	a := parseCPUInfo(fixture(t, "cpuinfo_arm64.txt"))
	if a.Threads != 4 || a.Cores != 4 || !strings.Contains(a.Model, "0xd0c") {
		t.Errorf("arm %+v", a)
	}
	if !reflect.DeepEqual(a.Flags, []string{"bf16", "dotprod", "fp16", "i8mm", "neon", "sve", "sve2"}) {
		t.Errorf("arm flags %v", a.Flags)
	}
	if e := parseCPUInfo(""); e.Threads != 0 || e.Flags != nil && len(e.Flags) != 0 {
		t.Errorf("empty %+v", e)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestAppleWorkingSet(t *testing.T) {
	tests := []struct{ ram, wired, want uint64 }{
		{16 * gib, 0, 16 * gib / 100 * 66},
		{64 * gib, 0, 64 * gib / 100 * 75},
		{128 * gib, 0, 128 * gib / 100 * 75},
		{32 * gib, 28000, 28000 * mib},
	}
	for _, tc := range tests {
		if got := appleWorkingSet(tc.ram, tc.wired); got != tc.want {
			t.Errorf("ram=%d wired=%d got %d want %d", tc.ram, tc.wired, got, tc.want)
		}
	}
}

func TestParseDarwinProfiler(t *testing.T) {
	gpus, metal, err := parseDarwinProfiler(fixture(t, "mac/system_profiler.json"), 16*gib, 0)
	if err != nil || !metal || len(gpus) != 1 {
		t.Fatalf("%+v %v %v", gpus, metal, err)
	}
	g := gpus[0]
	if g.Vendor != "apple" || g.Name != "Apple M2 Pro" || !g.Unified || g.VRAM != 16*gib/100*66 {
		t.Errorf("%+v", g)
	}
	gpus, metal, err = parseDarwinProfiler(fixture(t, "mac/system_profiler_intel.json"), 32*gib, 0)
	if err != nil || !metal || len(gpus) != 2 {
		t.Fatalf("%+v %v %v", gpus, metal, err)
	}
	if gpus[0].Vendor != "intel" || !gpus[0].Unified || gpus[0].VRAM != 1536*mib {
		t.Errorf("intel %+v", gpus[0])
	}
	if gpus[1].Vendor != "amd" || gpus[1].Unified || gpus[1].VRAM != 8*gib || gpus[1].Index != 1 {
		t.Errorf("amd %+v", gpus[1])
	}
	if _, _, err := parseDarwinProfiler("nope", 0, 0); err == nil {
		t.Error("expected error")
	}
}

func TestParseDarwinSysctlAndFlags(t *testing.T) {
	ram, cores, threads, brand := parseDarwinSysctl(fixture(t, "mac/sysctl_basic.txt"))
	if ram != 16*gib || cores != 10 || threads != 10 || brand != "Apple M2 Pro" {
		t.Errorf("%d %d %d %q", ram, cores, threads, brand)
	}
	flags := parseDarwinFlags(fixture(t, "mac/sysctl_hw_optional.txt"))
	if !reflect.DeepEqual(flags, []string{"bf16", "dotprod", "fp16", "i8mm", "neon"}) {
		t.Errorf("flags %v", flags)
	}
	if r, c, th, b := parseDarwinSysctl(""); r != 0 || c != 0 || th != 0 || b != "" {
		t.Error("empty")
	}
}

func linuxReadFile(cpuinfo string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		switch p {
		case "/proc/cpuinfo":
			return []byte(cpuinfo), nil
		case "/proc/meminfo":
			return []byte("MemTotal:       65753372 kB\n"), nil
		}
		return nil, os.ErrNotExist
	}
}

func TestDetectLinuxNvidiaMulti(t *testing.T) {
	setPlatform(t, "linux", "amd64")
	r := &fakeRunner{
		have: map[string]bool{"nvidia-smi": true, "nvcc": true, "vulkaninfo": true, "git": true, "c++": true},
		outs: map[string]string{
			nvQuery:                fixture(t, "nvidia_smi_multi.csv"),
			"nvcc --version":       fixture(t, "nvcc_version.txt"),
			"vulkaninfo --summary": fixture(t, "vulkaninfo_summary.txt"),
		},
	}
	dir := t.TempDir()
	f := Detect(context.Background(), Options{DataDir: filepath.Join(dir, "not", "yet"), Runner: r, ReadFile: linuxReadFile(fixture(t, "cpuinfo_x86_avx512.txt"))})
	if f.OS != "linux" || f.CPU.Threads != 4 || f.RAM != 65753372*1024 {
		t.Errorf("host %+v", f)
	}
	if len(f.GPUs) != 3 { // 2 nvidia + intel iGPU from vulkan
		t.Fatalf("gpus %+v", f.GPUs)
	}
	if f.GPUs[1].CudaArch != "86" || f.GPUs[2].Vendor != "intel" || f.GPUs[2].Index != 2 {
		t.Errorf("gpus %+v", f.GPUs)
	}
	if f.SDK.CUDA != "12.8" || f.SDK.Vulkan != "1.3.280" || f.SDK.Metal {
		t.Errorf("sdk %+v", f.SDK)
	}
	if f.Tools["git"] != "/usr/bin/git" || f.Tools["cxx"] != "/usr/bin/c++" || f.Tools["cmake"] != "" {
		t.Errorf("tools %v", f.Tools)
	}
	if _, ok := f.Tools["cmake"]; ok {
		t.Error("absent tool must be omitted")
	}
	if f.DiskFree == 0 {
		t.Errorf("disk free 0, warnings %v", f.Warnings)
	}
	env := f.Env()
	gpus := env["gpus"].([]any)
	if len(gpus) != 3 || gpus[0].(map[string]any)["cuda_arch"] != "89" {
		t.Errorf("env gpus %v", gpus)
	}
	if env["cpu"].(map[string]any)["threads"] != 4 || env["ram"] != int64(65753372*1024) {
		t.Errorf("env %v", env)
	}
}

func TestDetectNvidiaLegacyFallback(t *testing.T) {
	setPlatform(t, "linux", "amd64")
	const legacy = "nvidia-smi --query-gpu=index,name,memory.total,driver_version --format=csv,noheader,nounits"
	r := &fakeRunner{
		have: map[string]bool{"nvidia-smi": true},
		outs: map[string]string{legacy: "0, Tesla K80, 11441, 470.256.02\n"},
		errs: map[string]error{nvQuery: errors.New("exit status 2")},
	}
	f := Detect(context.Background(), Options{Runner: r, ReadFile: linuxReadFile(fixture(t, "cpuinfo_arm64.txt"))})
	if len(f.GPUs) != 1 || f.GPUs[0].Name != "Tesla K80" || f.GPUs[0].CudaArch != "" || f.GPUs[0].Driver != "470.256.02" {
		t.Errorf("%+v warnings %v", f.GPUs, f.Warnings)
	}
}

func TestDetectLinuxAMD(t *testing.T) {
	setPlatform(t, "linux", "amd64")
	r := &fakeRunner{
		have: map[string]bool{"rocm-smi": true, "hipconfig": true},
		outs: map[string]string{
			"rocm-smi --showproductname --showmeminfo vram --showdriverversion --json": fixture(t, "rocm_smi.json"),
			"hipconfig --version": fixture(t, "hipconfig_version.txt"),
		},
	}
	f := Detect(context.Background(), Options{Runner: r, ReadFile: linuxReadFile("")})
	if len(f.GPUs) != 2 || f.GPUs[0].Vendor != "amd" || f.SDK.ROCm != "6.3" {
		t.Errorf("%+v %+v", f.GPUs, f.SDK)
	}
	// Empty cpuinfo falls back to the runtime's thread count.
	if f.CPU.Threads != runtime.NumCPU() || f.CPU.Cores < 1 {
		t.Errorf("cpu %+v", f.CPU)
	}
}

func TestDetectFailuresBecomeWarnings(t *testing.T) {
	setPlatform(t, "linux", "amd64")
	r := &fakeRunner{
		have: map[string]bool{"nvidia-smi": true, "nvcc": true, "rocm-smi": true},
		errs: map[string]error{
			nvQuery: errors.New("boom"),
			"nvidia-smi --query-gpu=index,name,memory.total,driver_version --format=csv,noheader,nounits": errors.New("boom2"),
			"nvcc --version": errors.New("nvcc broke"),
			"rocm-smi --showproductname --showmeminfo vram --showdriverversion --json": errors.New("rocm broke"),
		},
	}
	f := Detect(context.Background(), Options{Runner: r, ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist }})
	if len(f.Warnings) < 4 {
		t.Errorf("warnings %v", f.Warnings)
	}
	if f.GPUs == nil || len(f.GPUs) != 0 || f.CPU.Threads < 1 {
		t.Errorf("%+v", f)
	}
}

func TestDetectDarwinAppleSilicon(t *testing.T) {
	setPlatform(t, "darwin", "arm64")
	r := &fakeRunner{
		have: map[string]bool{"sysctl": true, "system_profiler": true, "xcode-select": true, "git": true},
		outs: map[string]string{
			"sysctl -n hw.memsize hw.physicalcpu hw.logicalcpu machdep.cpu.brand_string": fixture(t, "mac/sysctl_basic.txt"),
			"sysctl hw.optional":                       fixture(t, "mac/sysctl_hw_optional.txt"),
			"sysctl -n iogpu.wired_limit_mb":           "0\n",
			"system_profiler SPDisplaysDataType -json": fixture(t, "mac/system_profiler.json"),
			"xcode-select -p":                          "/Library/Developer/CommandLineTools\n",
		},
	}
	f := Detect(context.Background(), Options{Runner: r})
	if f.CPU.Model != "Apple M2 Pro" || f.CPU.Cores != 10 || f.RAM != 16*gib {
		t.Errorf("host %+v", f)
	}
	if len(f.GPUs) != 1 || !f.GPUs[0].Unified || f.GPUs[0].VRAM != 16*gib/100*66 || !f.SDK.Metal || f.SDK.Xcode != "/Library/Developer/CommandLineTools" {
		t.Errorf("gpus %+v sdk %+v", f.GPUs, f.SDK)
	}
	if !contains(f.CPU.Flags, "neon") {
		t.Errorf("flags %v", f.CPU.Flags)
	}
	t.Logf("mac Env: %v", f.Env())

	// Explicit wired limit wins.
	r.outs["sysctl -n iogpu.wired_limit_mb"] = "12288\n"
	f = Detect(context.Background(), Options{Runner: r})
	if f.GPUs[0].VRAM != 12288*mib {
		t.Errorf("wired: %d", f.GPUs[0].VRAM)
	}

	// system_profiler failure still yields an Apple GPU on arm64.
	r.errs = map[string]error{"system_profiler SPDisplaysDataType -json": errors.New("x")}
	f = Detect(context.Background(), Options{Runner: r})
	if len(f.GPUs) != 1 || f.GPUs[0].Vendor != "apple" || !f.SDK.Metal || len(f.Warnings) == 0 {
		t.Errorf("fallback %+v %v", f.GPUs, f.Warnings)
	}
}

func TestDetectWindows(t *testing.T) {
	setPlatform(t, "windows", "amd64")
	r := &fakeRunner{have: map[string]bool{"powershell": true}, outs: map[string]string{}}
	for _, a := range []string{"x"} {
		_ = a
	}
	// Match the single powershell command regardless of script text.
	wr := &windowsFake{fakeRunner: r, out: fixture(t, "windows_cpu.json")}
	f := Detect(context.Background(), Options{Runner: wr})
	if f.CPU.Cores != 16 || f.CPU.Threads != 24 || f.RAM != 34173124608 || !strings.Contains(f.CPU.Model, "i7-13700K") {
		t.Errorf("%+v", f)
	}
	wr.out = "not json"
	f = Detect(context.Background(), Options{Runner: wr})
	if len(f.Warnings) == 0 || f.CPU.Threads < 1 {
		t.Errorf("%+v", f)
	}
	f = Detect(context.Background(), Options{Runner: &fakeRunner{}})
	if len(f.Warnings) == 0 {
		t.Error("expected warning without powershell")
	}
}

type windowsFake struct {
	*fakeRunner
	out string
}

func (w *windowsFake) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "powershell" {
		return []byte(w.out), nil
	}
	return w.fakeRunner.Run(ctx, name, args...)
}

func TestCache(t *testing.T) {
	setPlatform(t, "linux", "amd64")
	calls := 0
	c := NewCache(Options{Runner: &fakeRunner{}, ReadFile: func(p string) ([]byte, error) {
		if p == "/proc/meminfo" {
			calls++
		}
		return nil, os.ErrNotExist
	}})
	a := c.Get(context.Background())
	if b := c.Get(context.Background()); a != b || calls != 1 {
		t.Errorf("cache not reused, calls=%d", calls)
	}
	if n := c.Refresh(context.Background()); n == a || calls != 2 {
		t.Errorf("refresh did not re-detect, calls=%d", calls)
	}
}

func TestEnvShape(t *testing.T) {
	f := &Facts{OS: "linux", Arch: "amd64", Tools: map[string]string{"git": "/usr/bin/git"}}
	env := f.Env()
	for _, k := range []string{"os", "arch", "cpu", "ram", "gpus", "sdk", "tools", "disk_free"} {
		if _, ok := env[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if g := env["gpus"].([]any); g == nil || len(g) != 0 {
		t.Error("gpus should be empty non-nil list")
	}
	if env["tools"].(map[string]any)["git"] != "/usr/bin/git" {
		t.Error("tools")
	}
}

// TestDetectRealMachine runs with no fakes: it must return and report sane
// basics whatever tools happen to be installed.
func TestDetectRealMachine(t *testing.T) {
	f := Detect(context.Background(), Options{DataDir: t.TempDir()})
	if f.OS != runtime.GOOS || f.Arch != runtime.GOARCH {
		t.Errorf("os/arch %s/%s", f.OS, f.Arch)
	}
	if f.CPU.Threads < 1 || f.CPU.Cores < 1 || f.CPU.Cores > f.CPU.Threads {
		t.Errorf("cpu %+v", f.CPU)
	}
	if f.DiskFree == 0 || f.At.IsZero() {
		t.Errorf("disk/at %+v", f)
	}
	t.Logf("real Env: %v warnings: %v", f.Env(), f.Warnings)
}
