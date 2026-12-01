package doctor

import (
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/config"
)

func TestExposureMeshURL(t *testing.T) {
	cases := map[string]string{
		"":                           "",
		"https://llbox.example.com":  "",
		"http://10.0.0.5:8470":       "",
		"http://100.101.1.2:8470":    "", // Tailscale
		"http://box.lan:8470":        "",
		"http://203.0.113.9:8470":    "mesh_plain_public",
		"http://llbox.example.com":   "mesh_plain",
		"http://studio.tail1.ts.net": "",
	}
	for u, want := range cases {
		cfg := config.Default()
		cfg.Mesh.URL = u
		r := Exposure(cfg, nil, nil, time.Now())
		got := ""
		for _, f := range r.Findings {
			if f.Code == "mesh_plain_public" || f.Code == "mesh_plain" {
				got = f.Code
			}
		}
		if got != want {
			t.Errorf("%q: got %q want %q", u, got, want)
		}
	}
}
