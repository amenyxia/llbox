package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/files"
	"github.com/amenyxia/llbox/internal/hf"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/secrets"
	"github.com/amenyxia/llbox/internal/tasks"
)

// HFTokenSecret is the secret name holding the Hugging Face token.
const HFTokenSecret = "hf_token"

// hfRoutes registers the Hugging Face picker and downloads (DESIGN §9).
func (a *API) hfRoutes() {
	if a.d.HF == nil || a.d.Files == nil || a.d.Tasks == nil {
		return
	}
	a.handle("GET /api/v2/hf/status", "hf.status", auth.FilesRead, a.hfStatus)
	a.handle("GET /api/v2/hf/search", "hf.search", auth.FilesRead, a.hfSearch)
	a.handle("GET /api/v2/hf/files", "hf.files", auth.FilesRead, a.hfFiles)
	a.handle("POST /api/v2/hf/download", "hf.download", auth.FilesManage, a.hfDownload)
	a.handle("POST /api/v2/hf/cli/install", "hf.cli_install", auth.InstallsManage, a.hfInstallCLI)
	a.handle("PUT /api/v2/hf/token", "hf.token", auth.SettingsManage, a.hfSetToken)
}

func (a *API) writeHFErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hf.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, hf.ErrGated):
		httpx.WriteError(w, http.StatusForbidden, "gated", err.Error())
	case errors.Is(err, hf.ErrRateLimited):
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", err.Error())
	case errors.Is(err, files.ErrInvalid):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		httpx.WriteError(w, http.StatusGatewayTimeout, "timeout", "Hugging Face did not answer in time")
	default:
		// Network failures reaching HF are not our internal errors; say so.
		a.log.Warn("hugging face request failed", "err", err)
		httpx.WriteError(w, http.StatusBadGateway, "upstream", "couldn't reach Hugging Face: "+err.Error())
	}
}

// hfToken reads the stored token ("" if unset or unreadable).
func (a *API) hfToken(ctx context.Context) string {
	if a.d.Secrets == nil {
		return ""
	}
	t, err := a.d.Secrets.Get(ctx, HFTokenSecret)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		a.log.Error("read hf token", "err", err)
	}
	return t
}

func (a *API) hfStatus(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	cli, found := hf.FindCLI()
	set := false
	if a.d.Secrets != nil {
		set, _ = a.d.Secrets.Has(r.Context(), HFTokenSecret)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"cli": cli, "cli_found": found, "token_set": set, "models_dir": a.d.Files.Dir(),
	})
}

func (a *API) hfSearch(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	list, err := a.d.HF.Search(r.Context(), q.Get("q"), limit)
	if err != nil {
		a.writeHFErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"repos": nonNil(list)})
}

// vram is the GPU memory budget used for the "fits?" hint: the sum over
// GPUs (llama.cpp splits across them), or 0 when unknown.
func (a *API) vram(ctx context.Context) int64 {
	if a.d.Facts == nil {
		return 0
	}
	var total int64
	for _, g := range a.d.Facts.Get(ctx).GPUs {
		total += int64(g.VRAM)
	}
	return total
}

func (a *API) hfFiles(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	q := r.URL.Query()
	list, err := a.d.HF.Files(r.Context(), q.Get("repo"), q.Get("revision"))
	if err != nil {
		a.writeHFErr(w, err)
		return
	}
	g := hf.GroupGGUF(list)
	v := a.vram(r.Context())
	if v > 0 {
		g.Annotate(v)
	}
	g.Quants, g.MMProj, g.Other = nonNil(g.Quants), nonNil(g.MMProj), nonNil(g.Other)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"repo": q.Get("repo"), "vram": v, "files": g})
}

// defaultDest is the folder a repo downloads into: its name, under the
// models folder ("unsloth/Qwen3-0.6B-GGUF" → "Qwen3-0.6B-GGUF").
func defaultDest(repo string) string { return path.Base(repo) }

