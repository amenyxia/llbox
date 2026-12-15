package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/library"
)

// libraryRoutes registers the shared library: the recipe book and the .ini
// files every member keeps a copy of. Reading follows what the files are for
// (recipes: installs.read, .ini: models.read); changing them needs the
// manage capability for each (installs.manage, models.edit). The routes
// answer "not found" on a worker, which has no library.
func (a *API) libraryRoutes() {
	if a.d.Library == nil {
		return
	}
	a.handle("GET /api/v2/library/recipes", "library.recipes.list", auth.InstallsRead, a.libGate(a.listLibRecipes))
	a.handle("GET /api/v2/library/recipes/{id}", "library.recipes.get", auth.InstallsRead, a.libGate(a.getLibRecipe))
	a.handle("POST /api/v2/library/recipes", "library.recipes.create", auth.InstallsManage, a.libGate(a.createLibRecipe))
	a.handle("PUT /api/v2/library/recipes/{id}", "library.recipes.put", auth.InstallsManage, a.libGate(a.putLibRecipe))
	a.handle("DELETE /api/v2/library/recipes/{id}", "library.recipes.delete", auth.InstallsManage, a.libGate(a.deleteLibRecipe))

	a.handle("GET /api/v2/library/ini", "library.ini.list", auth.ModelsRead, a.libGate(a.listLibINI))
	a.handle("GET /api/v2/library/ini/active", "library.ini.active", auth.ModelsRead, a.libGate(a.activeLibINIs))
	a.handle("GET /api/v2/library/ini/{name}", "library.ini.get", auth.ModelsRead, a.libGate(a.getLibINI))
	a.handle("POST /api/v2/library/ini", "library.ini.create", auth.ModelsEdit, a.libGate(a.createLibINI))
	a.handle("POST /api/v2/library/ini/deactivate", "library.ini.deactivate", auth.ModelsEdit, a.libGate(a.deactivateLibINI))
	a.handle("POST /api/v2/library/ini/{id}/activate", "library.ini.activate", auth.ModelsEdit, a.libGate(a.activateLibINI))
	a.handle("PUT /api/v2/library/ini/{name}", "library.ini.put", auth.ModelsEdit, a.libGate(a.putLibINI))
	a.handle("DELETE /api/v2/library/ini/{name}", "library.ini.delete", auth.ModelsEdit, a.libGate(a.deleteLibINI))
}

func (a *API) libraryOn() bool {
	return a.d.Library != nil && (a.d.LibraryOn == nil || a.d.LibraryOn())
}

func (a *API) libGate(h handlerFunc) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
		if !a.libraryOn() {
			httpx.WriteError(w, http.StatusNotFound, "not_found", "this computer is a worker: it has no shared library. Your other computers share one.")
			return
		}
		h(w, r, p)
	}
}

func (a *API) writeLibraryErr(w http.ResponseWriter, err error) {
	var inv *library.Invalid
	var con *library.Conflict
	switch {
	case errors.As(err, &inv):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", inv.Msg)
	case errors.As(err, &con):
		httpx.WriteError(w, http.StatusConflict, "conflict", con.Msg)
	case errors.Is(err, library.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		a.log.Error("internal error", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// maxLibBody leaves room for a 256 KB file written out as JSON.
const maxLibBody = 1 << 20

// ---- recipes -----------------------------------------------------------------

func (a *API) listLibRecipes(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	list, err := a.d.Library.Recipes(r.Context())
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"recipes": list})
}

func (a *API) getLibRecipe(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	rec, err := a.d.Library.Recipe(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rec)
}

type libRecipeInput struct {
	YAML   string `json:"yaml"`
	Source string `json:"source"` // written (the default), file or url
	Origin string `json:"origin"` // the web address, for url
}

func (a *API) putRecipe(w http.ResponseWriter, r *http.Request, p *auth.Principal, id string, create bool) {
	var in libRecipeInput
	if httpx.DecodeJSON(w, r, &in, maxLibBody) != nil {
		return
	}
	rec, err := a.d.Library.PutRecipe(r.Context(), id, in.YAML, in.Source, in.Origin, p.ActorName(), create)
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.SetOp(r, "library.recipes.put", rec.ID)
	httpx.SetSummary(r, "saved the recipe "+rec.ID+" in the shared library")
	code := http.StatusOK
	if create {
		code = http.StatusCreated
	}
	httpx.WriteJSON(w, code, rec)
}

// createLibRecipe adds a recipe under the id its YAML gives it.
func (a *API) createLibRecipe(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	a.putRecipe(w, r, p, "", true)
}

func (a *API) putLibRecipe(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	a.putRecipe(w, r, p, r.PathValue("id"), false)
}

func (a *API) deleteLibRecipe(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if err := a.d.Library.DeleteRecipe(r.Context(), r.PathValue("id")); err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.SetSummary(r, "removed the recipe "+r.PathValue("id")+" from the shared library")
	w.WriteHeader(http.StatusNoContent)
}

// ---- .ini files -----------------------------------------------------------------

func (a *API) selfNodeID() string {
	if a.d.Self == nil {
		return ""
	}
	if ids := a.d.Self(); len(ids) >= 2 {
		return ids[1]
	}
	return ""
}

func (a *API) listLibINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	all, err := a.d.Library.INIs(r.Context())
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	includeAll := truthy(r.URL.Query().Get("all"))
	selfID := a.selfNodeID()
	list := all
	if !includeAll && selfID != "" {
		list = make([]library.INI, 0, len(all))
		for _, f := range all {
			if f.NodeID == "" || f.NodeID == selfID {
				list = append(list, f)
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"files": list, "total": len(all)})
}

// getLibINI returns a file as JSON, or as a download with ?download=1.
func (a *API) getLibINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	f, err := a.d.Library.INI(r.Context(), r.PathValue("name"))
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	if truthy(r.URL.Query().Get("download")) {
		name := f.Name
		if !strings.HasSuffix(strings.ToLower(name), ".ini") {
			name += ".ini"
		}
		name = strings.Map(func(c rune) rune {
			if c == '"' || c == '\\' || c < ' ' {
				return '_'
			}
			return c
		}, name)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(f.Text))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, f)
}

