package models

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestParseTags(t *testing.T) {
	tests := []struct {
		raw  string
		want []string
	}{
		{"vision, coding, vision, ", []string{"vision", "coding"}},
		{"  a , b,  a , c  ", []string{"a", "b", "c"}},
		{"", []string{}},
		{" , , ", []string{}},
	}
	for _, tc := range tests {
		got := parseTags(tc.raw)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parseTags(%q) = %#v, want %#v", tc.raw, got, tc.want)
		}
	}
}

func TestModelTagsINIImportExportRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	ini := `[Qwen-Vision]
model = qwen-vl.gguf
llbox-tags = vision, coding, vision
temp = 0.7

[Qwen-Plain]
model = qwen.gguf
`
	res, err := s.ImportINI(ctx, "llama", []byte(ini), nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 || !reflect.DeepEqual(res.Created, []string{"Qwen-Vision", "Qwen-Plain"}) {
		t.Fatalf("ImportINI res = %+v", res)
	}

	m, err := s.Get(ctx, "Qwen-Vision")
	if err != nil {
		t.Fatal(err)
	}
	wantTags := []string{"vision", "coding"}
	if !reflect.DeepEqual(m.Tags, wantTags) {
		t.Fatalf("Tags = %#v, want %#v", m.Tags, wantTags)
	}
	if _, ok := m.Params[tagsKey]; ok {
		t.Fatalf("%s leaked into Params: %+v", tagsKey, m.Params)
	}
	if m.Params["temp"] != "0.7" {
		t.Fatalf("Params = %+v", m.Params)
	}

	exported, err := s.ExportINI(ctx, "llama", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(exported)
	if !strings.Contains(text, "llbox-tags = vision, coding\n") {
		t.Fatalf("ExportINI missing expected llbox-tags line:\n%s", text)
	}

	// Round-trip into a fresh store.
	s2 := newStore(t)
	res2, err := s2.ImportINI(ctx, "llama", exported, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Warnings) != 0 {
		t.Fatalf("round-trip warnings = %v", res2.Warnings)
	}
	m2, err := s2.Get(ctx, "Qwen-Vision")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m2.Tags, wantTags) {
		t.Fatalf("round-trip Tags = %#v, want %#v", m2.Tags, wantTags)
	}
	if _, ok := m2.Params[tagsKey]; ok {
		t.Fatalf("round-trip %s leaked into Params: %+v", tagsKey, m2.Params)
	}
	exported2, err := s2.ExportINI(ctx, "llama", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(exported2) != text {
		t.Fatalf("round-trip mismatch:\n--- 1\n%s\n--- 2\n%s", text, exported2)
	}

	// replace=true updates tags when llbox-tags is present, and preserves them when absent.
	_, err = s.ImportINI(ctx, "llama", []byte("[Qwen-Vision]\nmodel = qwen-vl.gguf\nllbox-tags = reasoning\n"), nil, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	updated, _ := s.Get(ctx, "Qwen-Vision")
	if !reflect.DeepEqual(updated.Tags, []string{"reasoning"}) {
		t.Fatalf("replace with llbox-tags = %#v, want []string{\"reasoning\"}", updated.Tags)
	}
	_, err = s.ImportINI(ctx, "llama", []byte("[Qwen-Vision]\nmodel = qwen-vl.gguf\n"), nil, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	preserved, _ := s.Get(ctx, "Qwen-Vision")
	if !reflect.DeepEqual(preserved.Tags, []string{"reasoning"}) {
		t.Fatalf("replace without llbox-tags = %#v, want []string{\"reasoning\"}", preserved.Tags)
	}
}

func TestImportININoDuplicatePortabilityWarningsAndMAlias(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	paths := &Paths{
		Rel: func(abs string) (string, bool) {
			return "", false // everything is outside models dir
		},
		IsPath: func(key string) bool {
			return key == "model" || key == "m" || key == "mmproj" || key == "model-draft" || key == "lora"
		},
	}

	ini := `[M1]
m = /outside/model.gguf
mmproj = /outside/mmproj.gguf
model-draft = /outside/draft.gguf
lora = /outside/lora.gguf
`
	res, err := s.ImportINI(ctx, "llama", []byte(ini), nil, false, paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 4 {
		t.Fatalf("got %d warnings (expected 4, no duplicates): %v", len(res.Warnings), res.Warnings)
	}
	m, err := s.Get(ctx, "M1")
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, f := range m.Files {
		roles[f.Role] = f.Path
	}
	if roles[RoleModel] != "/outside/model.gguf" {
		t.Fatalf("RoleModel = %q, want /outside/model.gguf (files=%+v)", roles[RoleModel], m.Files)
	}
	if roles[RoleMMProj] != "/outside/mmproj.gguf" {
		t.Fatalf("RoleMMProj = %q, want /outside/mmproj.gguf", roles[RoleMMProj])
	}
	if roles[RoleDraft] != "/outside/draft.gguf" {
		t.Fatalf("RoleDraft = %q, want /outside/draft.gguf", roles[RoleDraft])
	}
	if m.Params["lora"] != "/outside/lora.gguf" {
		t.Fatalf("lora param = %q, want /outside/lora.gguf", m.Params["lora"])
	}
}
