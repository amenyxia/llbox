// Package hf integrates with Hugging Face: a small metadata client for the
// public HTTP API (search, file trees), GGUF-aware grouping of repo files for
// the model picker, and wrappers around the official `hf` CLI, which stays the
// download engine (DESIGN §9).
package hf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBase    = "https://huggingface.co"
	requestTimeout = 30 * time.Second
	maxSearchBody  = 4 << 20  // a search page of 100 repos is ~100 KB
	maxTreeBody    = 32 << 20 // one page of a recursive tree listing
	maxTreePages   = 100
	maxTreeFiles   = 200000
)

var (
	// ErrNotFound means the repo (or revision) does not exist, or is private
	// and the token cannot see it (HF answers 404 for those too).
	ErrNotFound = errors.New("hf: repository or revision not found")
	// ErrGated means the repo needs an accepted license and/or a token.
	ErrGated = errors.New("hf: access denied (gated or private repository)")
	// ErrRateLimited means HF answered 429.
	ErrRateLimited = errors.New("hf: rate limited by Hugging Face, retry later")
)

// repoRe matches "owner/name" repo IDs as HF allows them.
var repoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Client talks to the Hugging Face metadata API. It never downloads model
// files; that is the `hf` CLI's job.
type Client struct {
	hc    *http.Client
	token func() string
	base  string
}

// NewClient returns a Client. httpClient may be nil (a default with a 30s
// timeout is used); token may be nil or return "" for anonymous access. The
// token is read per request so a rotated secret takes effect immediately.
func NewClient(httpClient *http.Client, token func() string) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: requestTimeout}
	}
	return &Client{hc: httpClient, token: token, base: defaultBase}
}

// RepoSummary is one search hit.
type RepoSummary struct {
	ID           string    `json:"id"`
	Downloads    int       `json:"downloads"`
	Likes        int       `json:"likes"`
	Tags         []string  `json:"tags"`
	Gated        bool      `json:"gated"`
	LastModified time.Time `json:"last_modified"`
}

// Search queries /api/models sorted by downloads. limit is clamped to 1..100.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]RepoSummary, error) {
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	q := url.Values{}
	q.Set("search", query)
	q.Set("sort", "downloads")
	q.Set("limit", strconv.Itoa(limit))
	body, _, err := c.get(ctx, c.base+"/api/models?"+q.Encode(), maxSearchBody)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID           string          `json:"id"`
		Downloads    int             `json:"downloads"`
		Likes        int             `json:"likes"`
		Tags         []string        `json:"tags"`
		Gated        json.RawMessage `json:"gated"` // false | "auto" | "manual"
		LastModified string          `json:"lastModified"`
		CreatedAt    string          `json:"createdAt"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("hf: decode search response: %w", err)
	}
	out := make([]RepoSummary, 0, len(raw))
	for _, r := range raw {
		if r.ID == "" {
			continue
		}
		s := RepoSummary{ID: r.ID, Downloads: r.Downloads, Likes: r.Likes, Tags: r.Tags}
		g := strings.TrimSpace(string(r.Gated))
		s.Gated = g != "" && g != "false" && g != "null"
		for _, ts := range []string{r.LastModified, r.CreatedAt} {
			if t, err := time.Parse(time.RFC3339, ts); err == nil {
				s.LastModified = t
				break
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// RepoFile is one file in a repo tree.
type RepoFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	LFS    bool   `json:"lfs"`
	SHA256 string `json:"sha256,omitempty"`
}

// Files lists every file of repo at revision ("" means "main"), following the
// Link-header pagination of the recursive tree endpoint. Directories are
// omitted.
func (c *Client) Files(ctx context.Context, repo, revision string) ([]RepoFile, error) {
	if !repoRe.MatchString(repo) {
		return nil, fmt.Errorf("hf: invalid repo id %q (want owner/name)", repo)
	}
	if revision == "" {
		revision = "main"
	}
	if strings.ContainsAny(revision, "\x00\r\n") {
		return nil, fmt.Errorf("hf: invalid revision %q", revision)
	}
	next := c.base + "/api/models/" + repo + "/tree/" + url.PathEscape(revision) + "?recursive=1"
	baseURL, _ := url.Parse(c.base)
	var files []RepoFile
	for page := 0; next != ""; page++ {
		if page >= maxTreePages {
			return nil, fmt.Errorf("hf: tree of %s has more than %d pages", repo, maxTreePages)
		}
		body, hdr, err := c.get(ctx, next, maxTreeBody)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", repo, err)
		}
		var entries []struct {
			Type string `json:"type"`
			Path string `json:"path"`
			Size int64  `json:"size"`
			LFS  *struct {
				OID  string `json:"oid"`
				Size int64  `json:"size"`
			} `json:"lfs"`
		}
		if err := json.Unmarshal(body, &entries); err != nil {
			return nil, fmt.Errorf("hf: decode tree of %s: %w", repo, err)
		}
		for _, e := range entries {
			if e.Type != "file" {
				continue
			}
			f := RepoFile{Path: e.Path, Size: e.Size}
			if e.LFS != nil {
				f.LFS, f.SHA256 = true, e.LFS.OID
				if e.LFS.Size > 0 {
					f.Size = e.LFS.Size
				}
			}
			files = append(files, f)
		}
		if len(files) > maxTreeFiles {
			return nil, fmt.Errorf("hf: tree of %s has too many files", repo)
		}
		next = nextLink(hdr.Get("Link"))
		if next == "" {
			break
		}
		// Never follow a Link to another host: the bearer token would leak.
		nu, err := url.Parse(next)
		if err != nil {
			return nil, fmt.Errorf("hf: bad Link header: %w", err)
		}
		if !nu.IsAbs() {
			next = baseURL.ResolveReference(nu).String()
		} else if nu.Host != baseURL.Host || nu.Scheme != baseURL.Scheme {
			return nil, fmt.Errorf("hf: refusing pagination link to foreign host %q", nu.Host)
		}
	}
	return files, nil
}

var linkNextRe = regexp.MustCompile(`<([^>]+)>\s*;[^,]*\brel="?next"?`)

// nextLink extracts the rel="next" target from an RFC 8288 Link header.
func nextLink(h string) string {
	if m := linkNextRe.FindStringSubmatch(h); m != nil {
		return m[1]
	}
	return ""
}

// get performs one authenticated GET with a 30s deadline and a body cap.
func (c *Client) get(ctx context.Context, u string, limit int64) ([]byte, http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "llbox")
	tok := ""
	if c.token != nil {
		tok = strings.TrimSpace(c.token())
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("hf: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("hf: read response: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, nil, fmt.Errorf("hf: response larger than %d bytes", limit)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		return body, resp.Header, nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		hint := "this repository is gated or private: accept its license on the Hugging Face page and set a Hugging Face token in llbox settings"
		if tok != "" {
			hint = "access denied with the configured token: accept the repository's license on its Hugging Face page and make sure the token may read it"
		}
		return nil, nil, fmt.Errorf("%w (HTTP %d): %s", ErrGated, resp.StatusCode, hint)
	case resp.StatusCode == http.StatusNotFound:
		return nil, nil, ErrNotFound
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, nil, ErrRateLimited
	}
	return nil, nil, fmt.Errorf("hf: unexpected HTTP %d: %s", resp.StatusCode, snippet(body))
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
