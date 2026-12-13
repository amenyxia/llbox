package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/hf"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
)

// maxINI bounds an imported models.ini.
const maxINI = 4 << 20

// modelRoutes registers models, parameter layers, profiles and catalogs.
func (a *API) modelRoutes() {
	if a.d.Models == nil {
		return
	}
	a.handle("GET /api/v2/models", "models.list", auth.ModelsRead, a.listModels)
	a.handle("POST /api/v2/models", "models.create", auth.ModelsEdit, a.createModel)
	a.handle("GET /api/v2/models/{id}", "models.get", auth.ModelsRead, a.getModel)
	a.handle("PATCH /api/v2/models/{id}", "models.update", auth.ModelsEdit, a.updateModel)
	a.handle("DELETE /api/v2/models/{id}", "models.delete", auth.ModelsEdit, a.deleteModel)
	a.handle("GET /api/v2/models/{id}/effective", "models.effective", auth.ModelsRead, a.effectiveModel)
	a.handle("POST /api/v2/models/{id}/start", "models.start", auth.ModelsLoad, a.startModel)
	a.handle("GET /api/v2/models/{id}/check", "models.check", auth.ModelsRead, a.checkModel)
	a.handle("POST /api/v2/models/{id}/download", "models.download", auth.ModelsLoad, a.downloadModel)
	if a.d.Loader != nil {
		a.handle("POST /api/v2/models/{id}/prompt", "models.prompt", auth.ModelsLoad, a.promptModel)
	}

	a.handle("GET /api/v2/param-layers", "layers.get", auth.ModelsRead, a.getLayer)
	a.handle("GET /api/v2/param-layers/list", "layers.list", auth.ModelsRead, a.listLayers)
	a.handle("PUT /api/v2/param-layers", "layers.put", auth.ModelsEdit, a.putLayer)
	a.handle("DELETE /api/v2/param-layers", "layers.delete", auth.ModelsEdit, a.deleteLayer)
	a.handle("GET /api/v2/profiles", "profiles.list", auth.ModelsRead, a.listProfiles)

	a.handle("GET /api/v2/installs/{id}/params", "installs.params", auth.ModelsRead, a.installParams)
	a.handle("GET /api/v2/installs/{id}/profile", "installs.profile_get", auth.ModelsRead, a.getActiveProfile)
	a.handle("PUT /api/v2/installs/{id}/profile", "installs.profile_set", auth.ModelsEdit, a.setActiveProfile)
	a.handle("GET /api/v2/installs/{id}/models.ini", "models.export", auth.ModelsRead, a.exportINI)
	a.handle("POST /api/v2/installs/{id}/models.ini", "models.import", auth.ModelsEdit, a.importINI)
}

func (a *API) writeModelsErr(w http.ResponseWriter, err error) {
	var ve *models.ValidationError
	switch {
	case errors.As(err, &ve):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, models.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, models.ErrExists):
		httpx.WriteError(w, http.StatusConflict, "exists", err.Error())
	case errors.Is(err, loader.ErrNotDownloaded):
		httpx.WriteError(w, http.StatusConflict, "not_downloaded", err.Error())
	case errors.Is(err, loader.ErrDownload):
		httpx.WriteError(w, http.StatusBadGateway, "download_failed", err.Error())
	default:
		a.writeEngineErr(w, err)
	}
}

// catalogFor returns the install's parameter catalog, or nil when its recipe
// has none (or no provider is wired).
func (a *API) catalogFor(ctx context.Context, installID string) (*params.Catalog, error) {
	if a.d.Params == nil {
		return nil, nil
	}
	return a.d.Params(ctx, installID)
}

// canon converts a possibly-nil catalog into a Canonicalizer without the
// typed-nil trap.
func canon(c *params.Catalog) models.Canonicalizer {
	if c == nil {
		return nil
	}
	return c
}

// requireInstall checks that an install exists (when installs are wired).
func (a *API) requireInstall(ctx context.Context, id string) error {
	if a.d.Installer == nil {
		return nil
	}
	if strings.TrimSpace(id) == "" {
		return &models.ValidationError{Field: "install_id", Message: "is required"}
	}
	_, err := a.d.Installer.Get(ctx, id)
	return err
}

// ---- models ----------------------------------------------------------------

