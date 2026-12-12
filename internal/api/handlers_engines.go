package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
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
	a.handle("GET /api/v2/installs/{id}/update-plan", "installs.update_plan", auth.InstallsRead, a.updatePlan)
	a.handle("POST /api/v2/installs/{id}/update", "installs.update", auth.InstallsManage, a.updateInstall)
	a.handle("GET /api/v2/installs/{id}/removal", "installs.removal", auth.InstallsRead, a.removalPlan)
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
	case errors.Is(err, loader.ErrNoEngine):
		httpx.WriteError(w, http.StatusConflict, "no_engine", err.Error())
	case errors.Is(err, installer.ErrRecipeChanged):
		httpx.WriteError(w, http.StatusConflict, "recipe_changed", err.Error())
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
		ID       string `json:"id"`
		Confirm  bool   `json:"confirm"`
		Reviewed string `json:"reviewed_hash"` // recipe_hash of the preview that was looked at
	}
	if httpx.DecodeJSON(w, r, &in, maxBody+maxBody) != nil {
		return
	}
	ref, err := a.resolveRef(r.Context(), in.recipeRefInput)
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	ref.Reviewed = in.Reviewed
	inst, task, err := a.d.Installer.Start(r.Context(), ref, in.Inputs, in.ID, in.Confirm)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.SetOp(r, "installs.create", inst.ID)
	httpx.SetSummary(r, "installing "+inst.RecipeID+" as "+inst.ID)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"install": inst, "task": task})
}

// newerRecipe fetches the newer recipe an install can be updated to: the
// edited copy in the shared library (to "library") or the current one in the
// remote catalog it came from (to "catalog").
func (a *API) newerRecipe(ctx context.Context, id, to string) (src []byte, sha string, err error) {
	inst, err := a.d.Installer.Get(ctx, id)
	if err != nil {
		return nil, "", err
	}
	switch to {
	case "library":
		if inst.Lock.Library == "" || !a.libraryOn() {
			return nil, "", badRequest("this wasn't installed from a recipe in the shared library")
		}
		rec, err := a.d.Library.Recipe(ctx, inst.Lock.Library)
		if err != nil {
			return nil, "", err
		}
		return []byte(rec.YAML), "", nil
	case "catalog":
		if inst.Lock.Catalog == "" {
			return nil, "", badRequest("this wasn't installed from a catalog")
		}
		rr, err := a.resolveRemote(ctx, inst.Lock.Catalog, inst.RecipeID)
		if err != nil {
			return nil, "", err
		}
		return rr.YAML, rr.SHA256, nil
	}
	return nil, "", badRequest("update to library or catalog")
}

// writeNewerErr maps newerRecipe's errors.
func (a *API) writeNewerErr(w http.ResponseWriter, err error) {
	var bad badRequest
	switch {
	case errors.As(err, &bad):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, library.ErrNotFound):
		a.writeLibraryErr(w, err)
	case errors.Is(err, catalog.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "that catalog no longer lists this recipe")
	default:
		var fe *fetchError
		if errors.As(err, &fe) {
			a.writeShareErr(w, err)
			return
		}
		a.writeEngineErr(w, err)
	}
}

// updatePlan shows what updating to the library's or catalog's newer recipe
// would change, before anyone confirms.
func (a *API) updatePlan(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	id := r.PathValue("id")
	to := r.URL.Query().Get("to")
	src, _, err := a.newerRecipe(ctx, id, to)
	if err != nil {
		a.writeNewerErr(w, err)
		return
	}
	plan, err := a.d.Installer.PreviewUpdateTo(ctx, id, src)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if plan.Changes == nil {
		plan.Changes = []string{}
	}
	httpx.WriteJSON(w, http.StatusOK, plan)
}

func (a *API) updateInstall(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if a.d.Engines != nil && a.d.Engines.Running(r.PathValue("id")) {
		httpx.WriteError(w, http.StatusConflict, "running", "stop the running instance before updating")
		return
	}
	// {"to_library": true} updates to the edited recipe in the shared library
	// that this install was made from, and {"to_catalog": true} to the newer
	// recipe of the catalog it came from, not just re-runs its own copy.
	var in struct {
		ToLibrary bool `json:"to_library"`
		ToCatalog bool `json:"to_catalog"`
		// Reviewed is recipe_hash of the update plan that was looked at.
		Reviewed string `json:"reviewed_hash"`
	}
	if r.ContentLength != 0 {
		if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
			return
		}
	}
	if in.ToLibrary && in.ToCatalog {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "choose one: the library's recipe or the catalog's")
		return
	}
	var (
		src []byte
		sha string
		err error
	)
	switch {
	case in.ToLibrary:
		src, sha, err = a.newerRecipe(r.Context(), r.PathValue("id"), "library")
	case in.ToCatalog:
		src, sha, err = a.newerRecipe(r.Context(), r.PathValue("id"), "catalog")
	}
	if err != nil {
		a.writeNewerErr(w, err)
		return
	}
	if sum := sha256.Sum256(src); src != nil && in.Reviewed != "" && in.Reviewed != hex.EncodeToString(sum[:]) {
		a.writeEngineErr(w, installer.ErrRecipeChanged)
		return
	}
	var task *tasks.Task
	if in.ToCatalog {
		task, err = a.d.Installer.UpdateToCatalog(r.Context(), r.PathValue("id"), src, sha)
	} else {
		task, err = a.d.Installer.UpdateTo(r.Context(), r.PathValue("id"), src)
	}
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

