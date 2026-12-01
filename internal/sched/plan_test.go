package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/detect"
)

const gib = Bytes(1 << 30)

func mustPolicy(t *testing.T, y string) *Policy {
	t.Helper()
	p, err := ParsePolicy([]byte(y))
	if err != nil {
		t.Fatalf("policy: %v\n%s", err, y)
	}
	return p
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func model(install, id string, gpu0 Bytes, used int) Loaded {
	return Loaded{ID: install + "/" + id, InstallID: install, ModelID: id, Kind: "runner",
		Claims: Resources{"gpu0": gpu0}, Prefer: ViaStop, LastUsed: t0.Add(time.Duration(used) * time.Minute)}
}

func service(id string, gpu0 Bytes, used int) Loaded {
	return Loaded{ID: id, InstallID: id, Kind: "service", Claims: Resources{"gpu0": gpu0},
		CanFree: true, Prefer: ViaFree, LastUsed: t0.Add(time.Duration(used) * time.Minute)}
}

func target(install, id string, gpu0 Bytes) Target {
	tg := Target{InstallID: install, ModelID: id, Kind: "runner", Claims: Resources{"gpu0": gpu0}}
	tg.ID = install + "/" + id
	if id == "" {
		tg.ID, tg.Kind = install, "service"
	}
	return tg
}

func evicted(p Plan) string {
	var s []string
	for _, e := range p.Evict {
		s = append(s, e.ID+":"+e.Via)
	}
	return strings.Join(s, ",")
}

func TestPlan(t *testing.T) {
	capa := Resources{"gpu0": 24 * gib, "ram": 64 * gib}
	cases := []struct {
		name   string
		policy string
		loaded []Loaded
		target Target
		want   string // evictions
		fits   bool
		note   string // substring expected in notes
	}{
		{
			name:   "fits, nothing to do",
			loaded: []Loaded{model("llama", "small", 4*gib, 1)},
			target: target("llama", "big", 10*gib), want: "", fits: true,
		},
		{
			name:   "LRU eviction for room",
			loaded: []Loaded{model("llama", "a", 10*gib, 5), model("llama", "b", 10*gib, 1)},
			target: target("llama", "c", 10*gib), want: "llama/b:stop", fits: true,
		},
		{
			name:   "priority beats LRU",
			policy: "priority: {b: 10}",
			loaded: []Loaded{model("llama", "a", 10*gib, 5), model("llama", "b", 10*gib, 1)},
			target: target("llama", "c", 10*gib), want: "llama/a:stop", fits: true,
		},
		{
			name:   "service prefers free",
			loaded: []Loaded{service("comfyui", 16*gib, 1)},
			target: target("llama", "c", 12*gib), want: "comfyui:free", fits: true,
		},
		{
			name:   "policy prefer overrides recipe",
			policy: "prefer: {comfyui: stop}",
			loaded: []Loaded{service("comfyui", 16*gib, 1)},
			target: target("llama", "c", 12*gib), want: "comfyui:stop", fits: true,
		},
		{
			name:   "freed instance holds nothing",
			loaded: []Loaded{func() Loaded { s := service("comfyui", 16*gib, 1); s.Freed = true; return s }()},
			target: target("llama", "c", 20*gib), want: "", fits: true,
		},
		{
			name:   "swap group",
			policy: "groups: {chat: {mode: swap, members: [llama/*]}}",
			loaded: []Loaded{model("llama", "a", 2*gib, 1), service("comfyui", 2*gib, 1)},
			target: target("llama", "b", 2*gib), want: "llama/a:stop", fits: true,
		},
		{
			name:   "exclusive group evicts outsiders",
			policy: "groups: {big: {mode: exclusive, members: [Qwen-235B]}}",
			loaded: []Loaded{model("llama", "a", 2*gib, 1), service("comfyui", 2*gib, 1)},
			target: target("llama", "Qwen-235B", 2*gib), want: "llama/a:stop,comfyui:free", fits: true,
		},
		{
			name:   "exclusive member is evicted by outsiders",
			policy: "groups: {big: {mode: exclusive, members: [Qwen-235B]}}",
			loaded: []Loaded{model("llama", "Qwen-235B", 2*gib, 1)},
			target: target("llama", "small", 2*gib), want: "llama/Qwen-235B:stop", fits: true,
		},
		{
			name:   "persistent never evicted",
			policy: "groups: {keep: {mode: persistent, members: [embed]}}",
			loaded: []Loaded{model("llama", "embed", 20*gib, 0)},
			target: target("llama", "c", 10*gib), want: "", fits: false, note: "not enough memory",
		},
		{
			name: "first matching evict rule wins, with via",
			policy: `
groups: {chat: {mode: shared, members: [llama/*]}}
rules:
  - when: ${{ loading.kind == 'service' }}
    evict: {group: chat, via: stop}
  - when: ${{ true }}
    evict: {kind: service}
`,
			loaded: []Loaded{model("llama", "a", 2*gib, 1), service("comfyui", 2*gib, 1)},
			target: target("sd", "", 2*gib), want: "llama/a:stop", fits: true,
		},
		{
			name: "rule sees loading groups",
			policy: `
groups: {image: {mode: shared, members: [comfyui]}, chat: {mode: shared, members: ["*"]}}
rules:
  - when: ${{ 'image' in loading.groups }}
    evict: {target: "llama/*", via: free}
`,
			loaded: []Loaded{model("llama", "a", 2*gib, 1)},
			target: target("comfyui", "", 2*gib), want: "llama/a:stop", fits: true, // no free action → stop
		},
		{
			name:   "max_loaded",
			policy: "rules: [{max_loaded: 2}]",
			loaded: []Loaded{model("llama", "a", 1*gib, 3), model("llama", "b", 1*gib, 1), model("llama", "c", 1*gib, 2)},
			target: target("llama", "d", 1*gib), want: "llama/b:stop,llama/c:stop", fits: true,
		},
		{
			name:   "reserve counts",
			policy: "reserve: {gpu0: 4GiB}",
			loaded: []Loaded{model("llama", "a", 8*gib, 1)},
			target: target("llama", "b", 14*gib), want: "llama/a:stop", fits: true,
		},
		{
			name:   "too big for the node",
			target: target("llama", "huge", 40*gib), want: "", fits: false, note: "gpu0 short by 16GiB",
		},
		{
			name:   "unknown resource isn't checked",
			target: Target{ID: "x/y", InstallID: "x", ModelID: "y", Claims: Resources{"gpu3": 100 * gib}}, fits: true,
		},
		{
			name:   "only evicts holders of the short resource",
			loaded: []Loaded{{ID: "cpu/m", InstallID: "cpu", ModelID: "m", Claims: Resources{"ram": 30 * gib}}, model("llama", "a", 20*gib, 5)},
			target: target("llama", "b", 10*gib), want: "llama/a:stop", fits: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := mustPolicy(t, c.policy)
			plan := p.Plan(capa, c.loaded, c.target)
			if got := evicted(plan); got != c.want || plan.Fits != c.fits {
				t.Fatalf("evict = %q fits=%v, want %q fits=%v\nnotes: %v", got, plan.Fits, c.want, c.fits, plan.Notes)
			}
			if c.note != "" && !strings.Contains(strings.Join(plan.Notes, "\n"), c.note) {
				t.Fatalf("notes %v lack %q", plan.Notes, c.note)
			}
			if plan.Summary == "" {
				t.Fatal("no summary")
			}
		})
	}
}

