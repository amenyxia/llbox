// Package files manages the node's model directory: listing, folders,
// moves and deletes. Every operation goes through an os.Root, so no path —
// however it is spelled — can reach outside the directory (DESIGN §12.1).
package files

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Errors.
var (
	ErrNotFound = errors.New("no such file or folder")
	ErrExists   = errors.New("already exists")
	ErrInvalid  = errors.New("invalid path")
	ErrTooLarge = errors.New("file too large")
)

// Entry is one file or folder.
type Entry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"` // slash-separated, relative to the root
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"` // files: bytes; folders: total of contents (from the usage cache)
	Modified time.Time `json:"modified"`
	Refs     []string  `json:"refs,omitempty"` // model ids using this path (filled by the caller)
}

// Manager serves one root directory.
type Manager struct {
	dir string

	mu       sync.Mutex
	usage    map[string]int64 // rel dir → total bytes
	usageAt  time.Time
	usageTTL time.Duration
}

// New creates the root directory if needed and returns a Manager for it.
func New(dir string) (*Manager, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	return &Manager{dir: abs, usageTTL: time.Minute}, nil
}

// Dir returns the absolute root.
func (m *Manager) Dir() string { return m.dir }

func (m *Manager) root() (*os.Root, error) { return os.OpenRoot(m.dir) }