type modelView struct {
	models.Model
	NeedsDownload     bool   `json:"needs_download,omitempty"`
	MeasuredVRAMBytes int64  `json:"measured_vram_bytes,omitempty"`
	MeasuredRSSBytes  int64  `json:"measured_rss_bytes,omitempty"`
	MeasuredCtxSize   string `json:"measured_ctx_size,omitempty"`
}

func (a *API) listModels(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	list, err := a.d.Models.List(r.Context(), r.URL.Query().Get("install"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	var mem map[string]ModelMemoryRecord
	if a.d.ModelMemory != nil {
		mem = a.d.ModelMemory(r.Context())
	}
	// needs_download marks models whose files still have to be downloaded.
	out := make([]modelView, 0, len(list))
	for i := range list {
		v := modelView{Model: list[i]}
		if a.d.Loader != nil {
			v.NeedsDownload = len(a.d.Loader.Missing(&list[i])) > 0
		}
		if rec, ok := mem[list[i].ID]; ok {
			v.MeasuredVRAMBytes = rec.VRAMBytes
			v.MeasuredRSSBytes = rec.RSSBytes
			v.MeasuredCtxSize = rec.CtxSize
		}
		out = append(out, v)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"models": out})
}

type modelInput struct {
	ID        string            `json:"id"`
	InstallID string            `json:"install_id"`
	Name      *string           `json:"name"`
	Family    *string           `json:"family"`
	Files     *[]models.File    `json:"files"`
	Params    map[string]string `json:"params"`
	Tags      *[]string         `json:"tags"`
	Notes     *string           `json:"notes"`
}

// canonParams rewrites aliases to canonical keys.
func canonParams(c *params.Catalog, p map[string]string) map[string]string {
	if c == nil || p == nil {
		return p
	}
	out := make(map[string]string, len(p))
	for k, v := range p {
		out[c.Canonical(k)] = v
	}
	return out
}

func (a *API) createModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in modelInput
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ctx := r.Context()
	if err := a.requireInstall(ctx, in.InstallID); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	cat, err := a.catalogFor(ctx, in.InstallID)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	m := models.Model{ID: in.ID, InstallID: in.InstallID, Params: canonParams(cat, in.Params)}
	if in.Name != nil {
		m.Name = *in.Name
	}
	if in.Family != nil {
		m.Family = *in.Family
	}
	if in.Files != nil {
		m.Files = *in.Files
	}
	if in.Tags != nil {
		m.Tags = *in.Tags
	}
	if in.Notes != nil {
		m.Notes = *in.Notes
	}
	out, err := a.d.Models.Create(ctx, m)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetOp(r, "models.create", out.ID)
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (a *API) getModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	m, err := a.d.Models.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	v := modelView{Model: *m}
	if a.d.ModelMemory != nil {
		if rec, ok := a.d.ModelMemory(r.Context())[m.ID]; ok {
			v.MeasuredVRAMBytes = rec.VRAMBytes
			v.MeasuredRSSBytes = rec.RSSBytes
			v.MeasuredCtxSize = rec.CtxSize
		}
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

func (a *API) updateModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in modelInput
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ctx := r.Context()
	if in.ID != "" || in.InstallID != "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "id and install_id can't be changed; create a new model instead")
		return
	}
	cur, err := a.d.Models.Get(ctx, r.PathValue("id"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	patch := models.Patch{Name: in.Name, Family: in.Family, Files: in.Files, Tags: in.Tags, Notes: in.Notes}
	if in.Params != nil {
		cat, err := a.catalogFor(ctx, cur.InstallID)
		if err != nil {
			a.writeModelsErr(w, err)
			return
		}
		p := canonParams(cat, in.Params)
		patch.Params = &p
	}
	out, err := a.d.Models.Update(ctx, cur.ID, patch)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) deleteModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	id := r.PathValue("id")
	if err := a.d.Models.Delete(r.Context(), id); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if a.d.DeleteModelMemory != nil {
		_ = a.d.DeleteModelMemory(r.Context(), id)
	}
	httpx.SetSummary(r, "deleted model "+id)
	w.WriteHeader(http.StatusNoContent)
}

// resolve returns a model's effective params.
func (a *API) resolve(ctx context.Context, id, profile string, request map[string]string) (*models.Model, *params.Catalog, []models.Effective, error) {
	m, err := a.d.Models.Get(ctx, id)
	if err != nil {
		return nil, nil, nil, err
	}
	cat, err := a.catalogFor(ctx, m.InstallID)
	if err != nil {
		return nil, nil, nil, err
	}
	eff, err := a.d.Models.Resolve(ctx, m, canon(cat), profile, request)
	return m, cat, eff, err
}

func (a *API) effectiveModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	_, _, eff, err := a.resolve(r.Context(), r.PathValue("id"), r.URL.Query().Get("profile"), nil)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"params": eff})
}