func (a *API) hfDownload(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Repo     string   `json:"repo"`
		Revision string   `json:"revision"`
		Include  []string `json:"include"` // repo paths (or globs)
		Dest     string   `json:"dest"`    // folder relative to the models folder; default: repo name
		HighPerf bool     `json:"high_perf"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if len(in.Include) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "include: pick at least one file")
		return
	}
	if in.Dest == "" {
		in.Dest = defaultDest(in.Repo)
	}
	dest, err := a.d.Files.Abs(in.Dest)
	if err == nil && dest == a.d.Files.Dir() {
		err = fmt.Errorf("%w: dest must be a folder inside the models folder", files.ErrInvalid)
	}
	if err != nil {
		a.writeHFErr(w, err)
		return
	}
	ctx := r.Context()
	// Expected size from the metadata, for real progress. This also checks
	// the repo exists (and is accessible with the token) before starting.
	list, err := a.d.HF.Files(ctx, in.Repo, in.Revision)
	if err != nil {
		a.writeHFErr(w, err)
		return
	}
	var expected int64
	matched := 0
	for _, f := range list {
		for _, p := range in.Include {
			if f.Path == p || (strings.ContainsAny(p, "*?[") && globMatch(p, f.Path)) {
				expected += f.Size
				matched++
				break
			}
		}
	}
	if matched == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "include: none of the selected files exist in the repository")
		return
	}
	cli, found := hf.FindCLI()
	if !found {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "hf_missing", "the hf command-line tool isn't installed; install it first")
		return
	}
	spec := hf.DownloadSpec{
		Repo: in.Repo, Revision: in.Revision, Include: in.Include, Dest: dest,
		Expected: expected, Token: a.hfToken(ctx), HighPerf: in.HighPerf,
	}
	rel, _ := a.d.Files.Rel(dest)
	t := a.d.Tasks.Start("download", "Download "+in.Repo, rel, func(run *tasks.Run) error {
		run.Logf("downloading %d file(s), %s, from %s into %s", matched, humanBytes(expected), in.Repo, rel)
		return hf.Download(run.Context(), cli, spec,
			func(line string) { run.Logf("%s", line) },
			func(p float64) { run.SetProgress(&p) })
	})
	httpx.SetOp(r, "hf.download", in.Repo)
	httpx.SetSummary(r, fmt.Sprintf("downloading %d file(s) from %s into %s", matched, in.Repo, rel))
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": t, "dest": rel, "expected": expected})
}

func (a *API) hfInstallCLI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	t := a.d.Tasks.Start("tool", "Install the hf command-line tool", "hf", func(run *tasks.Run) error {
		p, err := hf.InstallCLI(run.Context(), func(line string) { run.Logf("%s", line) })
		if err == nil {
			run.Logf("installed: %s", p)
		}
		return err
	})
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": t})
}

func (a *API) hfSetToken(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Secrets == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	var in struct {
		Token string `json:"token"` // "" removes it
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	in.Token = strings.TrimSpace(in.Token)
	if strings.ContainsAny(in.Token, " \t\r\n") || len(in.Token) > 512 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "that doesn't look like a Hugging Face token")
		return
	}
	if err := a.d.Secrets.Set(r.Context(), HFTokenSecret, in.Token); err != nil {
		a.log.Error("store hf token", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if in.Token == "" {
		httpx.SetSummary(r, "removed the Hugging Face token")
	} else {
		httpx.SetSummary(r, "set the Hugging Face token")
	}
	w.WriteHeader(http.StatusNoContent)
}

// globMatch matches like Python's fnmatch (what hf uses for --include):
// '*' also crosses '/'.
func globMatch(pattern, name string) bool {
	if ok, err := path.Match(pattern, name); err == nil && ok {
		return true
	}
	// path.Match's '*' stops at '/'; retry with the pattern's '*' allowed to
	// span segments by matching against every suffix split.
	if !strings.Contains(pattern, "*") {
		return false
	}
	return fnmatch(pattern, name)
}

// fnmatch is a small '*' / '?' matcher where '*' matches any run of bytes.
func fnmatch(p, s string) bool {
	for len(p) > 0 {
		switch p[0] {
		case '*':
			for i := len(s); i >= 0; i-- {
				if fnmatch(p[1:], s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
			p, s = p[1:], s[1:]
		default:
			if s == "" || p[0] != s[0] {
				return false
			}
			p, s = p[1:], s[1:]
		}
	}
	return s == ""
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
