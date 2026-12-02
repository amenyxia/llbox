package doctor

import (
	"strings"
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
		"http://203.0.113.9:8470":    "mesh_encrypted",
		"http://llbox.example.com":   "mesh_encrypted",
		"http://studio.tail1.ts.net": "",
	}
	for u, want := range cases {
		cfg := config.Default()
		cfg.Mesh.URL = u
		r := Exposure(cfg, nil, nil, time.Now())
		got := ""
		for _, f := range r.Findings {
			if f.Code == "mesh_encrypted" {
				got = f.Code
			}
		}
		if got != want {
			t.Errorf("%q: got %q want %q", u, got, want)
		}
	}
}

func TestExposureMeshEncryption(t *testing.T) {
	codes := func(r ExposureReport) map[string]Level {
		m := map[string]Level{}
		for _, f := range r.Findings {
			m[f.Code] = f.Level
		}
		return m
	}
	// Required (the default): a public address is just reported as encrypted.
	cfg := config.Default()
	cfg.Mesh.URL = "http://203.0.113.9:8470"
	got := codes(ExposureWith(cfg, nil, nil, time.Now(), nil))
	if got["mesh_encrypted"] != OK || got["mesh_encryption_optional"] != "" || got["mesh_link_unencrypted"] != "" {
		t.Errorf("required: %v", got)
	}
	// Optional: a warning, and no claim that the address is protected.
	cfg.Mesh.Encryption = config.EncryptionOptional
	got = codes(ExposureWith(cfg, nil, nil, time.Now(), nil))
	if got["mesh_encryption_optional"] != Warn || got["mesh_encrypted"] != "" {
		t.Errorf("optional: %v", got)
	}
	// Links turned off over a public address are named.
	r := ExposureWith(config.Default(), nil, nil, time.Now(), []string{"studio", "vps"})
	n := 0
	for _, f := range r.Findings {
		if f.Code == "mesh_link_unencrypted" {
			n++
			if f.Level != Warn || !(strings.Contains(f.Message, "studio") || strings.Contains(f.Message, "vps")) {
				t.Errorf("bad finding: %+v", f)
			}
		}
	}
	if n != 2 {
		t.Errorf("want 2 link warnings, got %d", n)
	}
}
