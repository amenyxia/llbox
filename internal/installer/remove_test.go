package installer

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Removing an install deletes its folder and nothing else: not a folder
// outside the installs directory, not what a link inside it points to, and
// not the installs directory itself.
func TestRemoveDirStaysInside(t *testing.T) {
	root := filepath.Join(t.TempDir(), "installs")
	outside := filepath.Join(t.TempDir(), "precious")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Service{d: Deps{Dir: root}}

	// Folders that aren't an install's own are refused.
	for _, bad := range []string{root, filepath.Dir(root), outside, filepath.Join(root, "a", "b"), filepath.Join(root, "..", "x"), root + "-sibling", ""} {
		if err := s.removeDir(bad); err == nil {
			t.Errorf("removeDir(%q) should be refused", bad)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("something outside was touched")
	}

	// A normal install folder goes, with a link inside it removed but its target kept.
	dir := filepath.Join(root, "llama")
	if err := os.MkdirAll(filepath.Join(dir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "build", "bin"), []byte("x"), 0o755)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.removeDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("folder still there")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("followed a link out of the install folder")
	}
	if err := s.removeDir(dir); err != nil {
		t.Fatalf("already gone should be fine: %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	// The install folder itself is a link: the link goes, not what it points to.
	linked := filepath.Join(root, "linked")
	if err := os.Symlink(outside, linked); err != nil {
		t.Fatal(err)
	}
	if err := s.removeDir(linked); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(linked); !os.IsNotExist(err) {
		t.Fatal("link still there")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("deleted through the link")
	}

	// The installs directory reached through a link is refused when the
	// parent isn't really the installs directory.
	real := filepath.Join(t.TempDir(), "real")
	os.MkdirAll(filepath.Join(real, "inst"), 0o755)
	linkRoot := filepath.Join(t.TempDir(), "linkroot")
	os.Symlink(real, linkRoot)
	s2 := &Service{d: Deps{Dir: linkRoot}}
	if err := s2.removeDir(filepath.Join(linkRoot, "inst")); err != nil {
		t.Fatalf("the installs directory may itself be a link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "inst")); !os.IsNotExist(err) {
		t.Fatal("not removed through a linked installs directory")
	}
}