func (a *API) startModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Loader == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	var in struct {
		Profile string            `json:"profile"`
		Params  map[string]string `json:"params"`
	}
	if r.ContentLength != 0 {
		if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
			return
		}
	}
	wait, force := readLoadOptions(r)
	job, err := a.d.Loader.PrepareModel(r.Context(), r.PathValue("id"), loader.Options{Profile: in.Profile, Params: in.Params, Force: force, Download: true})
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetOp(r, "models.start", job.Target.ModelID)
	a.load(w, r, job, wait)
}

// ---- layers & profiles -----------------------------------------------------

func (a *API) getLayer(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	p, err := a.d.Models.GetLayer(r.Context(), r.URL.Query().Get("scope"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"scope": r.URL.Query().Get("scope"), "params": p})
}

func (a *API) listLayers(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	layers, err := a.d.Models.ListLayers(r.Context(), r.URL.Query().Get("prefix"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"layers": layers})
}

func (a *API) putLayer(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Params map[string]string `json:"params"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ctx := r.Context()
	scope := r.URL.Query().Get("scope")
	// Canonicalise through the install's catalog when the scope names one.
	installID := ""
	switch {
	case strings.HasPrefix(scope, "install:"):
		installID = strings.TrimPrefix(scope, "install:")
	case strings.HasPrefix(scope, "family:"):
		installID, _, _ = strings.Cut(strings.TrimPrefix(scope, "family:"), "/")
	case strings.HasPrefix(scope, "tag:"):
		installID, _, _ = strings.Cut(strings.TrimPrefix(scope, "tag:"), "/")
	}
	if installID != "" {
		if err := a.requireInstall(ctx, installID); err != nil {
			a.writeModelsErr(w, err)
			return
		}
		cat, err := a.catalogFor(ctx, installID)
		if err != nil {
			a.writeModelsErr(w, err)
			return
		}
		in.Params = canonParams(cat, in.Params)
	}
	if err := a.d.Models.SetLayer(ctx, scope, in.Params); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetOp(r, "layers.put", scope)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) deleteLayer(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	scope := r.URL.Query().Get("scope")
	if err := a.d.Models.DeleteLayer(r.Context(), scope); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetOp(r, "layers.delete", scope)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listProfiles(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	names, err := a.d.Models.Profiles(r.Context())
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"profiles": nonNil(names)})
}

func (a *API) getActiveProfile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	name, err := a.d.Models.ActiveProfile(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"profile": name})
}

func (a *API) setActiveProfile(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Profile string `json:"profile"` // "" = none
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ctx := r.Context()
	if err := a.requireInstall(ctx, r.PathValue("id")); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if err := a.d.Models.SetActiveProfile(ctx, r.PathValue("id"), in.Profile); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetSummary(r, "active profile = "+in.Profile)
	w.WriteHeader(http.StatusNoContent)
}

// ---- catalogs & INI ----------------------------------------------------------

func (a *API) installParams(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	if err := a.requireInstall(ctx, r.PathValue("id")); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	// The first time the editor opens (or after the engine changed), ask the
	// engine for its own list of settings; it's kept after that.
	if a.d.Installer != nil {
		if _, err := a.d.Installer.Discover(ctx, r.PathValue("id"), false); err != nil {
			a.log.Warn("couldn't read the engine's settings from its help", "install", r.PathValue("id"), "err", err)
		}
	}
	cat, err := a.catalogFor(ctx, r.PathValue("id"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if cat == nil {
		cat = &params.Catalog{Params: []params.Param{}}
	}
	httpx.WriteJSON(w, http.StatusOK, cat)
}

// checkModel reports problems that would stop a model loading and whether
// its files are on disk.
func (a *API) checkModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Loader == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	rep, err := a.d.Loader.Check(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

// downloadModel starts downloading a model's missing files (tasks under
// Activity) and returns at once.
func (a *API) downloadModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Loader == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	id := r.PathValue("id")
	rep, err := a.d.Loader.Check(r.Context(), id)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if !rep.Download {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"started": false})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
		defer cancel()
		if err := a.d.Loader.Download(ctx, id); err != nil {
			a.log.Warn("model download", "model", id, "err", err)
		}
	}()
	httpx.SetSummary(r, "downloading files for "+id)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// iniPaths converts paths for INI import/export: relative paths live in the
// models folder; cat says which settings are paths.
func (a *API) iniPaths(cat *params.Catalog) *models.Paths {
	if a.d.Files == nil {
		return nil
	}
	return &models.Paths{
		IsPath: func(key string) bool {
			if cat == nil {
				return false
			}
			p, ok := cat.Lookup(key)
			return ok && p.Type == params.TypePath
		},
		Rel: a.d.Files.Rel,
		Abs: a.d.Files.Abs,
		HF:  a.resolveHF,
	}
}

// resolveHF picks the files llama.cpp's hf-repo ("org/repo[:QUANT]") and
// hf-file settings mean: the quant's file(s) (all shards; Q4_K_M by default,
// like llama.cpp), plus a multimodal projector when the repo has one.
func (a *API) resolveHF(ctx context.Context, repoTag, file string) ([]models.File, error) {
	if a.d.HF == nil {
		return nil, errors.New("Hugging Face isn't available on this computer")
	}
	repo, tag, _ := strings.Cut(repoTag, ":")
	list, err := a.d.HF.Files(ctx, repo, "")
	if err != nil {
		return nil, err
	}
	g := hf.GroupGGUF(list)
	var pick *hf.Quant
	for i, q := range g.Quants {
		switch {
		case file != "":
			for _, f := range q.Files {
				if f.Path == file {
					pick = &g.Quants[i]
				}
			}
		case tag != "" && strings.EqualFold(q.Name, tag):
			pick = &g.Quants[i]
		case tag == "" && q.Name == "Q4_K_M":
			pick = &g.Quants[i]
		}
	}
	if pick == nil && tag == "" && file == "" && len(g.Quants) > 0 {
		pick = &g.Quants[0]
	}
	if pick == nil {
		want := tag
		if file != "" {
			want = file
		}
		return nil, fmt.Errorf("no GGUF file matching %q in the repository", want)
	}
	src := func(p string) string { return models.HFSource{Repo: repo, File: p}.String() }
	var out []models.File
	for i, f := range pick.Files {
		role := models.RoleOther
		if i == 0 {
			role = models.RoleModel
		}
		out = append(out, models.File{Source: src(f.Path), Role: role})
	}
	if len(g.MMProj) > 0 {
		mm := g.MMProj[0]
		for _, f := range g.MMProj {
			if strings.Contains(strings.ToUpper(f.Path), "F16") {
				mm = f
				break
			}
		}
		out = append(out, models.File{Source: src(mm.Path), Role: models.RoleMMProj})
	}
	return out, nil
}

func (a *API) exportINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var paths *models.Paths
	if truthy(r.URL.Query().Get("absolute")) {
		cat, err := a.catalogFor(r.Context(), r.PathValue("id"))
		if err != nil {
			a.writeModelsErr(w, err)
			return
		}
		paths = a.iniPaths(cat)
	}
	data, err := a.d.Models.ExportINI(r.Context(), r.PathValue("id"), paths)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="models.ini"`)
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func (a *API) importINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		INI     string `json:"ini"`
		Replace bool   `json:"replace"`
	}
	if httpx.DecodeJSON(w, r, &in, maxINI) != nil {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if err := a.requireInstall(ctx, id); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	cat, err := a.catalogFor(ctx, id)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	res, err := a.d.Models.ImportINI(ctx, id, []byte(in.INI), canon(cat), in.Replace, a.iniPaths(cat))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetSummary(r, "imported models.ini")
	// Importing never downloads; say which models still need their files.
	needs := []string{}
	if a.d.Loader != nil {
		for _, id := range append(append([]string{}, res.Created...), res.Updated...) {
			if m, err := a.d.Models.Get(ctx, id); err == nil && len(a.d.Loader.Missing(m)) > 0 {
				needs = append(needs, id)
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"created": nonNil(res.Created), "updated": nonNil(res.Updated), "warnings": nonNil(res.Warnings),
		"needs_download": needs,
	})
}
