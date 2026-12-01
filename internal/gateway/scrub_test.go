package gateway

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestScrubber(t *testing.T) {
	path := "/Users/alice/models/Qwen3-0.6B-Q4_K_M.gguf"
	in := `data: {"model":"` + path + `","x":1}` + "\n\n" +
		`data: {"model":"` + strings.ReplaceAll(path, "/", `\/`) + `"}` + "\n\n" + `{"other":"/Users/al"}`
	want := `data: {"model":"qwen","x":1}` + "\n\n" + `data: {"model":"qwen"}` + "\n\n" + `{"other":"/Users/al"}`
	for _, chunk := range []int{1, 3, 7, 64, 1 << 20} {
		r := newScrubber(io.NopCloser(iotest.OneByteReader(strings.NewReader(in))), scrubPairs(path, "qwen"))
		if chunk > 1 {
			r = newScrubber(io.NopCloser(&chunked{s: in, n: chunk}), scrubPairs(path, "qwen"))
		}
		got, err := io.ReadAll(r)
		if err != nil || string(got) != want {
			t.Fatalf("chunk %d: %v\n got %q\nwant %q", chunk, err, got, want)
		}
	}
	// Windows paths are escaped in JSON.
	wp := `C:\Users\bob\m.gguf`
	r := newScrubber(io.NopCloser(strings.NewReader(`{"model":"C:\\Users\\bob\\m.gguf"}`)), scrubPairs(wp, "m"))
	if got, _ := io.ReadAll(r); string(got) != `{"model":"m"}` {
		t.Fatalf("windows: %s", got)
	}
}

// A complete event is passed on at once, not held until the next read.
func TestScrubberDoesNotDelayEvents(t *testing.T) {
	pr, pw := io.Pipe()
	r := newScrubber(pr, scrubPairs("/a/b.gguf", "b"))
	go pw.Write([]byte("data: {\"model\":\"/a/b.gguf\"}\n\n"))
	buf := make([]byte, 100)
	n, err := r.Read(buf)
	if err != nil || string(buf[:n]) != "data: {\"model\":\"b\"}\n\n" {
		t.Fatalf("%q %v", buf[:n], err)
	}
	pw.Close()
}

type chunked struct {
	s string
	n int
}

func (c *chunked) Read(p []byte) (int, error) {
	if c.s == "" {
		return 0, io.EOF
	}
	k := min(c.n, len(c.s), len(p))
	copy(p, c.s[:k])
	c.s = c.s[k:]
	return k, nil
}
