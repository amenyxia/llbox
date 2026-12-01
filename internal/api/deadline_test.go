package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A long handler that extends its write deadline still gets its answer out
// through a server whose WriteTimeout is shorter.
func TestExtendWrite(t *testing.T) {
	for _, extend := range []bool{false, true} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if extend {
				extendWrite(w, time.Second)
			}
			time.Sleep(400 * time.Millisecond)
			w.Write([]byte("done"))
		}))
		srv.Config.WriteTimeout = 200 * time.Millisecond
		srv.Start()
		res, err := http.Get(srv.URL)
		got := ""
		if err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			got = string(b)
		}
		srv.Close()
		if extend && got != "done" {
			t.Fatalf("extended: got %q, %v", got, err)
		}
		if !extend && got == "done" {
			t.Fatal("the test server's write timeout did not apply")
		}
	}
}
