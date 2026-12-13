package features

import "testing"

func TestListAndEffective(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range All {
		if f.Title == "" || f.Description == "" || seen[f.Name] || !Valid(f.Name) {
			t.Fatalf("bad entry %+v", f)
		}
		seen[f.Name] = true
	}
	if len(All) != 8 || Valid("nope") {
		t.Fatal("the list is the eight features")
	}
	if Effective(nil, nil, Costs) {
		t.Fatal("off by default")
	}
	if !Effective(map[string]bool{Costs: true}, nil, Costs) {
		t.Fatal("on")
	}
	if !Effective(map[string]bool{Costs: false}, map[string]string{Costs: "prices are set"}, Costs) {
		t.Fatal("in use counts as on")
	}
	if len(Preset(false)) != 0 || len(Preset(true)) != len(All) {
		t.Fatal("presets")
	}
}
