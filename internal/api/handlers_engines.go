package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/tasks"
)

// engineRoutes registers hardware, recipe, install, instance and task routes.
func (a *API) engineRoutes() {
	if a.d.Installer == nil {
		return
	}
	a.handle("GET /api/v2/system/hardware", "system.hardware", auth.SystemRead, a.hardware)
	a.handle("POST /api/v2/system/hardware/refresh", "system.hardware_refresh", auth.SystemRead, a.hardwareRefresh)

	a.handle("GET /api/v2/recipes", "recipes.list", auth.InstallsRead, a.listRecipes)
	a.handle("GET /api/v2/recipes/{id}", "recipes.get", auth.InstallsRead, a.getRecipe)
	a.handle("POST /api/v2/recipes/preview", "recipes.preview", auth.InstallsRead, a.previewRecipe)

	a.handle("GET /api/v2/installs", "installs.list", auth.InstallsRead, a.listInstalls)
	a.handle("GET /api/v2/installs/{id}", "installs.get", auth.InstallsRead, a.getInstall)
	a.handle("POST /api/v2/installs", "installs.create", auth.InstallsManage, a.createInstall)
	a.handle("POST /api/v2/installs/{id}/update", "installs.update", auth.InstallsManage, a.updateInstall)
	a.handle("DELETE /api/v2/installs/{id}", "installs.delete", auth.InstallsManage, a.deleteInstall)
	a.handle("POST /api/v2/installs/{id}/start", "instances.start", auth.ModelsLoad, a.startInstance)

	a.handle("GET /api/v2/instances", "instances.list", auth.ModelsRead, a.listInstances)
	a.handle("GET /api/v2/instances/{id...}", "instances.get", auth.ModelsRead, a.getInstanceOrLogs)
	a.handle("POST /api/v2/instances/{id...}", "instances.control", auth.ModelsLoad, a.controlInstance)

	a.handle("GET /api/v2/tasks", "tasks.list", auth.InstallsRead, a.listTasks)
	a.handle("GET /api/v2/tasks/{id}", "tasks.get", auth.InstallsRead, a.getTask)
	a.handle("GET /api/v2/tasks/{id}/logs", "tasks.logs", auth.InstallsRead, a.taskLogs)
	a.handle("POST /api/v2/tasks/{id}/cancel", "tasks.cancel", auth.InstallsManage, a.cancelTask)
}

// writeEngineErr maps installer/engine/recipe/task errors to HTTP.
func (a *API) writeEngineErr(w http.ResponseWriter, err error) {
	var pe *recipe.ParseError
	switch {
	case errors.As(err, &pe):
		// Recipe syntax and input-validation errors carry user-facing messages.
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, installer.ErrNotFound), errors.Is(err, catalog.ErrNotFound),
		errors.Is(err, engine.ErrNotFound), errors.Is(err, tasks.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, installer.ErrExists), errors.Is(err, installer.ErrBusy),
		errors.Is(err, engine.ErrRunning), errors.Is(err, tasks.ErrNotRunning):
		httpx.WriteError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, installer.ErrNeedsConfirm):
		httpx.WriteError(w, http.StatusPreconditionRequired, "needs_confirm", err.Error())
	case errors.Is(err, installer.ErrUnmet):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "requirements_unmet", err.Error())
	case errors.Is(err, engine.ErrNotReady), errors.Is(err, engine.ErrBadRequest), errors.Is(err, engine.ErrNoFree):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
	default:
		a.log.Error("internal error", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// ---- hardware ------------------------------------------------------------

func (a *API) hardware(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.d.Facts.Get(r.Context()))
}

func (a *API) hardwareRefresh(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.d.Facts.Refresh(r.Context()))
}

// ---- recipes -------------------------------------------------------------

func (a *API) listRecipes(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	list := a.d.Catalog.List()
	if a.d.Remote != nil {
		list = append(list, a.d.Remote.Entries(r.Context())...)
	}
	if a.libraryOn() {
		if book, err := a.d.Library.Recipes(r.Context()); err == nil {
			for _, b := range book {
				list = append(list, catalog.Entry{ID: b.ID, Name: b.Name, Version: b.Version, Kind: b.Kind,
					Description: b.Description, Homepage: b.Homepage, Source: "library"})
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"recipes": list})
}

func (a *API) getRecipe(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if cu := r.URL.Query().Get("catalog"); cu != "" {
		rr, err := a.resolveRemote(r.Context(), cu, r.PathValue("id"))
		if err != nil {
			a.writeShareErr(w, err)
			return
		}
		rec := rr.Recipe
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"id": rec.ID, "name": rec.Name, "version": rec.Version, "kind": rec.Kind,
			"description": rec.Description, "homepage": rec.Homepage, "yaml": string(rr.YAML),
			"source": rr.Entry.Source, "catalog_url": cu, "recipe_url": rr.Entry.RecipeURL, "sha256": rr.SHA256,
		})
		return
	}
	rec, err := a.d.Catalog.Get(r.PathValue("id"))
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"id": rec.ID, "name": rec.Name, "version": rec.Version, "kind": rec.Kind,
		"description": rec.Description, "homepage": rec.Homepage, "yaml": string(rec.Raw),
	})
}

type recipeRefInput struct {
	RecipeID string         `json:"recipe_id"`
	Source   string         `json:"source"`  // YAML of an imported recipe
	Catalog  string         `json:"catalog"` // with recipe_id: install it from this remote catalog
	Library  string         `json:"library"` // a recipe in the shared library (its id)
	Inputs   map[string]any `json:"inputs"`
}

func (in recipeRefInput) ref() installer.Ref {
	return installer.Ref{RecipeID: in.RecipeID, Source: []byte(in.Source)}
}