type libINIInput struct {
	Name   string  `json:"name"` // create only
	Text   string  `json:"text"`
	Runner *string `json:"runner,omitempty"`  // omitted on PUT preserves existing runner
	NodeID *string `json:"node_id,omitempty"` // omitted on POST defaults to this node; omitted on PUT preserves existing node_id
}

func (a *API) putINI(w http.ResponseWriter, r *http.Request, p *auth.Principal, name string, create bool) {
	var in libINIInput
	if httpx.DecodeJSON(w, r, &in, maxLibBody) != nil {
		return
	}
	if create {
		name = in.Name
	}
	var curRunner, curNodeID string
	if !create && (in.Runner == nil || in.NodeID == nil) {
		var err error
		curRunner, curNodeID, err = a.d.Library.StoredINIMeta(r.Context(), name)
		if err != nil && !errors.Is(err, library.ErrNotFound) {
			a.writeLibraryErr(w, err)
			return
		}
	}
	runner := curRunner
	if in.Runner != nil {
		runner = *in.Runner
	}
	nodeID := curNodeID
	if in.NodeID != nil {
		nodeID = *in.NodeID
	} else if create {
		nodeID = a.selfNodeID()
	}
	f, err := a.d.Library.PutINIForNode(r.Context(), name, in.Text, runner, nodeID, p.ActorName(), create)
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.SetOp(r, "library.ini.put", f.Name)
	httpx.SetSummary(r, "saved "+f.Name+" in the shared library")
	code := http.StatusOK
	if create {
		code = http.StatusCreated
	}
	httpx.WriteJSON(w, code, f)
}

func (a *API) createLibINI(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	a.putINI(w, r, p, "", true)
}

func (a *API) putLibINI(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	a.putINI(w, r, p, r.PathValue("name"), false)
}

func (a *API) deleteLibINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if err := a.d.Library.DeleteINI(r.Context(), r.PathValue("name")); err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.SetSummary(r, "removed "+r.PathValue("name")+" from the shared library")
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) activeLibINIs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	active, err := a.d.Library.ActiveINIs(r.Context())
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"active": active})
}

func (a *API) activateLibINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Models == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "models store is not configured")
		return
	}
	var in struct {
		InstallID string `json:"install_id"`
		Replace   *bool  `json:"replace"`
	}
	if httpx.DecodeJSON(w, r, &in, maxLibBody) != nil {
		return
	}
	installID := strings.TrimSpace(in.InstallID)
	if installID == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "install_id is required")
		return
	}
	replace := true
	if in.Replace != nil {
		replace = *in.Replace
	}

	ctx := r.Context()
	if err := a.requireInstall(ctx, installID); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	id := r.PathValue("id")
	iniFile, err := a.d.Library.INI(ctx, id)
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	cat, err := a.catalogFor(ctx, installID)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	res, err := a.d.Models.ImportINI(ctx, installID, []byte(iniFile.Text), canon(cat), replace, a.iniPaths(cat))
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if err := a.d.Library.SetActiveINI(ctx, installID, id); err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	if a.d.Events != nil {
		a.d.Events.Publish("models.changed", map[string]any{
			"install_id": installID,
			"active_ini": id,
		})
	}
	httpx.SetOp(r, "library.ini.activate", id)
	httpx.SetSummary(r, "activated preset "+id+" on "+installID)

	needs := []string{}
	if a.d.Loader != nil {
		for _, mid := range append(append([]string{}, res.Created...), res.Updated...) {
			if m, err := a.d.Models.Get(ctx, mid); err == nil && len(a.d.Loader.Missing(m)) > 0 {
				needs = append(needs, mid)
			}
		}
	}
	report := map[string]any{
		"created":        nonNil(res.Created),
		"updated":        nonNil(res.Updated),
		"warnings":       nonNil(res.Warnings),
		"needs_download": needs,
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"active":     id,
		"install_id": installID,
		"report":     report,
	})
}

func (a *API) deactivateLibINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		InstallID string `json:"install_id"`
	}
	if httpx.DecodeJSON(w, r, &in, maxLibBody) != nil {
		return
	}
	installID := strings.TrimSpace(in.InstallID)
	if installID == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "install_id is required")
		return
	}
	if err := a.d.Library.ClearActiveINI(r.Context(), installID); err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	if a.d.Events != nil {
		a.d.Events.Publish("models.changed", map[string]any{
			"install_id": installID,
			"active_ini": "",
		})
	}
	httpx.SetOp(r, "library.ini.deactivate", installID)
	httpx.SetSummary(r, "deactivated preset on "+installID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"install_id": installID,
		"active":     "",
	})
}
