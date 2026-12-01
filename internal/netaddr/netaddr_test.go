package netaddr

import "testing"

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.5":                   "http://10.0.0.5:8470",
		"10.0.0.5:9000":              "http://10.0.0.5:9000",
		"nas.local":                  "http://nas.local:8470",
		"https://llbox.example.com/": "https://llbox.example.com",
		"fd00::1":                    "http://[fd00::1]:8470",
		" 192.168.1.2 ":              "http://192.168.1.2:8470",
	} {
		got, err := Normalize(in, "8470")
		if err != nil || got != want {
			t.Errorf("%q -> %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://x", "a b", "a/b", "user@host"} {
		if _, err := Normalize(bad, "8470"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestListenForAndHostOf(t *testing.T) {
	if got := ListenFor("http://10.0.0.5:9000", "8470"); got != "10.0.0.5:9000" {
		t.Errorf("ListenFor = %q", got)
	}
	if got := ListenFor("https://llbox.example.com", "8470"); got != "" {
		t.Errorf("host name should leave listen alone: %q", got)
	}
	for in, want := range map[string]string{"10.0.0.5:80": "10.0.0.5", "http://a.b:1/x": "a.b", "host": "host", "[fd00::1]": "fd00::1"} {
		if got := HostOf(in); got != want {
			t.Errorf("HostOf(%q) = %q", in, got)
		}
	}
}

func TestSuggestionsUsePort(t *testing.T) {
	for _, s := range Suggestions("9999") {
		if s.Kind != "home" && s.Kind != "vpn" {
			t.Errorf("kind %q", s.Kind)
		}
		if len(s.Address) < 10 || s.Address[:7] != "http://" || s.Address[len(s.Address)-5:] != ":9999" {
			t.Errorf("suggestion %q", s.Address)
		}
	}
	if Port("127.0.0.1:8470") != "8470" || Port("nonsense") != "" {
		t.Error("Port")
	}
}
