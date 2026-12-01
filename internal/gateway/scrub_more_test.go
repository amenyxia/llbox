package gateway

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestScrubPairs(t *testing.T) {
	if scrubPairs("", "id") != nil || scrubPairs("/a/b", "") != nil {
		t.Fatal("empty path or id must disable scrubbing")
	}
	// Without a slash there is no escaped-slash variant.
	if n := len(scrubPairs(`C:\m.gguf`, "m")); n != 1 {
		t.Fatalf("pairs: %d", n)
	}
	if n := len(scrubPairs("/a/b", "m")); n != 2 {
		t.Fatalf("pairs: %d", n)
	}
	// With nothing to scrub the source is returned untouched.
	src := io.NopCloser(strings.NewReader("x"))
	if newScrubber(src, nil) != src {
		t.Fatal("no pairs should not wrap")
	}
}

func TestScrubberEdgeCases(t *testing.T) {
	path := "/m/a.gguf"
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"no match", `{"model":"x"}`, `{"model":"x"}`},
		{"only the path", path, "ID"},
		{"adjacent", path + path, "IDID"},
		{"partial prefix at EOF is kept", `x /m/a.gg`, `x /m/a.gg`},
		{"partial then complete", `/m/a.gg /m/a.gguf`, `/m/a.gg ID`},
		{"overlapping prefix", `//m/a.gguf`, `/ID`},
		{"unicode around", `é` + path + `é`, `éIDé`},
		{"json-escaped slashes", `{"m":"\/m\/a.gguf"}`, `{"m":"ID"}`},
		{"model id containing the path", path + "x", "IDx"},
	}
	for _, tc := range cases {
		for _, chunk := range []int{1, 2, 5, 1 << 20} {
			r := newScrubber(io.NopCloser(&chunked{s: tc.in, n: chunk}), scrubPairs(path, "ID"))
			got, err := io.ReadAll(r)
			if err != nil || string(got) != tc.want {
				t.Errorf("%s/chunk %d: %q %v want %q", tc.name, chunk, got, err, tc.want)
			}
		}
	}
}

func TestScrubberPropagatesErrors(t *testing.T) {
	boom := io.ErrUnexpectedEOF
	r := newScrubber(io.NopCloser(io.MultiReader(strings.NewReader(`ok /m/a.gg`), iotest.ErrReader(boom))), scrubPairs("/m/a.gguf", "ID"))
	got, err := io.ReadAll(r)
	if err != boom {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(string(got), "ok ") {
		t.Fatalf("got %q", got)
	}
}

type closeSpy struct {
	io.Reader
	closed bool
}

func (c *closeSpy) Close() error { c.closed = true; return nil }

func TestScrubberCloseClosesSource(t *testing.T) {
	s := &closeSpy{Reader: strings.NewReader("x")}
	newScrubber(s, scrubPairs("/a", "b")).Close()
	if !s.closed {
		t.Fatal("source not closed")
	}
}

// Any chunking yields exactly what a one-shot replace does.
func FuzzScrubber(f *testing.F) {
	f.Add("/Users/a/m.gguf", "id", `{"model":"/Users/a/m.gguf"} /Users/a/m`, uint8(3))
	f.Add("a", "b", "aaa", uint8(1))
	f.Add("/x", "", "/x/x", uint8(2))
	f.Fuzz(func(t *testing.T, path, id, in string, chunk uint8) {
		pairs := scrubPairs(path, id)
		for _, p := range pairs {
			if bytes.ContainsAny(p[1], string(p[0])) { // see TestScrubberRescansReplacement
				return
			}
		}
		want := []byte(in)
		for _, p := range pairs {
			want = bytes.ReplaceAll(want, p[0], p[1])
		}
		got, err := io.ReadAll(newScrubber(io.NopCloser(&chunked{s: in, n: int(chunk) + 1}), pairs))
		if err != nil {
			t.Fatal(err)
		}
		// With several pairs a replacement can create a new match across the
		// stream boundary; only the single-pair case is an exact equivalence.
		if len(pairs) < 2 && !bytes.Equal(got, want) {
			t.Fatalf("path=%q id=%q in=%q chunk=%d\n got %q\nwant %q", path, id, in, chunk, got, want)
		}
	})
}

func TestScrubberRescansReplacement(t *testing.T) {
	pairs := scrubPairs("00", "0")
	in := strings.Repeat("0", 19)
	got, _ := io.ReadAll(newScrubber(io.NopCloser(&chunked{s: in, n: 17}), pairs))
	if string(got) != strings.Repeat("0", 10) {
		t.Fatalf("%q", got)
	}
}
