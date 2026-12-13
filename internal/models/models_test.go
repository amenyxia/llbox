package models

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/amenyxia/llbox/internal/store"
)

type aliasMap map[string]string

func (a aliasMap) Canonical(k string) string {
	if c, ok := a[k]; ok {
		return c
	}
	return k
}

var testAliases = aliasMap{"c": "ctx-size", "ngl": "n-gpu-layers", "ub": "ubatch-size", "np": "parallel", "sm": "split-mode", "md": "model-draft", "m": "model"}

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewStore(db)
}

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/models.ini")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCRUDAndValidation(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	m, err := s.Create(ctx, Model{ID: "Qwen-27B", InstallID: "llama", Files: []File{{Path: "/m/a.gguf", Role: "model"}}, Params: map[string]string{"c": "4096"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "Qwen-27B" || m.Tags == nil || m.CreatedAt.IsZero() {
		t.Fatalf("defaults: %+v", m)
	}
	if _, err := s.Create(ctx, Model{ID: "Qwen-27B", InstallID: "llama"}); !errors.Is(err, ErrExists) {
		t.Fatalf("dup: %v", err)
	}
	bad := []struct {
		name string
		m    Model
	}{
		{"empty id", Model{InstallID: "x"}},
		{"leading dash", Model{ID: "-a", InstallID: "x"}},
		{"slash id", Model{ID: "a/b", InstallID: "x"}},
		{"long id", Model{ID: strings.Repeat("a", 129), InstallID: "x"}},
		{"no install", Model{ID: "a"}},
		{"bad role", Model{ID: "a", InstallID: "x", Files: []File{{Path: "p", Role: "weird"}}}},
		{"empty path", Model{ID: "a", InstallID: "x", Files: []File{{Role: "model"}}}},
		{"bad param key", Model{ID: "a", InstallID: "x", Params: map[string]string{"a=b": "1"}}},
		{"multiline value", Model{ID: "a", InstallID: "x", Params: map[string]string{"a": "1\n2"}}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Create(ctx, tc.m)
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	s.Create(ctx, Model{ID: "Other", InstallID: "vllm"})

	name, tags := "Pretty", []string{"a", "b"}
	up, err := s.Update(ctx, "Qwen-27B", Patch{Name: &name, Tags: &tags})
	if err != nil || up.Name != "Pretty" || !reflect.DeepEqual(up.Tags, tags) || up.Params["c"] != "4096" {
		t.Fatalf("update: %+v %v", up, err)
	}
	empty := ""
	up, _ = s.Update(ctx, "Qwen-27B", Patch{Name: &empty})
	if up.Name != "Qwen-27B" {
		t.Fatalf("empty name should reset to id, got %q", up.Name)
	}
	badRole := []File{{Path: "p", Role: "x"}}
	if _, err := s.Update(ctx, "Qwen-27B", Patch{Files: &badRole}); err == nil {
		t.Fatal("bad patch accepted")
	}
	if _, err := s.Update(ctx, "nope", Patch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	got, _ := s.Get(ctx, "Qwen-27B")
	if got.Name != "Qwen-27B" || len(got.Files) != 1 {
		t.Fatalf("get: %+v", got)
	}
	if all, _ := s.List(ctx, ""); len(all) != 2 {
		t.Fatalf("list all = %d", len(all))
	}
	if l, _ := s.List(ctx, "vllm"); len(l) != 1 || l[0].ID != "Other" {
		t.Fatalf("list vllm = %+v", l)
	}
	if err := s.Delete(ctx, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "Other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if _, err := s.Get(ctx, "Other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted: %v", err)
	}
}

func TestLayersAndProfiles(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for _, sc := range []string{"", "bogus", "install:", "family:x/y", "tag:", "tag:x", "tag:x/", "tag:/x", "profile:"} {
		if err := s.SetLayer(ctx, sc, map[string]string{"a": "1"}); err == nil {
			t.Errorf("scope %q accepted", sc)
		}
		if err := s.DeleteLayer(ctx, sc); err == nil {
			t.Errorf("DeleteLayer(%q) accepted", sc)
		}
	}
	if layers, err := s.ListLayers(ctx, ""); err != nil || len(layers) != 0 || layers == nil {
		t.Fatalf("empty ListLayers = %v, %v", layers, err)
	}
	if p, err := s.GetLayer(ctx, "install:x"); err != nil || len(p) != 0 || p == nil {
		t.Fatalf("unset layer = %v, %v", p, err)
	}
	if p, err := s.GetLayer(ctx, TagScope("x", "vision")); err != nil || len(p) != 0 || p == nil {
		t.Fatalf("unset tag layer = %v, %v", p, err)
	}
	s.SetLayer(ctx, "profile:fast", map[string]string{"a": "1"})
	s.SetLayer(ctx, "profile:big", map[string]string{"a": "2"})
	s.SetLayer(ctx, "install:x", map[string]string{"a": "2"})
	s.SetLayer(ctx, TagScope("x_1", "vision"), map[string]string{"c": "3"})
	s.SetLayer(ctx, TagScope("xX1", "vision"), map[string]string{"c": "4"})
	s.SetLayer(ctx, TagScope("x_1", "alpha"), map[string]string{"c": "5"})
	if ps, _ := s.Profiles(ctx); !reflect.DeepEqual(ps, []string{"big", "fast"}) {
		t.Fatalf("profiles = %v", ps)
	}
	// ListLayers with prefix should match exact prefix (not treat "_" as wildcard) and order by scope.
	tagLayers, err := s.ListLayers(ctx, TagScope("x_1", ""))
	if err != nil {
		t.Fatal(err)
	}
	wantTagLayers := []Layer{
		{Scope: "tag:x_1/alpha", Params: map[string]string{"c": "5"}},
		{Scope: "tag:x_1/vision", Params: map[string]string{"c": "3"}},
	}
	if !reflect.DeepEqual(tagLayers, wantTagLayers) {
		t.Fatalf("ListLayers(tag:x_1/) = %+v, want %+v", tagLayers, wantTagLayers)
	}
	allLayers, err := s.ListLayers(ctx, "")
	if err != nil || len(allLayers) != 6 {
		t.Fatalf("ListLayers(\"\") = %+v, %v", allLayers, err)
	}
	if err := s.DeleteLayer(ctx, TagScope("x_1", "alpha")); err != nil {
		t.Fatal(err)
	}
	if p, err := s.GetLayer(ctx, TagScope("x_1", "alpha")); err != nil || len(p) != 0 {
		t.Fatalf("deleted tag layer still present: %v, %v", p, err)
	}
	// Deleting an already-absent valid scope is a no-op.
	if err := s.DeleteLayer(ctx, TagScope("x_1", "alpha")); err != nil {
		t.Fatalf("idempotent DeleteLayer err = %v", err)
	}
	s.SetLayer(ctx, "profile:big", nil)
	if ps, _ := s.Profiles(ctx); !reflect.DeepEqual(ps, []string{"fast"}) {
		t.Fatalf("profiles after delete = %v", ps)
	}
	if a, _ := s.ActiveProfile(ctx, "x"); a != "" {
		t.Fatalf("active = %q", a)
	}
	s.SetActiveProfile(ctx, "x", "fast")
	s.SetActiveProfile(ctx, "x", "fast2")
	if a, _ := s.ActiveProfile(ctx, "x"); a != "fast2" {
		t.Fatalf("active = %q", a)
	}
	s.SetActiveProfile(ctx, "x", "")
	if a, _ := s.ActiveProfile(ctx, "x"); a != "" {
		t.Fatalf("active after clear = %q", a)
	}
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	m, err := s.Create(ctx, Model{ID: "Qwen-1", InstallID: "ll", Tags: []string{"Qwen"}, Params: map[string]string{"c": "8192", "temp": "0.5", "jinja": ""}})
	if err != nil {
		t.Fatal(err)
	}
	s.SetLayer(ctx, "install:ll", map[string]string{"ctx-size": "2048", "flash-attn": "true", "ngl": "99"})
	s.SetLayer(ctx, "tag:ll/Qwen", map[string]string{"temp": "0.7", "top-p": "0.9"})
	s.SetLayer(ctx, "tag:ll/Other", map[string]string{"zzz": "1"})
	s.SetLayer(ctx, "tag:other/Qwen", map[string]string{"yyy": "1"})
	s.SetLayer(ctx, "profile:fast", map[string]string{"c": "1024", "top-p": "0.5"})
	s.SetActiveProfile(ctx, "ll", "fast")

	get := func(t *testing.T, eff []Effective, k string) Effective {
		t.Helper()
		for _, e := range eff {
			if e.Key == k {
				return e
			}
		}
		t.Fatalf("key %q missing in %+v", k, eff)
		return Effective{}
	}
	tests := []struct {
		name    string
		cat     Canonicalizer
		profile string
		req     map[string]string
		check   func(t *testing.T, eff []Effective)
	}{
		{"active profile with aliases", testAliases, "", nil, func(t *testing.T, eff []Effective) {
			var keys []string
			for _, e := range eff {
				keys = append(keys, e.Key)
			}
			if want := []string{"ctx-size", "flash-attn", "n-gpu-layers", "temp", "top-p", "jinja"}; !reflect.DeepEqual(keys, want) {
				t.Fatalf("keys = %v, want %v", keys, want)
			}
			c := get(t, eff, "ctx-size")
			if c.Value != "1024" || c.Source != "profile:fast" || !reflect.DeepEqual(c.Overridden, []string{"install", "model"}) {
				t.Fatalf("ctx-size = %+v", c)
			}
			if e := get(t, eff, "temp"); e.Value != "0.5" || e.Source != "model" || !reflect.DeepEqual(e.Overridden, []string{"tag:Qwen"}) {
				t.Fatalf("temp = %+v", e)
			}
			if e := get(t, eff, "top-p"); e.Value != "0.5" || e.Source != "profile:fast" {
				t.Fatalf("top-p = %+v", e)
			}
			if e := get(t, eff, "flash-attn"); e.Source != "install" || len(e.Overridden) != 0 {
				t.Fatalf("flash-attn = %+v", e)
			}
			if e := get(t, eff, "jinja"); e.Value != "" || e.Source != "model" {
				t.Fatalf("jinja = %+v", e)
			}
		}},
		{"nil canonicalizer keeps aliases distinct", nil, "", nil, func(t *testing.T, eff []Effective) {
			if e := get(t, eff, "c"); e.Value != "1024" || e.Source != "profile:fast" {
				t.Fatalf("c = %+v", e)
			}
			if e := get(t, eff, "ctx-size"); e.Value != "2048" || e.Source != "install" {
				t.Fatalf("ctx-size = %+v", e)
			}
		}},
		{"profile override and request wins", testAliases, "none-such", map[string]string{"ngl": "10", "temp": "2"}, func(t *testing.T, eff []Effective) {
			if e := get(t, eff, "n-gpu-layers"); e.Value != "10" || e.Source != "request" || !reflect.DeepEqual(e.Overridden, []string{"install"}) {
				t.Fatalf("ngl = %+v", e)
			}
			if e := get(t, eff, "ctx-size"); e.Value != "8192" || e.Source != "model" {
				t.Fatalf("ctx-size = %+v", e)
			}
			if e := get(t, eff, "temp"); e.Source != "request" || !reflect.DeepEqual(e.Overridden, []string{"tag:Qwen", "model"}) {
				t.Fatalf("temp = %+v", e)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			eff, err := s.Resolve(ctx, m, tc.cat, tc.profile, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, eff)
		})
	}
}

func TestResolveAliasCollisionInOneLayer(t *testing.T) {
	_, vals := canonLayer(testAliases, map[string]string{"c": "1", "ctx-size": "2"})
	if vals["ctx-size"] != "2" || len(vals) != 1 {
		t.Fatalf("got %v", vals)
	}
}

func TestImportFixture(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	res, err := s.ImportINI(ctx, "llama", fixture(t), testAliases, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 7 || len(res.Updated) != 0 {
		t.Fatalf("result = %+v", res)
	}
	inst, _ := s.GetLayer(ctx, "install:llama")
	want := map[string]string{"flash-attn": "true", "kv-unified": "true", "parallel": "1", "cache-type-k": "q8_0", "cache-type-v": "q8_0", "jinja": "true", "ctx-checkpoints": "1", "ubatch-size": "2048"}
	if !reflect.DeepEqual(inst, want) {
		t.Fatalf("install layer = %v", inst)
	}
	if tag, _ := s.GetLayer(ctx, "tag:llama/Qwen"); tag["temp"] != "0.7" || tag["top-p"] != "0.95" {
		t.Fatalf("tag = %v", tag)
	}
	l, _ := s.Get(ctx, "Laguna-S-2.1-118B-A8B")
	if l.Params["ctx-size"] != "8192" || l.Params["n-gpu-layers"] != "48" || l.Params["split-mode"] != "tensor" || l.Params["spec-type"] != "draft-dflash" {
		t.Fatalf("laguna = %+v", l)
	}
	wantFiles := []File{{Path: "/srv/models/laguna/S-2.1/laguna-s-2.1-Q4_K_M.gguf", Role: "model"}, {Path: "/srv/models/laguna/S-2.1/laguna-s-2.1-DFlash-BF16.gguf", Role: "draft"}}
	if !reflect.DeepEqual(l.Files, wantFiles) {
		t.Fatalf("files = %+v", l.Files)
	}
	v, _ := s.Get(ctx, "Gemma4-12B-V")
	roles := map[string]bool{}
	for _, f := range v.Files {
		roles[f.Role] = true
	}
	if !roles["model"] || !roles["mmproj"] || !roles["draft"] || len(v.Files) != 3 || v.Params["image-max-tokens"] != "1120" {
		t.Fatalf("gemma-v = %+v", v)
	}
	if g, _ := s.Get(ctx, "Gemma4-12B"); g.Params["kv-unified"] != "" {
		t.Fatalf("bare flag = %q", g.Params["kv-unified"])
	} else if _, ok := g.Params["kv-unified"]; !ok {
		t.Fatal("bare flag missing")
	}
	// Alias resolution: Qwen-27B inherits tag:Qwen temp overridden by its own.
	q, _ := s.Get(ctx, "Qwen-27B")
	eff, _ := s.Resolve(ctx, q, testAliases, "", nil)
	for _, e := range eff {
		if e.Key == "temp" && (e.Value != "1" || !reflect.DeepEqual(e.Overridden, []string{"tag:Qwen"})) {
			t.Fatalf("temp = %+v", e)
		}
		if e.Key == "jinja" && e.Source != "install" {
			t.Fatalf("jinja = %+v", e)
		}
	}
}

func TestImportEdgeCases(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name        string
		ini         string
		wantCreated []string
		wantWarn    string
	}{
		{"invalid id skipped", "[bad id!]\nmodel = /x\n[ok]\nmodel = /y\n", []string{"ok"}, "invalid model id"},
		{"duplicate sections merge", "[a]\nmodel = /x\n[b]\nmodel = /z\n[a]\ntemp = 1\n", []string{"a", "b"}, "duplicate section"},
		{"comments and blanks", "; c\n# c\n\n[a]\n  model  =  /x \n # indented comment\n", []string{"a"}, ""},
		{"setting outside section", "x = 1\n[a]\nmodel=/x\n", []string{"a"}, "outside any section"},
		{"value with equals verbatim", "[a]\nmodel = /x\nchat-template-kwargs = {\"a\":\"b=c\"}\n", []string{"a"}, ""},
		{"missing model file warns", "[a]\ntemp = 1\n", []string{"a"}, "no model file"},
		{"crlf and bom", "\xef\xbb\xbf[a]\r\nmodel = /x\r\n", []string{"a"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			res, err := s.ImportINI(ctx, "i", []byte(tc.ini), nil, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.Created, tc.wantCreated) {
				t.Fatalf("created = %v", res.Created)
			}
			if tc.wantWarn != "" && !strings.Contains(strings.Join(res.Warnings, "|"), tc.wantWarn) {
				t.Fatalf("warnings = %v, want %q", res.Warnings, tc.wantWarn)
			}
			if tc.wantWarn == "" && len(res.Warnings) != 0 {
				t.Fatalf("unexpected warnings %v", res.Warnings)
			}
		})
	}
	s := newStore(t)
	s.ImportINI(ctx, "i", []byte("[a]\nmodel = /x\nchat-template-kwargs = {\"a\":\"b=c\"}\n"), nil, false, nil)
	if m, _ := s.Get(ctx, "a"); m.Params["chat-template-kwargs"] != `{"a":"b=c"}` {
		t.Fatalf("verbatim: %q", m.Params["chat-template-kwargs"])
	}
}

func TestImportReplace(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	s.Create(ctx, Model{ID: "Qwen-27B", InstallID: "llama", Name: "Mine", Tags: []string{"keep"}, Params: map[string]string{"old": "1"}})
	s.Create(ctx, Model{ID: "Gemma4-12B", InstallID: "other"})
	s.SetLayer(ctx, "install:llama", map[string]string{"flash-attn": "false", "extra": "1"})

	res, err := s.ImportINI(ctx, "llama", fixture(t), testAliases, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 5 || len(res.Updated) != 0 {
		t.Fatalf("replace=false: %+v", res)
	}
	joined := strings.Join(res.Warnings, "|")
	if !strings.Contains(joined, "[Qwen-27B]: already exists") || !strings.Contains(joined, `used by install "other"`) {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	if m, _ := s.Get(ctx, "Qwen-27B"); m.Params["old"] != "1" {
		t.Fatalf("existing modified: %+v", m)
	}
	if inst, _ := s.GetLayer(ctx, "install:llama"); inst["flash-attn"] != "false" || inst["extra"] != "1" || inst["jinja"] != "true" {
		t.Fatalf("merged layer = %v", inst)
	}

	res, err = s.ImportINI(ctx, "llama", fixture(t), testAliases, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 0 || len(res.Updated) != 6 {
		t.Fatalf("replace=true: %+v", res)
	}
	m, _ := s.Get(ctx, "Qwen-27B")
	if _, ok := m.Params["old"]; ok || m.Params["ctx-size"] != "131072" || m.Name != "Mine" || len(m.Tags) != 1 {
		t.Fatalf("after replace: %+v", m)
	}
	if inst, _ := s.GetLayer(ctx, "install:llama"); inst["flash-attn"] != "true" || inst["extra"] != "" {
		t.Fatalf("replaced layer = %v", inst)
	}
	if g, _ := s.Get(ctx, "Gemma4-12B"); g.InstallID != "other" {
		t.Fatal("other install's model touched")
	}
	if _, err := s.ImportINI(ctx, "", nil, nil, false, nil); err == nil {
		t.Fatal("empty install accepted")
	}
}

func TestExportRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.ImportINI(ctx, "llama", fixture(t), testAliases, false, nil); err != nil {
		t.Fatal(err)
	}
	// A model with explicit tags and tag layer must survive too.
	s.Create(ctx, Model{ID: "Custom-1", InstallID: "llama", Tags: []string{"Special"}, Files: []File{{Path: "rel/x.gguf", Role: "model"}}})
	s.SetLayer(ctx, "tag:llama/Special", map[string]string{"temp": "0.1"})
	out1, err := s.ExportINI(ctx, "llama", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out1)
	if !strings.HasPrefix(text, "[*]\n") {
		t.Fatalf("export should start with [*]:\n%s", text)
	}
	iStar, iTag, iModel := strings.Index(text, "[*]"), strings.Index(text, "[tag."), strings.Index(text, "[Custom-1]")
	if !(iStar < iTag && iTag < iModel) {
		t.Fatalf("section order wrong:\n%s", text)
	}
	if !strings.Contains(text, "\nkv-unified\n") || !strings.Contains(text, "model-draft = /srv/models/gemma-4/12B-QAT-GGUF/mtp-gemma-4-12B-it.gguf") {
		t.Fatalf("bare flag / draft missing:\n%s", text)
	}
	if strings.Contains(text, "[tag.Gemma4]") {
		t.Fatal("unexpected tag section")
	}
	out2, _ := s.ExportINI(ctx, "llama", nil)
	if !bytes_equal(out1, out2) {
		t.Fatal("export not deterministic")
	}

	s2 := newStore(t)
	res, err := s2.ImportINI(ctx, "llama", out1, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 || len(res.Created) != 8 {
		t.Fatalf("reimport: %+v", res)
	}
	out3, _ := s2.ExportINI(ctx, "llama", nil)
	if !bytes_equal(out1, out3) {
		t.Fatalf("round trip differs:\n--- first\n%s\n--- second\n%s", out1, out3)
	}
	m1, _ := s.List(ctx, "llama")
	m2, _ := s2.List(ctx, "llama")
	for i := range m1 {
		a, b := m1[i], m2[i]
		if a.ID != b.ID || !reflect.DeepEqual(a.Tags, b.Tags) || !reflect.DeepEqual(a.Files, b.Files) || !reflect.DeepEqual(a.Params, b.Params) {
			t.Fatalf("model %s differs: %+v vs %+v", a.ID, a, b)
		}
	}
	// Other installs are not exported.
	if o, _ := s.ExportINI(ctx, "nothing", nil); len(o) != 0 {
		t.Fatalf("empty install export = %q", o)
	}
}

func bytes_equal(a, b []byte) bool { return string(a) == string(b) }

func TestFileRefsAndRewrite(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	mk := func(id string, paths ...string) {
		m := Model{ID: id, InstallID: "llama"}
		for _, p := range paths {
			m.Files = append(m.Files, File{Path: p, Role: RoleModel})
		}
		if _, err := s.Create(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	mk("a", "qwen/q4.gguf", "qwen/q4.gguf")
	mk("b", "qwen/q4.gguf")
	mk("c", "other/x.gguf")
	refs, err := s.FileRefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := refs["qwen/q4.gguf"]; len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("refs = %v", refs)
	}
	ids, err := s.RewriteFiles(ctx, func(p string) (string, bool) {
		if p == "qwen/q4.gguf" {
			return "moved/q4.gguf", true
		}
		return "", false
	})
	if err != nil || len(ids) != 2 {
		t.Fatalf("rewrite = %v, %v", ids, err)
	}
	m, _ := s.Get(ctx, "b")
	if m.Files[0].Path != "moved/q4.gguf" {
		t.Fatalf("b = %+v", m.Files)
	}
}

func TestImportAndExportPerModelEnv(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	ini := `[my-model]
model = /models/m.gguf
env.CUDA_VISIBLE_DEVICES = 0,1
env.VLLM_USE_V1 = 1
temp = 0.6
`
	res, err := s.ImportINI(ctx, "vllm", []byte(ini), nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
	m, err := s.Get(ctx, "my-model")
	if err != nil {
		t.Fatal(err)
	}
	if m.Params["env.CUDA_VISIBLE_DEVICES"] != "0,1" || m.Params["env.VLLM_USE_V1"] != "1" || m.Params["temp"] != "0.6" {
		t.Fatalf("params = %v", m.Params)
	}
	exported, err := s.ExportINI(ctx, "vllm", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "env.CUDA_VISIBLE_DEVICES = 0,1") {
		t.Fatalf("exported missing env var:\n%s", exported)
	}
}

func TestResolveTagPrecedence(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	m, err := s.Create(ctx, Model{
		ID:        "Qwen-Tagged",
		InstallID: "ll",
		Tags:      []string{"vision", "reasoning"},
		Params:    map[string]string{"model-only": "1", "temp": "0.9", "c": "16384"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.SetLayer(ctx, InstallScope("ll"), map[string]string{"temp": "0.1", "top-p": "0.5", "threads": "4", "c": "2048"})
	s.SetLayer(ctx, TagScope("ll", "vision"), map[string]string{"temp": "0.3", "top-p": "0.7", "image-max-tokens": "1120"})
	s.SetLayer(ctx, TagScope("ll", "reasoning"), map[string]string{"temp": "0.4", "image-max-tokens": "2048", "top-k": "20"})
	s.SetLayer(ctx, TagScope("ll", "unused"), map[string]string{"threads": "99"})
	s.SetLayer(ctx, ProfileScope("fast"), map[string]string{"c": "32768", "batch-size": "512"})
	s.SetActiveProfile(ctx, "ll", "fast")

	eff, err := s.Resolve(ctx, m, testAliases, "", map[string]string{"batch-size": "1024"})
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Effective{}
	for _, e := range eff {
		byKey[e.Key] = e
	}
	// install < tag:vision < tag:reasoning < model < profile:fast < request
	if e := byKey["threads"]; e.Value != "4" || e.Source != "install" || len(e.Overridden) != 0 {
		t.Fatalf("threads = %+v", e)
	}
	if e := byKey["top-k"]; e.Value != "20" || e.Source != "tag:reasoning" || len(e.Overridden) != 0 {
		t.Fatalf("top-k = %+v", e)
	}
	if e := byKey["top-p"]; e.Value != "0.7" || e.Source != "tag:vision" || !reflect.DeepEqual(e.Overridden, []string{"install"}) {
		t.Fatalf("top-p = %+v", e)
	}
	if e := byKey["image-max-tokens"]; e.Value != "2048" || e.Source != "tag:reasoning" || !reflect.DeepEqual(e.Overridden, []string{"tag:vision"}) {
		t.Fatalf("image-max-tokens = %+v", e)
	}
	if e := byKey["temp"]; e.Value != "0.9" || e.Source != "model" || !reflect.DeepEqual(e.Overridden, []string{"install", "tag:vision", "tag:reasoning"}) {
		t.Fatalf("temp = %+v", e)
	}
	if e := byKey["ctx-size"]; e.Value != "32768" || e.Source != "profile:fast" || !reflect.DeepEqual(e.Overridden, []string{"install", "model"}) {
		t.Fatalf("ctx-size = %+v", e)
	}
	if e := byKey["batch-size"]; e.Value != "1024" || e.Source != "request" || !reflect.DeepEqual(e.Overridden, []string{"profile:fast"}) {
		t.Fatalf("batch-size = %+v", e)
	}
}

func TestTagINIImportExport(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	ini := `[*]
flash-attn = true

[tag.Qwen]
top-p = 0.95

[tag.zeta]
c = 4096
keep = yes

[tag.alpha]
temp = 0.3

[tag.]
bad = 1

[Qwen-1]
model = qwen.gguf
`
	ids, probs := CheckINIProblems([]byte(ini))
	if !reflect.DeepEqual(ids, []string{"Qwen-1"}) {
		t.Fatalf("CheckINIProblems ids = %v", ids)
	}
	if len(probs) != 1 || !strings.Contains(probs[0].Message, "[tag.]") {
		t.Fatalf("CheckINIProblems probs = %+v", probs)
	}
	checkIDs, checkWarns := CheckINI([]byte("[tag.alpha]\ntemp = 0.3\n[Qwen-1]\nmodel = qwen.gguf\n"))
	if !reflect.DeepEqual(checkIDs, []string{"Qwen-1"}) || len(checkWarns) != 0 {
		t.Fatalf("CheckINI = %v, %v", checkIDs, checkWarns)
	}

	res, err := s.ImportINI(ctx, "ll", []byte(ini), testAliases, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 1 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "invalid tag name") {
		t.Fatalf("ImportINI res = %+v", res)
	}
	gotZeta, err := s.GetLayer(ctx, TagScope("ll", "zeta"))
	if err != nil || gotZeta["ctx-size"] != "4096" || gotZeta["keep"] != "yes" {
		t.Fatalf("zeta layer = %v, %v", gotZeta, err)
	}
	gotAlpha, err := s.GetLayer(ctx, TagScope("ll", "alpha"))
	if err != nil || gotAlpha["temp"] != "0.3" {
		t.Fatalf("alpha layer = %v, %v", gotAlpha, err)
	}

	// Merge when replace=false keeps existing tag keys and adds new ones; replace=true replaces wholesale.
	_, err = s.ImportINI(ctx, "ll", []byte("[tag.zeta]\nc = 8192\nextra = 1\n"), testAliases, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	gotZeta, _ = s.GetLayer(ctx, TagScope("ll", "zeta"))
	if gotZeta["ctx-size"] != "4096" || gotZeta["extra"] != "1" {
		t.Fatalf("merged zeta = %v", gotZeta)
	}
	_, err = s.ImportINI(ctx, "ll", []byte("[tag.zeta]\nc = 8192\n"), testAliases, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	gotZeta, _ = s.GetLayer(ctx, TagScope("ll", "zeta"))
	if !reflect.DeepEqual(gotZeta, map[string]string{"ctx-size": "8192"}) {
		t.Fatalf("replaced zeta = %v", gotZeta)
	}

	exported, err := s.ExportINI(ctx, "ll", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(exported)
	iStar := strings.Index(text, "[*]")
	iTagQ := strings.Index(text, "[tag.Qwen]")
	iTagA := strings.Index(text, "[tag.alpha]")
	iTagZ := strings.Index(text, "[tag.zeta]")
	iModel := strings.Index(text, "[Qwen-1]")
	if !(0 == iStar && iStar < iTagQ && iTagQ < iTagA && iTagA < iTagZ && iTagZ < iModel) {
		t.Fatalf("section order wrong:\n%s", text)
	}

	// Round-trip into a fresh store.
	s2 := newStore(t)
	res2, err := s2.ImportINI(ctx, "ll", exported, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Warnings) != 0 || !reflect.DeepEqual(res2.Created, []string{"Qwen-1"}) {
		t.Fatalf("round-trip res = %+v", res2)
	}
	exported2, _ := s2.ExportINI(ctx, "ll", nil)
	if string(exported2) != text {
		t.Fatalf("round-trip mismatch:\n--- 1\n%s\n--- 2\n%s", text, exported2)
	}
}

func TestRewriteFilesClearsHFSource(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	created, err := s.Create(ctx, Model{
		ID:        "hf-m",
		InstallID: "llama",
		Files:     []File{{Path: "hf://org/repo/model.gguf", Role: RoleModel}},
	})
	if err != nil {
		t.Fatal(err)
	}
	origPath := created.Files[0].Path
	if created.Files[0].Source == "" || origPath == "" {
		t.Fatalf("expected hf source & local path, got %+v", created.Files[0])
	}

	ids, err := s.RewriteFiles(ctx, func(p string) (string, bool) {
		if p == origPath {
			return "moved/model.gguf", true
		}
		return "", false
	})
	if err != nil || len(ids) != 1 || ids[0] != "hf-m" {
		t.Fatalf("RewriteFiles = (%v, %v), want ([hf-m], nil)", ids, err)
	}
	got, err := s.Get(ctx, "hf-m")
	if err != nil {
		t.Fatal(err)
	}
	if got.Files[0].Path != "moved/model.gguf" || got.Files[0].Source != "" {
		t.Fatalf("after RewriteFiles = %+v, want Path=moved/model.gguf Source=\"\"", got.Files[0])
	}
}