func TestPlanAlreadyLoaded(t *testing.T) {
	p := &Policy{}
	l := model("llama", "a", 2*gib, 1)
	if plan := p.Plan(nil, []Loaded{l}, target("llama", "a", 2*gib)); !plan.Loaded || len(plan.Evict) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	l.Freed = true
	if plan := p.Plan(nil, []Loaded{l}, target("llama", "a", 2*gib)); plan.Loaded {
		t.Fatal("freed target should plan as a load")
	}
}

func TestSummary(t *testing.T) {
	p := &Policy{}
	plan := p.Plan(Resources{"gpu0": 24 * gib},
		[]Loaded{service("comfyui", 10*gib, 1), model("llama", "Gemma", 10*gib, 2)},
		target("llama", "Qwen-27B", 20*gib))
	want := "Loading Qwen-27B will free comfyui memory and stop llama/Gemma."
	if plan.Summary != want {
		t.Fatalf("summary = %q", plan.Summary)
	}
}

func TestIdleVictims(t *testing.T) {
	p := mustPolicy(t, `
groups: {keep: {mode: persistent, members: [embed]}}
rules:
  - idle: {target: comfyui, after: 10m}
  - idle: {after: 30m, via: stop}
`)
	now := t0.Add(time.Hour)
	loaded := []Loaded{
		service("comfyui", 1, 45),     // idle 15m, rule 1: its preference (free)
		model("llama", "a", 1, 40),    // idle 20m, rule 2 needs 30m
		model("llama", "b", 1, 10),    // idle 50m → stop
		model("llama", "embed", 1, 0), // persistent
		func() Loaded { s := service("svc", 1, 0); s.Starting = true; return s }(),
	}
	got := p.IdleVictims(loaded, now)
	var s []string
	for _, e := range got {
		s = append(s, e.ID+":"+e.Via)
	}
	if strings.Join(s, ",") != "comfyui:free,llama/b:stop" {
		t.Fatalf("idle = %v", s)
	}
}

