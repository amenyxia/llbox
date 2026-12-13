package params

import "testing"

func bp(b bool) *bool { return &b }

func TestCustomAdd(t *testing.T) {
	// Nil catalog should yield a fresh catalog with custom params added.
	got := ApplyCustom(nil, []CustomParam{
		{Key: "my-flag"},
		{
			Key:     "mode",
			Label:   "Mode",
			Help:    "Execution mode",
			Type:    TypeChoice,
			Group:   "Sampling",
			Default: "fast",
			Unit:    "mode",
			Options: []string{"fast", "accurate"},
			Basic:   bp(false),
		},
		{Key: "ignored-hidden", Hidden: true},
	})

	if got == nil {
		t.Fatal("ApplyCustom returned nil")
	}
	if len(got.Params) != 2 {
		t.Fatalf("len(Params) = %d, want 2: %+v", len(got.Params), got.Params)
	}

	first := got.Params[0]
	if first.Key != "my-flag" || first.Type != TypeString || first.Group != "Custom" || first.Label != "my-flag" || !first.Basic {
		t.Fatalf("defaulted custom param = %+v", first)
	}

	second := got.Params[1]
	if second.Key != "mode" || second.Label != "Mode" || second.Help != "Execution mode" ||
		second.Type != TypeChoice || second.Group != "Sampling" || second.Default != "fast" ||
		second.Unit != "mode" || second.Basic || len(second.Options) != 2 ||
		second.Options[0].Value != "fast" || second.Options[1].Value != "accurate" {
		t.Fatalf("explicit custom param = %+v", second)
	}
}

func TestCustomOverride(t *testing.T) {
	origMin, origMax := 0.0, 100.0
	base := &Catalog{
		Engine: "llama-server",
		Params: []Param{
			{
				Key:     "ctx-size",
				Aliases: []string{"c"},
				Label:   "Context size",
				Help:    "Original help",
				Type:    TypeInt,
				Group:   "Context",
				Default: 4096,
				Unit:    "tokens",
				Min:     &origMin,
				Max:     &origMax,
				Basic:   true,
			},
		},
	}

	got := ApplyCustom(base, []CustomParam{
		{
			Key:     "C", // case-insensitive alias match -> matches ctx-size
			Label:   "Max Context",
			Help:    "Updated help",
			Type:    TypeChoice,
			Group:   "Core",
			Default: "8192",
			Unit:    "tok",
			Options: []string{"4096", "8192"},
			Min:     fp(1024),
			Max:     fp(32768),
			Step:    fp(1024),
		},
	})

	if len(got.Params) != 1 {
		t.Fatalf("len(Params) = %d, want 1", len(got.Params))
	}
	p := got.Params[0]
	if p.Key != "ctx-size" || p.Label != "Max Context" || p.Help != "Updated help" ||
		p.Type != TypeChoice || p.Group != "Core" || p.Default != "8192" || p.Unit != "tok" ||
		len(p.Options) != 2 || p.Min == nil || *p.Min != 1024 || p.Max == nil || *p.Max != 32768 ||
		p.Step == nil || *p.Step != 1024 || !p.Basic {
		t.Fatalf("overridden param = %+v", p)
	}

	// Original catalog must remain untouched (deep copy).
	if base.Params[0].Label != "Context size" || *base.Params[0].Min != 0 || *base.Params[0].Max != 100 ||
		base.Params[0].Step != nil || len(base.Params[0].Options) != 0 {
		t.Fatalf("base catalog mutated: %+v", base.Params[0])
	}
}

func TestCustomPromoteToBasicAndDemote(t *testing.T) {
	base := &Catalog{
		Engine: "llama-server",
		Params: []Param{
			{Key: "rope-freq-base", Label: "RoPE base", Type: TypeFloat, Group: GroupAdvanced, Basic: false, Discovered: true},
			{Key: "threads", Label: "Threads", Type: TypeInt, Group: "Compute", Basic: true},
		},
	}

	got := ApplyCustom(base, []CustomParam{
		{Key: "ROPE-FREQ-BASE", Basic: bp(true), Group: "Context"},
		{Key: "threads", Basic: bp(false)},
	})

	if !got.Params[0].Basic || got.Params[0].Group != "Context" {
		t.Fatalf("promoted param = %+v", got.Params[0])
	}
	if got.Params[1].Basic {
		t.Fatalf("demoted param = %+v", got.Params[1])
	}
	if base.Params[0].Basic || !base.Params[1].Basic {
		t.Fatalf("base catalog Basic flags mutated")
	}
}

func TestCustomHide(t *testing.T) {
	base := &Catalog{
		Engine: "llama-server",
		Params: []Param{
			{Key: "ctx-size", Aliases: []string{"c"}, Label: "Context", Type: TypeInt},
			{Key: "threads", Aliases: []string{"t"}, Label: "Threads", Type: TypeInt},
		},
	}

	got := ApplyCustom(base, []CustomParam{
		{Key: "CTX-SIZE", Hidden: true},
		{Key: "nonexistent", Hidden: true},
	})

	if len(got.Params) != 1 || got.Params[0].Key != "threads" {
		t.Fatalf("params after hide = %+v", got.Params)
	}
	if len(base.Params) != 2 {
		t.Fatalf("base catalog mutated: %+v", base.Params)
	}
}
