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
