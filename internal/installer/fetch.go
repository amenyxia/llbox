package installer

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/tasks"
)

// GitLock records the checked-out revision.
type GitLock struct {
	Repo   string `json:"repo"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
}

// AssetLock records one downloaded release asset.
type AssetLock struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// ReleaseLock records the release a prebuilt install came from.
type ReleaseLock struct {
	Repo   string      `json:"repo"`
	Tag    string      `json:"tag"`
	Assets []AssetLock `json:"assets"`
}

// fetchGit clones repo into dir (or fetches if it is already a checkout)
// and checks out ref. It returns the resolved commit.
func (s *Service) fetchGit(ctx context.Context, r *tasks.Run, dir string, g *recipe.GitSource, pull bool) (*GitLock, error) {
	ref := g.Ref
	if ref == "" {
		ref = "HEAD"
	}
	isRepo := exists(filepath.Join(dir, ".git"))
	switch {
	case !isRepo:
		empty, err := dirEmpty(dir)
		if err != nil {
			return nil, err
		}
		if !empty {
			return nil, fmt.Errorf("%s is not empty and not a git checkout", dir)
		}
		r.SetStep("Downloading source")
		// Blobless clone: full history for checkout/update, much smaller download.
		if err := s.run(ctx, r, "", "git", "clone", "--filter=blob:none", "--", g.Repo, dir); err != nil {
			return nil, err
		}
	case pull:
		r.SetStep("Fetching updates")
		if err := s.run(ctx, r, dir, "git", "fetch", "--tags", "--force", "origin"); err != nil {
			return nil, err
		}
	}
	if ref != "HEAD" {
		r.SetStep("Checking out " + ref)
		// Prefer the remote branch when ref names one, so updates move forward.
		target := ref
		if s.gitOK(ctx, dir, "rev-parse", "--verify", "--quiet", "origin/"+ref) {
			target = "origin/" + ref
		}
		if err := s.run(ctx, r, dir, "git", "-c", "advice.detachedHead=false", "checkout", "--force", target, "--"); err != nil {
			return nil, err
		}
	} else if pull {
		if err := s.run(ctx, r, dir, "git", "merge", "--ff-only", "@{upstream}"); err != nil {
			return nil, err
		}
	}
	commit, err := s.output(ctx, dir, "git", "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	return &GitLock{Repo: g.Repo, Ref: g.Ref, Commit: strings.TrimSpace(commit)}, nil
}

type ghRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// fetchRelease finds the newest release of the GitHub repo that has an
// asset matching every pattern (prereleases included: some projects, like
// llama.cpp, publish every build as one), downloads and extracts them into
// dir.
func (s *Service) fetchRelease(ctx context.Context, r *tasks.Run, dir string, rel *recipe.ReleaseSource, patterns []string) (*ReleaseLock, error) {
	if len(patterns) == 0 {
		return nil, errors.New("release source has no asset pattern")
	}
	r.SetStep("Finding release")
	url := s.githubAPI + "/repos/" + rel.GitHub + "/releases?per_page=30"
	if rel.Tag != "" {
		url = s.githubAPI + "/repos/" + rel.GitHub + "/releases/tags/" + rel.Tag
	}
	var releases []ghRelease
	if rel.Tag != "" {
		var one ghRelease
		if err := s.getJSON(ctx, url, &one); err != nil {
			return nil, err
		}
		releases = []ghRelease{one}
	} else if err := s.getJSON(ctx, url, &releases); err != nil {
		return nil, err
	}

	for _, rl := range releases {
		if rl.Draft {
			continue
		}
		var picked []AssetLock
		for _, pat := range patterns {
			for _, a := range rl.Assets {
				if ok, _ := path.Match(pat, a.Name); ok {
					picked = append(picked, AssetLock{Name: a.Name, URL: a.URL})
					break
				}
			}
		}
		if len(picked) != len(patterns) {
			continue
		}
		r.Logf("Using release %s of %s", rl.TagName, rel.GitHub)
		for i := range picked {
			r.SetStep("Downloading " + picked[i].Name)
			sum, err := s.downloadExtract(ctx, r, picked[i].URL, picked[i].Name, dir)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", picked[i].Name, err)
			}
			picked[i].SHA256 = sum
		}
		return &ReleaseLock{Repo: rel.GitHub, Tag: rl.TagName, Assets: picked}, nil
	}
	return nil, fmt.Errorf("no recent release of %s has assets matching %v", rel.GitHub, patterns)
}

func (s *Service) getJSON(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(v)
}

// downloadExtract downloads url to a temp file (hashing it), then extracts
// .tar.gz/.tgz/.zip archives into dir, or copies any other file into dir.
func (s *Service) downloadExtract(ctx context.Context, r *tasks.Run, url, name, dir string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	res, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: %s", res.Status)
	}
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	pr := &progressReader{r: res.Body, total: res.ContentLength, run: r}
	if _, err := io.Copy(io.MultiWriter(tmp, h), pr); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	r.Logf("Downloaded %s (%d bytes, sha256 %s)", name, pr.n, sum)
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	r.SetStep("Extracting " + name)
	switch {
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		err = extractTarGz(tmp, dir)
	case strings.HasSuffix(name, ".zip"):
		var st os.FileInfo
		if st, err = tmp.Stat(); err == nil {
			err = extractZip(tmp, st.Size(), dir)
		}
	default:
		err = copyInto(tmp, filepath.Join(dir, filepath.Base(name)))
	}
	return sum, err
}

type progressReader struct {
	r     io.Reader
	n     int64
	total int64
	last  int64
	run   *tasks.Run
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.total > 0 && p.n-p.last > p.total/50 {
		p.last = p.n
		f := float64(p.n) / float64(p.total)
		p.run.SetProgress(&f)
	}
	return n, err
}

// safeJoin resolves an archive member name inside dir, rejecting absolute
// paths and anything that escapes dir ("zip slip").
func safeJoin(dir, name string) (string, error) {
	name = filepath.FromSlash(name)
	if filepath.IsAbs(name) || strings.HasPrefix(name, `\`) || filepath.VolumeName(name) != "" {
		return "", fmt.Errorf("archive member %q has an absolute path", name)
	}
	p := filepath.Join(dir, name)
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive member %q escapes the install dir", name)
	}
	return p, nil
}

// checkLink rejects symlinks whose target would point outside dir.
func checkLink(dir, linkPath, target string) error {
	if filepath.IsAbs(target) {
		return fmt.Errorf("symlink %s → %s is absolute", linkPath, target)
	}
	resolved := filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(target))
	rel, err := filepath.Rel(dir, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("symlink %s → %s escapes the install dir", linkPath, target)
	}
	return nil
}

const maxExtractBytes = 64 << 30 // guard against decompression bombs

func extractTarGz(f io.Reader, dir string) error {
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := safeJoin(dir, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > maxExtractBytes {
				return errors.New("archive too large")
			}
			if err := writeFile(p, tr, os.FileMode(h.Mode)&0o777); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := checkLink(dir, p, h.Linkname); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			_ = os.Remove(p)
			if err := os.Symlink(h.Linkname, p); err != nil {
				return err
			}
		default:
			// Hard links, devices, fifos: not needed for engine builds.
		}
	}
}

func extractZip(f io.ReaderAt, size int64, dir string) error {
	zr, err := zip.NewReader(f, size)
	if err != nil {
		return err
	}
	var total uint64
	for _, zf := range zr.File {
		p, err := safeJoin(dir, zf.Name)
		if err != nil {
			return err
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		total += zf.UncompressedSize64
		if total > maxExtractBytes {
			return errors.New("archive too large")
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			target, err := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if err != nil {
				return err
			}
			if err := checkLink(dir, p, string(target)); err != nil {
				return err
			}
			_ = os.Remove(p)
			if err := os.Symlink(string(target), p); err != nil {
				return err
			}
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		mode := zf.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		err = writeFile(p, rc, mode)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeFile(p string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	_ = os.Remove(p) // replace symlinks rather than writing through them
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func copyInto(r io.Reader, dst string) error { return writeFile(dst, r, 0o755) }

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func dirEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return len(entries) == 0, err
}
