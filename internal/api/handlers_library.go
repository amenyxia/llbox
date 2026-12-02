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
	a.handle("GET /api/v2/library/ini/{name}", "library.ini.get", auth.ModelsRead, a.libGate(a.getLibINI))
	a.handle("POST /api/v2/library/ini", "library.ini.create", auth.ModelsEdit, a.libGate(a.createLibINI))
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

func (a *API) listLibINI(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	list, err := a.d.Library.INIs(r.Context())
	if err != nil {
		a.writeLibraryErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"files": list})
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
	Name string `json:"name"` // create only
	Text string `json:"text"`
}

func (a *API) putINI(w http.ResponseWriter, r *http.Request, p *auth.Principal, name string, create bool) {
	var in libINIInput
	if httpx.DecodeJSON(w, r, &in, maxLibBody) != nil {
		return
	}
	if create {
		name = in.Name
	}
	f, err := a.d.Library.PutINI(r.Context(), name, in.Text, p.ActorName(), create)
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
