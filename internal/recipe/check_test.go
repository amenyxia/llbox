package recipe

import "testing"

func TestCheckLines(t *testing.T) {
	src := "recipe: 1\nid: demo\nname: Demo\nversion: \"1\"\nkind: service\nbinary: x\nbogus: 1\nlaunch:\n  run: [x]\n  health:\n    http: 5\n"
	probs := Check([]byte(src))
	lines := map[int]bool{}
	for _, p := range probs {
		lines[p.Line] = true
		if p.Line > 0 && p.Column == 0 {
			t.Errorf("no column: %+v", p)
		}
	}
	if !lines[7] {
		t.Fatalf("unknown field should be marked at line 7: %+v", probs)
	}
	if got := Check([]byte("id: [\n")); len(got) != 1 || got[0].Line == 0 {
		t.Fatalf("syntax: %+v", got)
	}
	if got := Check([]byte("  \n")); got != nil {
		t.Fatalf("empty: %+v", got)
	}
}
