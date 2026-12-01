package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/recipe"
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

	a.handle("GET /api/v2/param-layers", "layers.get", auth.ModelsRead, a.getLayer)
	a.handle("PUT /api/v2/param-layers", "layers.put", auth.ModelsEdit, a.putLayer)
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

func (a *API) listModels(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	list, err := a.d.Models.List(r.Context(), r.URL.Query().Get("install"))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if list == nil {
		list = []models.Model{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"models": list})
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
	httpx.WriteJSON(w, http.StatusOK, m)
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
	if err := a.d.Models.Delete(r.Context(), r.PathValue("id")); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetSummary(r, "deleted model "+r.PathValue("id"))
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

// absModelPath resolves a stored model file path: relative paths are inside
// the models folder.
func (a *API) absModelPath(p string) (string, error) {
	if filepath.IsAbs(p) || a.d.Files == nil {
		return p, nil
	}
	return a.d.Files.Abs(p)
}

// startArgs turns a model and its effective params into a start request.
// Bool params set to "true" (or bare) become flags, "false" is omitted.
func (a *API) startArgs(m *models.Model, cat *params.Catalog, eff []models.Effective) (engine.StartRequest, error) {
	req := engine.StartRequest{Model: &engine.Model{ID: m.ID}}
	fileParam := map[string]string{models.RoleMMProj: "mmproj", models.RoleDraft: "model-draft"}
	fromFiles := map[string]bool{}
	for _, f := range m.Files {
		p, err := a.absModelPath(f.Path)
		if err != nil {
			return req, &models.ValidationError{Field: "files", Message: err.Error()}
		}
		switch {
		case f.Role == models.RoleModel && req.Model.Path == "":
			req.Model.Path = p
		case fileParam[f.Role] != "" && !fromFiles[fileParam[f.Role]]:
			key := fileParam[f.Role]
			fromFiles[key] = true
			req.Params = append(req.Params, recipe.Param{Key: key, Value: p})
		}
	}
	for _, e := range eff {
		if e.Key == "model" && req.Model.Path != "" || fromFiles[e.Key] {
			continue // the model's files win
		}
		isBool := false
		if cat != nil {
			if p, ok := cat.Lookup(e.Key); ok && p.Type == "bool" {
				isBool = true
			}
		}
		switch {
		case e.Value == "":
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Flag: true})
		case isBool && strings.EqualFold(e.Value, "true"):
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Flag: true})
		case isBool && strings.EqualFold(e.Value, "false"):
		default:
			req.Params = append(req.Params, recipe.Param{Key: e.Key, Value: e.Value})
		}
	}
	return req, nil
}

func (a *API) startModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Engines == nil {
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
	ctx := r.Context()
	m, cat, eff, err := a.resolve(ctx, r.PathValue("id"), in.Profile, in.Params)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	req, err := a.startArgs(m, cat, eff)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetOp(r, "models.start", m.ID)
	if a.d.Sched != nil {
		t, err := a.target(ctx, loadRequest{ModelID: m.ID})
		if err != nil {
			a.writeSchedErr(w, err)
			return
		}
		wait, force := readLoadOptions(r)
		a.load(w, r, t, force, wait, a.startFunc(m.InstallID, req))
		return
	}
	x, err := a.d.Engines.Start(ctx, m.InstallID, req)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, x)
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

func (a *API) exportINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	data, err := a.d.Models.ExportINI(r.Context(), r.PathValue("id"))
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
	res, err := a.d.Models.ImportINI(ctx, id, []byte(in.INI), canon(cat), in.Replace)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	httpx.SetSummary(r, "imported models.ini")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"created": nonNil(res.Created), "updated": nonNil(res.Updated), "warnings": nonNil(res.Warnings),
	})
}