// clean normalizes a user-supplied relative path ("" = root). It rejects
// absolute paths and anything that climbs out; os.Root enforces the same
// for symlinks at access time.
func clean(rel string) (string, error) {
	rel = strings.ReplaceAll(rel, `\`, "/")
	if strings.HasPrefix(rel, "/") || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("%w: %q must be relative to the models folder", ErrInvalid, rel)
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: %q", ErrInvalid, rel)
		}
	}
	c := path.Clean("/" + rel)[1:]
	if c == "" {
		return ".", nil
	}
	return c, nil
}

// Abs returns the absolute path of rel inside the root (for engines).
func (m *Manager) Abs(rel string) (string, error) {
	c, err := clean(rel)
	if err != nil {
		return "", err
	}
	return filepath.Join(m.dir, filepath.FromSlash(c)), nil
}

// Rel converts an absolute path inside the root to a relative one; ok is
// false for paths outside it.
func (m *Manager) Rel(abs string) (string, bool) {
	r, err := filepath.Rel(m.dir, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", false
	}
	return filepath.ToSlash(r), true
}

// List returns the entries of a folder, folders first, then by name.
func (m *Manager) List(rel string) ([]Entry, error) {
	c, err := clean(rel)
	if err != nil {
		return nil, err
	}
	r, err := m.root()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := r.Open(c)
	if err != nil {
		return nil, mapErr(err)
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, mapErr(err)
	}
	usage := m.usageMap()
	out := make([]Entry, 0, len(des))
	for _, d := range des {
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			continue // hf's .cache etc.
		}
		info, err := d.Info()
		if err != nil {
			continue
		}
		p := name
		if c != "." {
			p = c + "/" + name
		}
		e := Entry{Name: name, Path: p, Dir: d.IsDir(), Modified: info.ModTime()}
		if e.Dir {
			e.Size = usage[p]
		} else {
			e.Size = info.Size()
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// Stat returns one entry.
func (m *Manager) Stat(rel string) (*Entry, error) {
	c, err := clean(rel)
	if err != nil {
		return nil, err
	}
	r, err := m.root()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	info, err := r.Stat(c)
	if err != nil {
		return nil, mapErr(err)
	}
	e := &Entry{Name: info.Name(), Path: c, Dir: info.IsDir(), Size: info.Size(), Modified: info.ModTime()}
	if e.Dir {
		e.Size = m.usageMap()[c]
	}
	return e, nil
}

// Mkdir creates a folder (and parents).
func (m *Manager) Mkdir(rel string) error {
	c, err := clean(rel)
	if err != nil || c == "." {
		return fmt.Errorf("%w: folder name required", ErrInvalid)
	}
	r, err := m.root()
	if err != nil {
		return err
	}
	defer r.Close()
	defer m.invalidate()
	return mapErr(r.MkdirAll(c, 0o755))
}

// Move renames a file or folder within the root.
func (m *Manager) Move(from, to string) error {
	f, err := clean(from)
	if err != nil {
		return err
	}
	t, err := clean(to)
	if err != nil {
		return err
	}
	if f == "." || t == "." {
		return fmt.Errorf("%w: can't move the models folder itself", ErrInvalid)
	}
	if t == f || strings.HasPrefix(t, f+"/") {
		return fmt.Errorf("%w: can't move a folder into itself", ErrInvalid)
	}
	r, err := m.root()
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := r.Lstat(t); err == nil {
		return ErrExists
	}
	if dir := path.Dir(t); dir != "." {
		if err := r.MkdirAll(dir, 0o755); err != nil {
			return mapErr(err)
		}
	}
	defer m.invalidate()
	return mapErr(r.Rename(f, t))
}

// Delete removes a file or a folder with everything in it.
func (m *Manager) Delete(rel string) error {
	c, err := clean(rel)
	if err != nil {
		return err
	}
	if c == "." {
		return fmt.Errorf("%w: can't delete the models folder itself", ErrInvalid)
	}
	r, err := m.root()
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := r.Lstat(c); err != nil {
		return mapErr(err)
	}
	defer m.invalidate()
	return mapErr(r.RemoveAll(c))
}

// Usage returns total bytes under the root.
func (m *Manager) Usage() int64 { return m.usageMap()["."] }

func (m *Manager) cleanFile(rel string) (string, error) {
	norm := strings.ReplaceAll(rel, `\`, "/")
	if norm == "" || strings.HasSuffix(norm, "/") {
		return "", fmt.Errorf("%w: file path required", ErrInvalid)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: %q", ErrInvalid, rel)
		}
	}
	abs, err := m.Abs(rel)
	if err != nil {
		return "", err
	}
	c, ok := m.Rel(abs)
	if !ok || c == "." {
		return "", fmt.Errorf("%w: file path required", ErrInvalid)
	}
	return c, nil
}

// Open opens a regular file inside the root for reading. The caller must
// close the returned *os.File.
func (m *Manager) Open(rel string) (*os.File, os.FileInfo, error) {
	c, err := m.cleanFile(rel)
	if err != nil {
		return nil, nil, err
	}
	r, err := m.root()
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	f, err := r.Open(c)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, mapErr(err)
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: path is a directory", ErrInvalid)
	}
	return f, info, nil
}

// ReadText reads up to maxBytes from a regular file inside the root.
func (m *Manager) ReadText(rel string, maxBytes int64) ([]byte, error) {
	c, err := m.cleanFile(rel)
	if err != nil {
		return nil, err
	}
	r, err := m.root()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := r.Open(c)
	if err != nil {
		return nil, mapErr(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, mapErr(err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: path is a directory", ErrInvalid)
	}
	if maxBytes >= 0 {
		if info.Size() > maxBytes {
			return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrTooLarge, maxBytes)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrTooLarge, maxBytes)
		}
		return data, nil
	}
	return io.ReadAll(f)
}

// WriteText atomically writes data to rel inside the root.
func (m *Manager) WriteText(rel string, data []byte) error {
	_, err := m.SaveStream(rel, bytes.NewReader(data))
	return err
}

// SaveStream streams r into a temp file in the target directory inside the root
// and atomically renames it to rel, cleaning up the temp file on error.
func (m *Manager) SaveStream(rel string, r io.Reader) (int64, error) {
	if r == nil {
		return 0, fmt.Errorf("%w: nil reader", ErrInvalid)
	}
	c, err := m.cleanFile(rel)
	if err != nil {
		return 0, err
	}
	root, err := m.root()
	if err != nil {
		return 0, err
	}
	defer root.Close()

	if info, err := root.Lstat(c); err == nil && info.IsDir() {
		return 0, fmt.Errorf("%w: path is a directory", ErrInvalid)
	}
	dir := path.Dir(c)
	if dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return 0, mapErr(err)
		}
	}

	tmpRel, f, err := createTempInRoot(root, dir)
	if err != nil {
		return 0, mapErr(err)
	}
	closed, renamed := false, false
	defer func() {
		if !closed {
			_ = f.Close()
		}
		if !renamed {
			_ = root.Remove(tmpRel)
		}
	}()

	n, err := io.Copy(f, r)
	if err != nil {
		return n, err
	}
	closed = true
	if err := f.Close(); err != nil {
		return n, err
	}
	if err := root.Rename(tmpRel, c); err != nil {
		return n, mapErr(err)
	}
	renamed = true
	m.invalidate()
	return n, nil
}

func createTempInRoot(root *os.Root, dir string) (string, *os.File, error) {
	var buf [8]byte
	for range 16 {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", nil, err
		}
		name := ".llbox-tmp-" + hex.EncodeToString(buf[:])
		rel := name
		if dir != "." {
			rel = dir + "/" + name
		}
		f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return rel, f, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", nil, err
		}
	}
	return "", nil, fmt.Errorf("create temp file: %w", ErrExists)
}

func (m *Manager) invalidate() {
	m.mu.Lock()
	m.usage = nil
	m.mu.Unlock()
}

// usageMap returns cached folder sizes (recomputed at most once a minute;
// model folders are large but have few files, so a walk is cheap).
func (m *Manager) usageMap() map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.usage != nil && time.Since(m.usageAt) < m.usageTTL {
		return m.usage
	}
	u := map[string]int64{}
	_ = filepath.WalkDir(m.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(m.dir, p)
		dir := filepath.ToSlash(filepath.Dir(rel))
		for {
			u[dir] += info.Size()
			if dir == "." {
				break
			}
			dir = path.Dir(dir)
		}
		return nil
	})
	m.usage, m.usageAt = u, time.Now()
	return u
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	case strings.Contains(err.Error(), "path escapes"):
		return fmt.Errorf("%w: path escapes the models folder", ErrInvalid)
	}
	return err
}
