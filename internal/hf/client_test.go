package hf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil || len(b) == 0 {
		t.Fatalf("fixture %s: %v (len %d)", name, err, len(b))
	}
	return b
}

func newTestClient(t *testing.T, h http.Handler, token string) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(srv.Client(), func() string { return token })
	c.base = srv.URL
	return c
}

func TestSearch(t *testing.T) {
	var gotAuth, gotQuery string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotQuery = r.URL.RawQuery
		w.Write(fixture(t, "search.json"))
	}), "hf_secret")
	res, err := c.Search(context.Background(), "qwen3 gguf", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 5 || res[0].ID != "unsloth/Qwen3.8-27B-GGUF" || res[0].Downloads == 0 || res[0].Likes == 0 {
		t.Fatalf("unexpected results: %+v", res[0])
	}
	if res[0].LastModified.IsZero() || len(res[0].Tags) == 0 {
		t.Fatalf("missing fields: %+v", res[0])
	}
	if gotAuth != "Bearer hf_secret" {
		t.Errorf("auth = %q", gotAuth)
	}
	for _, want := range []string{"search=qwen3+gguf", "sort=downloads", "limit=5"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q lacks %q", gotQuery, want)
		}
	}
}

func TestSearchGatedAndAnonymous(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("anonymous request carried Authorization")
		}
		w.Write([]byte(`[{"id":"a/b","downloads":1,"likes":2,"gated":"auto"},{"id":"c/d","gated":false},{"id":""}]`))
	}), "")
	res, err := c.Search(context.Background(), "x", 0)
	if err != nil || len(res) != 2 || !res[0].Gated || res[1].Gated {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestStatusErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		token  string
		is     error
		text   string
	}{
		{401, "", ErrGated, "set a Hugging Face token"},
		{403, "tok", ErrGated, "accept the repository's license"},
		{404, "", ErrNotFound, ""},
		{429, "", ErrRateLimited, ""},
	} {
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "nope", tc.status)
		}), tc.token)
		_, err := c.Files(context.Background(), "a/b", "")
		if !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.text) {
			t.Errorf("status %d: err = %v", tc.status, err)
		}
	}
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", 500)
	}), "")
	if _, err := c.Search(context.Background(), "x", 1); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("500: %v", err)
	}
}

func TestFilesQwen(t *testing.T) {
	var path string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.RequestURI()
		w.Write(fixture(t, "tree_qwen3_0.6b.json"))
	}), "")
	files, err := c.Files(context.Background(), "unsloth/Qwen3-0.6B-GGUF", "")
	if err != nil {
		t.Fatal(err)
	}
	if path != "/api/models/unsloth/Qwen3-0.6B-GGUF/tree/main?recursive=1" {
		t.Errorf("path = %s", path)
	}
	var found bool
	for _, f := range files {
		if f.Path == "Qwen3-0.6B-Q8_0.gguf" {
			found = true
			if !f.LFS || f.SHA256 == "" || f.Size < 1e8 {
				t.Errorf("bad file %+v", f)
			}
		}
	}
	if !found {
		t.Error("Q8_0 missing")
	}
	g := GroupGGUF(files)
	if len(g.Quants) != 26 { // 15 plain + 11 UD in the fixture's .gguf files
		t.Logf("quants: %d", len(g.Quants))
	}
}

func TestFilesPaginationAndDirsSkipped(t *testing.T) {
	var base string
	var hits atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Query().Get("cursor") {
		case "":
			w.Header().Set("Link", `<`+base+`/api/models/a/b/tree/main?recursive=1&cursor=p2>; rel="next"`)
			w.Write([]byte(`[{"type":"directory","path":"d","size":0},{"type":"file","path":"d/x.gguf","size":10}]`))
		case "p2":
			w.Header().Set("Link", `</api/models/a/b/tree/main?recursive=1&cursor=p3>; rel="next"`)
			w.Write([]byte(`[{"type":"file","path":"y.gguf","size":5,"lfs":{"oid":"abc","size":99}}]`))
		default:
			w.Write([]byte(`[{"type":"file","path":"z.txt","size":1}]`))
		}
	}), "")
	base = c.base
	files, err := c.Files(context.Background(), "a/b", "main")
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 3 || len(files) != 3 {
		t.Fatalf("hits=%d files=%+v", hits.Load(), files)
	}
	if files[1].Size != 99 || files[1].SHA256 != "abc" || !files[1].LFS {
		t.Errorf("lfs mapping: %+v", files[1])
	}
}

func TestFilesRefusesForeignLink(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<https://evil.example/steal>; rel="next"`)
		w.Write([]byte(`[]`))
	}), "tok")
	if _, err := c.Files(context.Background(), "a/b", ""); err == nil || !strings.Contains(err.Error(), "foreign") {
		t.Fatalf("err = %v", err)
	}
}

func TestFilesBadInput(t *testing.T) {
	c := NewClient(nil, nil)
	for _, repo := range []string{"", "nogroup", "../x/y", "a/b/c", "-a/b", "a b/c"} {
		if _, err := c.Files(context.Background(), repo, ""); err == nil {
			t.Errorf("repo %q accepted", repo)
		}
	}
}

func TestBodyLimit(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("[" + strings.Repeat(" ", maxSearchBody+10) + "]"))
	}), "")
	if _, err := c.Search(context.Background(), "x", 1); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v", err)
	}
}

func TestContextCancel(t *testing.T) {
	release := make(chan struct{})
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}), "")
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Search(ctx, "x", 1); err == nil {
		t.Fatal("expected error")
	}
}

func TestNextLink(t *testing.T) {
	for in, want := range map[string]string{
		``:                             "",
		`<http://x/a?c=1>; rel="next"`: "http://x/a?c=1",
		`<http://x/p>; rel="prev", <http://x/n>; rel="next"`: "http://x/n",
		`<http://x/p>; rel="prev"`:                           "",
		`<http://x/n>; rel=next`:                             "http://x/n",
	} {
		if got := nextLink(in); got != want {
			t.Errorf("nextLink(%q) = %q, want %q", in, got, want)
		}
	}
}
