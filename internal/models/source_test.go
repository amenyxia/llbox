package models

import (
	"context"
	"strings"
	"testing"
)

func TestHFSource(t *testing.T) {
	for in, want := range map[string]string{
		"hf://unsloth/Qwen3-GGUF/Qwen3-Q4_K_M.gguf":        "unsloth/Qwen3-GGUF/Qwen3-Q4_K_M.gguf",
		"hf://org/repo@v1.2/sub/dir/m-00001-of-00002.gguf": "org/repo@v1.2/sub/dir/m-00001-of-00002.gguf",
	} {
		src, err := ParseHFSource(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if src.LocalPath() != want || src.String() != in {
			t.Errorf("%s: local %q string %q", in, src.LocalPath(), src.String())
		}
	}
	for _, bad := range []string{
		"unsloth/x/y.gguf", "hf://unsloth/x", "hf://a/b/../c.gguf", "hf://a/b//c.gguf", "hf://a/b/./c",
		"hf://../b/c.gguf", "hf://a/b/c\\d.gguf", "hf://a/b@ba!d/c", "hf://a/b//", "hf://a/b/\nx",
	} {
		if _, err := ParseHFSource(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A model file given as hf:// gets a fixed place in the models folder and
// remembers its source; bad references are refused.
func TestModelFileSource(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	m, err := s.Create(ctx, Model{ID: "q", InstallID: "i", Files: []File{{Path: "hf://org/repo/q.gguf", Role: RoleModel}}})
	if err != nil {
		t.Fatal(err)
	}
	if f := m.Files[0]; f.Path != "org/repo/q.gguf" || f.Source != "hf://org/repo/q.gguf" {
		t.Fatalf("file = %+v", f)
	}
	if _, err := s.Create(ctx, Model{ID: "bad", InstallID: "i", Files: []File{{Path: "x", Source: "hf://org/../x", Role: RoleModel}}}); err == nil {
		t.Fatal("bad source accepted")
	}
}

// INI files can name models by Hugging Face reference — hf:// or llama.cpp's
// hf-repo/hf-file — and export them back without local paths.
func TestINIHuggingFace(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	var asked []string
	paths := &Paths{HF: func(_ context.Context, repo, file string) ([]File, error) {
		asked = append(asked, repo+"|"+file)
		return []File{
			{Source: "hf://org/big/Q4/big-00001-of-00002.gguf", Role: RoleModel},
			{Source: "hf://org/big/Q4/big-00002-of-00002.gguf", Role: RoleOther},
			{Source: "hf://org/big/mmproj-F16.gguf", Role: RoleMMProj},
		}, nil
	}}
	ini := "[small]\nmodel = hf://org/small/s.gguf\nctx-size = 4096\n\n[big]\nhf-repo = org/big:Q4_K_M\n"
	res, err := s.ImportINI(ctx, "i", []byte(ini), nil, false, paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 2 || len(asked) != 1 || asked[0] != "org/big:Q4_K_M|" {
		t.Fatalf("created %v asked %v warnings %v", res.Created, asked, res.Warnings)
	}
	big, _ := s.Get(ctx, "big")
	if len(big.Files) != 3 || big.Files[0].Path != "org/big/Q4/big-00001-of-00002.gguf" || big.Files[1].Role != RoleMMProj ||
		big.Files[2].Role != RoleOther || big.Params["hf-repo"] != "" {
		t.Fatalf("big = %+v params %v", big.Files, big.Params)
	}
	out, err := s.ExportINI(ctx, "i", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "model = hf://org/small/s.gguf") || !strings.Contains(string(out), "mmproj = hf://org/big/mmproj-F16.gguf") {
		t.Fatalf("export:\n%s", out)
	}
	// Without a resolver, hf-repo is reported, not passed to the engine.
	res, _ = s.ImportINI(ctx, "j", []byte("[x]\nhf-repo = org/x\n"), nil, false, nil)
	x, _ := s.Get(ctx, "x")
	if x.Params["hf-repo"] != "" || !strings.Contains(strings.Join(res.Warnings, " "), "hf-repo") {
		t.Fatalf("x = %+v warnings %v", x.Params, res.Warnings)
	}
}

// Absolute paths inside the models folder become relative on import; those
// outside are kept and warned about.
func TestINIPortablePaths(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	paths := &Paths{
		IsPath: func(k string) bool { return k == "lora" },
		Rel: func(abs string) (string, bool) {
			r, ok := strings.CutPrefix(abs, "/srv/models/")
			return r, ok
		},
		Abs: func(rel string) (string, error) { return "/srv/models/" + rel, nil },
	}
	ini := "[a]\nmodel = /srv/models/a/a.gguf\nlora = /srv/models/l/x.gguf\n\n[b]\nmodel = /elsewhere/b.gguf\n"
	res, err := s.ImportINI(ctx, "i", []byte(ini), nil, false, paths)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Get(ctx, "a")
	if a.Files[0].Path != "a/a.gguf" || a.Params["lora"] != "l/x.gguf" {
		t.Fatalf("a = %+v %v", a.Files, a.Params)
	}
	if !strings.Contains(strings.Join(res.Warnings, " "), "outside the models folder") {
		t.Fatalf("warnings %v", res.Warnings)
	}
	abs, _ := s.ExportINI(ctx, "i", paths)
	if !strings.Contains(string(abs), "model = /srv/models/a/a.gguf") || !strings.Contains(string(abs), "lora = /srv/models/l/x.gguf") {
		t.Fatalf("absolute export:\n%s", abs)
	}
	portable, _ := s.ExportINI(ctx, "i", nil)
	if !strings.Contains(string(portable), "model = a/a.gguf") {
		t.Fatalf("portable export:\n%s", portable)
	}
}
