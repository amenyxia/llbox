package share

import "testing"

func TestHomeDirInRecipe(t *testing.T) {
	for in, want := range map[string]string{
		"cmd: /home/alice/bin/x --flag": "cmd: ~/bin/x --flag",
		`dir: "/Users/bob/llama.cpp"`:   `dir: "~/llama.cpp"`,
		`path: C:\Users\carol\models`:   `path: ~\models`,
		"cuda: /usr/local/cuda/bin":     "cuda: /usr/local/cuda/bin",
		"home: /home/dave":              "home: ~",
	} {
		b := &Bundle{Recipe: in}
		Sanitize(b)
		if b.Recipe != want {
			t.Errorf("%q -> %q, want %q", in, b.Recipe, want)
		}
	}
}
