package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetKeepsCommentsAndUnknownLayout(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	src := `# my node
node:
  name: box # the name
listen:
  llbox: 127.0.0.1:8470
  gateway: 127.0.0.1:8471
# keep me
network:
  admin_allow: [10.0.0.0/8]
`
	os.WriteFile(p, []byte(src), 0o644)
	if err := SetMany(p,
		Edit{[]string{"ui", "mode"}, "local"},
		Edit{[]string{"mesh", "url"}, "http://10.0.0.5:8470"},
		Edit{[]string{"node", "name"}, "other"},
	); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	s := string(b)
	for _, want := range []string{"# my node", "# the name", "# keep me", "admin_allow: [10.0.0.0/8]", "mode: local", "url: http://10.0.0.5:8470", "name: other"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	c, err := Load(p)
	if err != nil || c.UI.Mode != "local" || c.MeshURL() != "http://10.0.0.5:8470" {
		t.Fatalf("load: %v %+v", err, c)
	}
	if st, _ := os.Stat(p); runtimeHasModes() && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestSetRejectsInvalidAndCreates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := Set(p, []string{"ui", "mode"}, "sideways"); err == nil {
		t.Fatal("invalid mode accepted")
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("file written despite error")
	}
	if err := Set(p, []string{"ui", "mode"}, "off"); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil || c.UI.Mode != "off" {
		t.Fatalf("%v %+v", err, c)
	}
}

func TestUIModeDefaultAndValidate(t *testing.T) {
	if Default().UI.Mode != UIOn {
		t.Fatal("default must be on")
	}
	c := Default()
	c.UI.Mode = "x"
	if c.Validate() == nil {
		t.Fatal("want error")
	}
}

func runtimeHasModes() bool { return os.PathSeparator == '/' }