// liveInstances lists an install's instances that are up or on their way.
func (a *API) liveInstances(installID string) []engine.Instance {
	var out []engine.Instance
	if a.d.Engines == nil {
		return nil
	}
	for _, x := range a.d.Engines.List() {
		if x.InstallID == installID && (x.State == engine.StateStarting || x.State == engine.StateReady || x.State == engine.StateStopping) {
			out = append(out, x)
		}
	}
	return out
}

// removalSizeBudget bounds how long the removal preview spends adding up the
// folder's size.
const removalSizeBudget = 2 * time.Second

// folderSize adds up the files under dir until the budget runs out; known is
// false when it stopped early (the size is then at least this much).
func folderSize(dir string, budget time.Duration) (bytes int64, known bool) {
	deadline := time.Now().Add(budget)
	known = true
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if time.Now().After(deadline) {
			known = false
			return filepath.SkipAll
		}
		if !d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			if fi, err := d.Info(); err == nil {
				bytes += fi.Size()
			}
		}
		return nil
	})
	return bytes, known
}

// removalPlan says exactly what removing an install takes with it, for the
// confirm dialog.
func (a *API) removalPlan(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	in, err := a.d.Installer.Get(ctx, r.PathValue("id"))
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	type model struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	plan := struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Dir       string   `json:"dir"`
		SizeBytes int64    `json:"size_bytes"`
		SizeExact bool     `json:"size_exact"`
		Busy      bool     `json:"busy"` // being installed or updated: cancel that first
		Running   []string `json:"running"`
		Models    []model  `json:"models"`
	}{ID: in.ID, Name: in.Name, Dir: in.Dir, Running: []string{}, Models: []model{}}
	plan.Busy = in.Status == installer.StatusInstalling || in.Status == installer.StatusUpdating
	plan.SizeBytes, plan.SizeExact = folderSize(in.Dir, removalSizeBudget)
	for _, x := range a.liveInstances(in.ID) {
		name := x.ID
		if x.Model != nil {
			name = x.Model.ID
		}
		plan.Running = append(plan.Running, name)
	}
	if a.d.Models != nil {
		ms, err := a.d.Models.List(ctx, in.ID)
		if err != nil {
			a.writeModelsErr(w, err)
			return
		}
		for _, m := range ms {
			plan.Models = append(plan.Models, model{ID: m.ID, Name: m.Name})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, plan)
}

// deleteInstall removes an install and what hangs off it. A running instance
// is stopped first (the confirm dialog says so); an install still being
// built or updated is refused, since that build has to be cancelled. Models
// that use the engine need an answer: ?models=delete removes them with it,
// ?models=keep leaves them (they then say they need an engine).
func (a *API) deleteInstall(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	id := r.PathValue("id")
	in, err := a.d.Installer.Get(ctx, id)
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if in.Status == installer.StatusInstalling || in.Status == installer.StatusUpdating {
		httpx.WriteError(w, http.StatusConflict, "busy", "It's still being installed or updated. Cancel that under Activity first, then remove it.")
		return
	}
	var users []models.Model
	if a.d.Models != nil {
		if users, err = a.d.Models.List(ctx, id); err != nil {
			a.writeModelsErr(w, err)
			return
		}
	}
	choice := r.URL.Query().Get("models")
	if choice != "" && choice != "delete" && choice != "keep" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "models must be delete or keep")
		return
	}
	if len(users) > 0 && choice == "" {
		httpx.WriteError(w, http.StatusConflict, "models_use_it", fmt.Sprintf("%d model%s use this engine. Say whether to delete %s with it, or keep %s (they'll show as needing an engine).",
			len(users), plural(len(users), "", "s"), plural(len(users), "it", "them"), plural(len(users), "it", "them")))
		return
	}
	stopped := 0
	for _, x := range a.liveInstances(id) {
		if err := a.d.Engines.Stop(ctx, x.ID); err != nil && !errors.Is(err, engine.ErrNotFound) {
			a.writeEngineErr(w, err)
			return
		}
		stopped++
	}
	if err := a.d.Installer.Remove(ctx, id); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	// The install is gone; clear what belonged to it. Failures here leave
	// harmless leftovers, so they're logged and reported rather than undone.
	var leftovers []string
	note := func(what string, err error) {
		if err != nil {
			a.log.Error("removing an install: cleanup failed", "install", id, "what", what, "err", err)
			leftovers = append(leftovers, what)
		}
	}
	deleted := 0
	if a.d.Models != nil {
		n, err := a.d.Models.RemoveInstall(ctx, id, choice == "delete")
		note("its models", err)
		deleted = n
	}
	if a.d.Panels != nil {
		note("its panel layout", a.d.Panels.DeleteInstall(ctx, id))
	}
	if a.d.SetApproval != nil {
		note("its permission to use sudo", a.d.SetApproval(ctx, id, false))
	}
	if a.d.Tasks != nil {
		_, err := a.d.Tasks.DeleteFinished(ctx, id, "install", "update", "action")
		note("its install history", err)
	}
	if a.d.Engines != nil {
		a.d.Engines.Forget(id)
	}
	if a.d.Gateway != nil {
		a.d.Gateway.Invalidate()
	}
	summary := "removed install " + id
	if stopped > 0 {
		summary += ", stopping it first"
	}
	if deleted > 0 {
		summary += fmt.Sprintf(", and %d model%s", deleted, plural(deleted, "", "s"))
	}
	httpx.SetSummary(r, summary)
	if len(leftovers) > 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"removed": true, "leftovers": leftovers})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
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
	for _, s := range []string{"/logs", "/stop", "/free", "/evict", "/restart"} {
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
	case "restart":
		var x *engine.Instance
		x, err = a.d.Engines.Restart(r.Context(), id)
		httpx.SetOp(r, "instances.restart", id)
		if err != nil {
			a.writeEngineErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, x)
		return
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
