package installer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractTarGzBlocksSymlinkChainEscape(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	// Entry 1: nested symlink pointing up to extraction root (passes naive lexical check).
	_ = tw.WriteHeader(&tar.Header{Name: "a/b/c/l1", Typeflag: tar.TypeSymlink, Linkname: "../../.."})
	// Entry 2: symlink created through l1 targeting "../..".
	_ = tw.WriteHeader(&tar.Header{Name: "a/b/c/l1/l2", Typeflag: tar.TypeSymlink, Linkname: "../.."})
	// Entry 3: regular file written through l2 outside extraction dir.
	payload := []byte("pwned")
	_ = tw.WriteHeader(&tar.Header{Name: "l2/escaped.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gz.Close()

	parent := t.TempDir()
	dir := filepath.Join(parent, "install")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractTarGz(&buf, dir); err == nil {
		t.Fatal("expected symlink-chain escape in tar.gz to be rejected")
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped.txt")); err == nil {
		t.Fatal("escaped.txt was written outside extraction dir!")
	}
}

func TestExtractZipBlocksSymlinkChainEscape(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	addLink := func(name, target string) {
		h := &zip.FileHeader{Name: name}
		h.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(target))
	}
	addLink("a/b/c/l1", "../../..")
	addLink("a/b/c/l1/l2", "../..")
	w, err := zw.Create("l2/escaped.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("pwned"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	parent := t.TempDir()
	dir := filepath.Join(parent, "install")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if err := extractZip(bytes.NewReader(raw), int64(len(raw)), dir); err == nil {
		t.Fatal("expected symlink-chain escape in zip to be rejected")
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped.txt")); err == nil {
		t.Fatal("escaped.txt was written outside extraction dir!")
	}
}
