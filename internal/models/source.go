package models

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// HFScheme prefixes a Hugging Face file reference: hf://org/repo/path/file
// or hf://org/repo@revision/path/file.
const HFScheme = "hf://"

// HFSource is one file in a Hugging Face repository. Downloaded files live
// at LocalPath inside the models folder, so a reference always maps to the
// same place on every computer.
type HFSource struct{ Repo, Revision, File string }

var (
	hfRepoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
	hfRevRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// IsHFRef reports whether s is written as an hf:// reference.
func IsHFRef(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), HFScheme) }

// ParseHFSource parses "hf://org/repo[@rev]/path/in/repo".
func ParseHFSource(s string) (HFSource, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), HFScheme)
	if !ok {
		return HFSource{}, fmt.Errorf("%q isn't an hf:// reference", s)
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 {
		return HFSource{}, fmt.Errorf("%q: want hf://org/repo/path/to/file", s)
	}
	h := HFSource{Repo: parts[0] + "/" + parts[1], File: parts[2]}
	if repo, rev, found := strings.Cut(h.Repo, "@"); found {
		h.Repo, h.Revision = repo, rev
	}
	return h, h.Validate()
}

// Validate checks the repo, revision and file path.
func (h HFSource) Validate() error {
	if !hfRepoRe.MatchString(h.Repo) || strings.Contains(h.Repo, "..") {
		return fmt.Errorf("%q isn't a Hugging Face repository name (org/name)", h.Repo)
	}
	if h.Revision != "" && !hfRevRe.MatchString(h.Revision) {
		return fmt.Errorf("revision %q has unsupported characters", h.Revision)
	}
	f := h.File
	if f == "" || strings.ContainsAny(f, "\\\r\n\x00") || strings.HasPrefix(f, "/") || path.Clean(f) != f || f == "." {
		return fmt.Errorf("file %q must be a plain path inside the repository", f)
	}
	for _, seg := range strings.Split(f, "/") {
		if seg == ".." || seg == "." {
			return fmt.Errorf("file %q must be a plain path inside the repository", f)
		}
	}
	return nil
}

// String is the hf:// form.
func (h HFSource) String() string {
	repo := h.Repo
	if h.Revision != "" {
		repo += "@" + h.Revision
	}
	return HFScheme + repo + "/" + h.File
}

// Dir is the repository's folder inside the models folder: org/repo[@rev].
func (h HFSource) Dir() string {
	if h.Revision != "" {
		return h.Repo + "@" + h.Revision
	}
	return h.Repo
}

// LocalPath is where the file lives inside the models folder:
// org/repo[@rev]/path/in/repo.
func (h HFSource) LocalPath() string {
	return h.Dir() + "/" + h.File
}
