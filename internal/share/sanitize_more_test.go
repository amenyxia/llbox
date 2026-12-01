package share

import (
	"strings"
	"testing"
)

const (
	leakToken = "hf_abcdefghijklmnopqrstuvwxyz0123"
	leakPath  = "/home/alice/models/x.gguf"
)

// Everything that leaves the node must be free of credential-shaped text
// and local absolute paths, whichever field carries it.
func TestSanitizeCoversEveryTextField(t *testing.T) {
	recipeWith := func(extra string) string { return testRecipe + extra }
	cases := []struct {
		name   string
		mutate func(b *Bundle)
		leak   string
		skip   string
	}{
		{"note token", func(b *Bundle) { b.Note = "use " + leakToken }, leakToken, ""},
		{"note path", func(b *Bundle) { b.Note = "see " + leakPath }, "alice", ""},
		{"model notes token", func(b *Bundle) { b.Models[0].Notes = leakToken }, leakToken, ""},
		{"model notes path", func(b *Bundle) { b.Models[0].Notes = "at " + leakPath }, "alice", ""},
		{"param token value", func(b *Bundle) { b.Models[0].Params["x"] = leakToken }, leakToken, ""},
		{"param path value", func(b *Bundle) { b.Models[0].Params["model"] = leakPath }, "alice", ""},
		{"param secret name", func(b *Bundle) { b.Models[0].Params["api-key"] = "plain" }, "plain", ""},
		{"profile secret", func(b *Bundle) { b.Profiles = map[string]map[string]string{"p": {"hf-token": "plain", "ok": "1"}} }, "plain", ""},
		{"file name path", func(b *Bundle) { b.Models[0].Files[0].Name = "x" }, "", ""},
		{"recipe token", func(b *Bundle) { b.Recipe = recipeWith("# " + leakToken + "\n") }, leakToken, ""},
		{"recipe path", func(b *Bundle) { b.Recipe = recipeWith("# built in " + leakPath + "\n") }, "alice", ""},
		{"model name token", func(b *Bundle) { b.Models[0].Name = leakToken }, leakToken, ""},
		{"tag token", func(b *Bundle) { b.Models[0].Tags = []string{leakToken} }, leakToken, ""},
		{"tag path", func(b *Bundle) { b.Models[0].Tags = []string{leakPath} }, "alice", ""},
		{"hf file path", func(b *Bundle) { b.Models[0].Files[0].File = leakPath }, "alice", ""},
		{"hf repo token", func(b *Bundle) { b.Models[0].Files[0].Repo = leakToken }, leakToken, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}
			b := sampleBundle()
			b.Models[0].Params = map[string]string{"ctx-size": "8192"}
			tc.mutate(b)
			Sanitize(b)
			if tc.leak == "" {
				return
			}
			out, _ := b.JSON()
			if strings.Contains(string(out), tc.leak) {
				t.Fatalf("leaked %q in %s", tc.leak, out)
			}
		})
	}
}

func TestSanitizeNotesDescribeChanges(t *testing.T) {
	b := sampleBundle()
	b.Models[0].Params = map[string]string{"api-key": "x", "model": leakPath, "tok": leakToken, "ctx": "1"}
	b.Profiles = map[string]map[string]string{"only-secret": {"password": "p"}, "kept": {"a": "1"}}
	notes := Sanitize(b)
	if len(notes) < 4 {
		t.Fatalf("notes: %v", notes)
	}
	if _, ok := b.Profiles["only-secret"]; ok {
		t.Fatal("profile left empty after stripping was kept")
	}
	if b.Models[0].Params["model"] != "x.gguf" || b.Models[0].Params["ctx"] != "1" {
		t.Fatalf("params: %v", b.Models[0].Params)
	}
	// Sanitizing twice changes nothing.
	again := Sanitize(b)
	if len(again) != 0 {
		t.Fatalf("not idempotent: %v", again)
	}
}

func TestSecretRefsAreDropped(t *testing.T) {
	for _, v := range []string{
		"${secrets.hf}", "${ SECRET_X }", "{{ secrets.hf }}", "secret:hf", "secrets://hf", "$MY_API_TOKEN", "${HF_TOKEN}",
	} {
		if _, ok := cleanValue(v); ok {
			t.Errorf("secret reference %q kept", v)
		}
	}
	for _, v := range []string{"8192", "q4_k_m", "http://example.com/a/b", "0.7", "--flag value"} {
		if got, ok := cleanValue(v); !ok || got != v {
			t.Errorf("benign %q -> %q %v", v, got, ok)
		}
	}
	// Windows and UNC paths reduce to a base name.
	for in, want := range map[string]string{`C:\Users\bob\m.gguf`: "m.gguf", `\\srv\share\m.gguf`: "m.gguf", "~/m.gguf": "m.gguf", "/": ""} {
		got, ok := cleanValue(in)
		if want == "" {
			if ok {
				t.Errorf("%q kept as %q", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("%q -> %q %v", in, got, ok)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	mk := func(f func(b *Bundle)) *Bundle { b := sampleBundle(); f(b); return b }
	for name, b := range map[string]*Bundle{
		"version":          mk(func(b *Bundle) { b.Version = 2 }),
		"kind":             mk(func(b *Bundle) { b.Kind = "x" }),
		"recipe missing":   mk(func(b *Bundle) { b.Recipe = "" }),
		"recipe invalid":   mk(func(b *Bundle) { b.Recipe = "recipe: 1\nid: [" }),
		"model kind empty": mk(func(b *Bundle) { b.Kind = KindModel; b.Recipe = ""; b.Models = nil }),
		"dup id":           mk(func(b *Bundle) { b.Models = append(b.Models, b.Models[0]) }),
		"bad id":           mk(func(b *Bundle) { b.Models[0].ID = "../x" }),
		"file climbs out":  mk(func(b *Bundle) { b.Models[0].Files[0].Name = "a/../../b.gguf" }),
		"file absolute":    mk(func(b *Bundle) { b.Models[0].Files[0].Name = "/srv/b.gguf" }),
		"file backslash":   mk(func(b *Bundle) { b.Models[0].Files[0].Name = `a\b.gguf` }),
		"bad role":         mk(func(b *Bundle) { b.Models[0].Files[0].Role = "evil" }),
		"param newline":    mk(func(b *Bundle) { b.Models[0].Params["a"] = "x\ny" }),
		"param key =":      mk(func(b *Bundle) { b.Models[0].Params["a=b"] = "x" }),
		"param key [":      mk(func(b *Bundle) { b.Models[0].Params["[sect"] = "x" }),
		"profile name":     mk(func(b *Bundle) { b.Profiles = map[string]map[string]string{"../x": {}} }),
		"long note":        mk(func(b *Bundle) { b.Note = strings.Repeat("x", 5000) }),
		"name slash":       mk(func(b *Bundle) { b.Models[0].Name = "a/b" }),
		"too many files":   mk(func(b *Bundle) { b.Models[0].Files = make([]FileRef, MaxFiles+1) }),
	} {
		if err := b.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := sampleBundle().Validate(); err != nil {
		t.Fatal(err)
	}
}