func (a *API) previewRecipe(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in recipeRefInput
	if httpx.DecodeJSON(w, r, &in, maxBody+maxBody) != nil {
		return
	}
	ref, err := a.resolveRef(r.Context(), in)
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	p, err := a.d.Installer.PreviewInstall(r.Context(), ref, in.Inputs)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

// ---- installs ------------------------------------------------------------

func (a *API) listInstalls(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	list, err := a.d.Installer.List(r.Context())
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if list == nil {
		list = []installer.Install{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"installs": a.withUpdates(list)})
}

func (a *API) getInstall(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	in, err := a.d.Installer.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a.withUpdate(*in))
}

func (a *API) createInstall(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		recipeRefInput
		ID      string `json:"id"`
		Confirm bool   `json:"confirm"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody+maxBody) != nil {
		return
	}
	ref, err := a.resolveRef(r.Context(), in.recipeRefInput)
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	inst, task, err := a.d.Installer.Start(r.Context(), ref, in.Inputs, in.ID, in.Confirm)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.SetOp(r, "installs.create", inst.ID)
	httpx.SetSummary(r, "installing "+inst.RecipeID+" as "+inst.ID)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"install": inst, "task": task})
}

func (a *API) updateInstall(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Engines.Running(r.PathValue("id")) {
		httpx.WriteError(w, http.StatusConflict, "running", "stop the running instance before updating")
		return
	}
	// {"to_library": true} updates to the edited recipe in the shared library
	// that this install was made from, not just re-runs its own copy.
	var in struct {
		ToLibrary bool `json:"to_library"`
	}
	if r.ContentLength != 0 {
		if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
			return
		}
	}
	var src []byte
	if in.ToLibrary {
		inst, err := a.d.Installer.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			a.writeEngineErr(w, err)
			return
		}
		if inst.Lock.Library == "" || !a.libraryOn() {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "this wasn't installed from a recipe in the shared library")
			return
		}
		rec, err := a.d.Library.Recipe(r.Context(), inst.Lock.Library)
		if err != nil {
			a.writeLibraryErr(w, err)
			return
		}
		src = []byte(rec.YAML)
	}
	task, err := a.d.Installer.UpdateTo(r.Context(), r.PathValue("id"), src)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

func (a *API) deleteInstall(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Engines.Running(r.PathValue("id")) {
		httpx.WriteError(w, http.StatusConflict, "running", "stop the running instance before removing")
		return
	}
	if err := a.d.Installer.Remove(r.Context(), r.PathValue("id")); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.SetSummary(r, "removed install "+r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// ---- instances -------------------------------------------------------------

func (a *API) startInstance(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Model  *engine.Model `json:"model"`
		Params []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"params"`
	}
	if r.ContentLength != 0 {
		if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
			return
		}
	}
	req := engine.StartRequest{Model: in.Model}
	for _, p := range in.Params {
		if p.Key == "" {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "params: key is required")
			return
		}
		req.Params = append(req.Params, recipe.Param{Key: p.Key, Value: p.Value})
	}
	if a.d.Loader != nil {
		wait, force := readLoadOptions(r)
		job, err := a.d.Loader.PrepareInstall(r.Context(), r.PathValue("id"), req, force)
		if err != nil {
			a.writeEngineErr(w, err)
			return
		}
		httpx.SetOp(r, "instances.start", job.ID())
		a.load(w, r, job, wait)
		return
	}
	x, err := a.d.Engines.Start(r.Context(), r.PathValue("id"), req)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.SetOp(r, "instances.start", x.ID)
	httpx.WriteJSON(w, http.StatusAccepted, x)
}

func (a *API) listInstances(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"instances": a.d.Engines.List()})
}

// Instance ids may contain "/" (install/model), so the id route is a
// wildcard and the last segment can select a sub-resource.
func splitInstancePath(p string) (id, sub string) {
	for _, s := range []string{"/logs", "/stop", "/free", "/evict"} {
		if len(p) > len(s) && p[len(p)-len(s):] == s {
			return p[:len(p)-len(s)], s[1:]
		}
	}
	return p, ""
}

func (a *API) getInstanceOrLogs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	id, sub := splitInstancePath(r.PathValue("id"))
	switch sub {
	case "":
		x, err := a.d.Engines.Get(id)
		if err != nil {
			a.writeEngineErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, x)
	case "logs":
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 || n > 1000 {
			n = 200
		}
		lines, err := a.d.Engines.Logs(id, n)
		if err != nil {
			a.writeEngineErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"lines": nonNil(lines)})
	default:
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
	}
}

func (a *API) controlInstance(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	id, sub := splitInstancePath(r.PathValue("id"))
	var err error
	switch sub {
	case "stop":
		err = a.d.Engines.Stop(r.Context(), id)
	case "free":
		err = a.d.Engines.Free(r.Context(), id)
	case "evict":
		err = a.d.Engines.Evict(r.Context(), id, r.URL.Query().Get("mode"))
	default:
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	httpx.SetOp(r, "instances."+sub, id)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- tasks -----------------------------------------------------------------

func (a *API) listTasks(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, err := a.d.Tasks.List(r.Context(), tasks.Filter{Target: q.Get("target"), Kind: q.Get("kind"), Status: q.Get("status"), Limit: limit})
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if list == nil {
		list = []tasks.Task{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tasks": list})
}

func (a *API) getTask(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	t, err := a.d.Tasks.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (a *API) taskLogs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	from, _ := strconv.Atoi(r.URL.Query().Get("from"))
	lines, next, err := a.d.Tasks.Logs(r.PathValue("id"), from)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"lines": nonNil(lines), "next": next})
}

func (a *API) cancelTask(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if err := a.d.Tasks.Cancel(r.PathValue("id")); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var _ = json.Marshal