func TestParsePolicyErrors(t *testing.T) {
	for _, y := range []string{
		"groups: {a: {mode: weird, members: [x]}}",
		"groups: {a: {mode: swap}}",
		"groups: {'bad name': {mode: swap, members: [x]}}",
		"rules: [{evict: {group: nope}}]",
		"rules: [{evict: {}}]",
		"rules: [{max_loaded: 2, idle: {after: 5m}}]",
		"rules: [{idle: {after: 10s}}]",
		"rules: [{when: '${{ loading.id ==  }}', max_loaded: 1}]",
		"rules: [{idle: {after: 5m}, when: 'true'}]",
		"rules: [{evict: {kind: x}}]",
		"claims: {a: {vram: 1GiB}}",
		"claims: {a: {gpu0: lots}}",
		"prefer: {a: maybe}",
		"unknown: 1",
	} {
		if _, err := ParsePolicy([]byte(y)); err == nil {
			t.Errorf("accepted %q", y)
		}
	}
	p := mustPolicy(t, "")
	if len(p.Rules) != 0 {
		t.Fatal("empty policy has rules")
	}
}

func TestPolicyRoundTrip(t *testing.T) {
	src := `
groups:
  chat: {mode: swap, members: ["llama/*"]}
priority: {Qwen-27B: 5}
claims: {comfyui: {gpu0: 8GiB, ram: 1.5GiB}}
prefer: {vllm: stop}
reserve: {gpu0: 512MiB}
rules:
  - when: ${{ loading.kind == 'service' }}
    evict: {group: chat, via: free}
  - idle: {after: 30m}
  - max_loaded: 3
`
	p := mustPolicy(t, src)
	out, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	q := mustPolicy(t, string(out))
	if q.Claims["comfyui"]["ram"] != Bytes(1.5*float64(gib)) || q.Reserve["gpu0"] != 512<<20 ||
		q.Rules[1].Idle.After.Duration != 30*time.Minute || q.Rules[0].Evict.Via != "free" || q.Rules[2].MaxLoaded != 3 {
		t.Fatalf("round trip lost data:\n%s", out)
	}
}

func TestParseBytes(t *testing.T) {
	for in, want := range map[string]Bytes{
		"24GiB": 24 * gib, "24G": 24 * gib, "24gb": 24e9, "512MiB": 512 << 20, "1.5GiB": Bytes(1.5 * float64(gib)), "100": 100,
	} {
		got, err := ParseBytes(in)
		if err != nil || got != want {
			t.Errorf("ParseBytes(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "lots", "-1G", "1P", "99999999999T"} {
		if _, err := ParseBytes(bad); err == nil {
			t.Errorf("ParseBytes(%q) accepted", bad)
		}
	}
}

func TestEstimate(t *testing.T) {
	f := &detect.Facts{RAM: 64 << 30, GPUs: []detect.GPU{{VRAM: 24 << 30}, {VRAM: 12 << 30}}}
	if c := Capacity(f); c["gpu0"] != 24*gib || c["gpu1"] != 12*gib || c["ram"] != 64*gib {
		t.Fatalf("capacity = %v", c)
	}
	e := Estimate(int64(9*gib), f, true)
	total := e["gpu0"] + e["gpu1"]
	if want := 9*gib + 9*gib/10 + estimateOverhead; total != want || e["gpu0"] != 2*e["gpu1"]+1 && e["gpu0"] != 2*e["gpu1"] && e["gpu0"] != 2*e["gpu1"]-1 {
		t.Fatalf("estimate = %v (total %v)", e, total)
	}
	if e := Estimate(int64(gib), f, false); e["ram"] == 0 || len(e) != 1 {
		t.Fatalf("cpu estimate = %v", e)
	}
	if Estimate(0, f, true) != nil {
		t.Fatal("unknown size should be nil")
	}
}
