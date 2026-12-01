package hf

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
)

func loadTree(t *testing.T, name string) []RepoFile {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(fixture(t, name))
	}))
	defer srv.Close()
	c := NewClient(srv.Client(), nil)
	c.base = srv.URL
	files, err := c.Files(context.Background(), "x/y", "main")
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestQuantFrom(t *testing.T) {
	for in, want := range map[string]string{
		"Qwen3-0.6B-Q4_K_M":          "Q4_K_M",
		"Qwen3-0.6B-Q2_K_L":          "Q2_K_L",
		"Qwen3-0.6B-Q2_K":            "Q2_K",
		"Qwen3-0.6B-UD-Q4_K_XL":      "UD-Q4_K_XL",
		"Qwen3-0.6B-UD-IQ1_S":        "UD-IQ1_S",
		"model-IQ4_XS":               "IQ4_XS",
		"model-IQ4_NL":               "IQ4_NL",
		"model-IQ3_XXS":              "IQ3_XXS",
		"model-IQ2_M":                "IQ2_M",
		"model-Q8_0":                 "Q8_0",
		"model-Q4_1":                 "Q4_1",
		"model-BF16":                 "BF16",
		"model-F16":                  "F16",
		"model.F32":                  "F32",
		"model-MXFP4":                "MXFP4",
		"model-MXFP4_MOE":            "MXFP4_MOE",
		"model-TQ1_0":                "TQ1_0",
		"model-TQ2_0":                "TQ2_0",
		"llama-3-8b-instruct.q5_k_m": "Q5_K_M",
		"i1-Q6_K":                    "Q6_K",
		"BF16":                       "BF16",
		"Q4_K_M":                     "Q4_K_M",
		"gemma-3-4b-it":              "",
		"Qwen3-0.6B":                 "",
		"abcQ4_K_M":                  "",
		"model-xBF16":                "",
	} {
		if got := quantFrom(in); got != want {
			t.Errorf("quantFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGroupSimple(t *testing.T) {
	files := loadTree(t, "tree_qwen3_0.6b.json")
	g := GroupGGUF(files)
	if len(g.MMProj) != 0 {
		t.Errorf("mmproj: %v", g.MMProj)
	}
	names := map[string]Quant{}
	for _, q := range g.Quants {
		names[q.Name] = q
		if len(q.Files) != 1 {
			t.Errorf("%s has %d files", q.Name, len(q.Files))
		}
	}
	for _, n := range []string{"BF16", "Q8_0", "Q4_K_M", "Q2_K", "Q2_K_L", "IQ4_NL", "IQ4_XS", "UD-Q4_K_XL", "UD-IQ1_S", "UD-IQ2_XXS", "Q4_0", "Q4_1"} {
		if _, ok := names[n]; !ok {
			t.Errorf("missing quant %s", n)
		}
	}
	if len(g.Quants) != 26 {
		t.Errorf("got %d quants, want 26", len(g.Quants))
	}
	if !sort.SliceIsSorted(g.Quants, func(i, j int) bool { return g.Quants[i].Size < g.Quants[j].Size }) {
		t.Error("quants not sorted by size")
	}
	if g.Quants[len(g.Quants)-1].Name != "BF16" {
		t.Errorf("largest = %s", g.Quants[len(g.Quants)-1].Name)
	}
	if q := names["Q8_0"]; q.Size != q.Files[0].Size || q.Size == 0 {
		t.Errorf("size %d", q.Size)
	}
	otherPaths := map[string]bool{}
	for _, f := range g.Other {
		otherPaths[f.Path] = true
	}
	for _, p := range []string{"README.md", "config.json", ".gitattributes", "imatrix_unsloth.dat"} {
		if !otherPaths[p] {
			t.Errorf("%s not in Other", p)
		}
	}
}

func TestGroupSplitShards(t *testing.T) {
	files := loadTree(t, "tree_split.json")
	g := GroupGGUF(files)
	by := map[string]Quant{}
	for _, q := range g.Quants {
		by[q.Name] = q
	}
	for name, shards := range map[string]int{"BF16": 10, "IQ4_XS": 3, "Q2_K": 2, "UD-Q4_K_XL": 3, "UD-Q8_K_XL": 6, "Q8_0": 6} {
		q, ok := by[name]
		if !ok {
			t.Errorf("missing %s", name)
			continue
		}
		if len(q.Files) != shards {
			t.Errorf("%s: %d shards, want %d", name, len(q.Files), shards)
		}
		var sum int64
		for _, f := range q.Files {
			sum += f.Size
		}
		if sum != q.Size {
			t.Errorf("%s: size %d != sum %d", name, q.Size, sum)
		}
		if !sort.StringsAreSorted(q.Paths()) {
			t.Errorf("%s: shards unsorted", name)
		}
	}
	if len(g.Quants) != 19 {
		t.Errorf("got %d quants", len(g.Quants))
	}
	if q := by["BF16"]; q.Name != g.Quants[len(g.Quants)-1].Name {
		t.Errorf("BF16 should be last, got %s", g.Quants[len(g.Quants)-1].Name)
	}
}

func TestGroupMMProj(t *testing.T) {
	g := GroupGGUF(loadTree(t, "tree_mmproj.json"))
	var got []string
	for _, f := range g.MMProj {
		got = append(got, f.Path)
	}
	want := []string{"mmproj-BF16.gguf", "mmproj-F16.gguf", "mmproj-F32.gguf"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mmproj = %v", got)
	}
	for _, q := range g.Quants {
		if q.Name == "F16" || q.Name == "F32" {
			t.Errorf("mmproj leaked into quants: %s", q.Name)
		}
	}
	if len(g.Quants) == 0 {
		t.Fatal("no quants")
	}
}

func TestGroupEdgeCases(t *testing.T) {
	files := []RepoFile{
		{Path: "weights/model-00001-of-00002.gguf", Size: 5},
		{Path: "weights/model-00002-of-00002.gguf", Size: 6},
		{Path: "Q6_K/part-00001-of-00002.gguf", Size: 1},
		{Path: "Q6_K/part-00002-of-00002.gguf", Size: 2},
		{Path: "A-Q4_K_M.gguf", Size: 3},
		{Path: "B-Q4_K_M.gguf", Size: 4},
		{Path: "notes.txt", Size: 1},
	}
	g := GroupGGUF(files)
	if len(g.Quants) != 4 {
		t.Fatalf("quants = %+v", g.Quants)
	}
	if q := g.Quants[1]; q.Name != "Q6_K" || q.Size != 3 || len(q.Files) != 2 {
		t.Errorf("folder-named quant: %+v", q)
	}
	if g.Quants[3].Name != "model" || g.Quants[3].Size != 11 {
		t.Errorf("unknown quant fallback: %+v", g.Quants[3])
	}
	if got := GroupGGUF(nil); len(got.Quants) != 0 {
		t.Error("nil input")
	}
}

func TestAnnotate(t *testing.T) {
	g := GGUFRepo{Quants: []Quant{{Name: "a", Size: 100}, {Name: "b", Size: 1000}}}
	g.Annotate(115)
	if g.Quants[0].FitsVRAM == nil || !*g.Quants[0].FitsVRAM {
		t.Error("100*1.15 <= 115 should fit")
	}
	if *g.Quants[1].FitsVRAM {
		t.Error("1000 should not fit")
	}
	g.Annotate(0)
	if g.Quants[0].FitsVRAM != nil {
		t.Error("unknown VRAM should clear")
	}
}

func TestFixturesDecode(t *testing.T) {
	// The recorded fixtures must be real API JSON, not hand-made stand-ins.
	for _, n := range []string{"search.json", "tree_qwen3_0.6b.json", "tree_split.json", "tree_mmproj.json"} {
		var v []map[string]any
		if err := json.Unmarshal(fixture(t, n), &v); err != nil || len(v) == 0 {
			t.Errorf("%s: %v", n, err)
		}
	}
}
