package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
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
	a.handle("GET /api/v2/installs/{id}/configs", "installs.configs", auth.InstallsRead, a.listInstallConfigs)
	a.handle("GET /api/v2/installs/{id}/configs/{idx}", "installs.config.read", auth.InstallsRead, a.readInstallConfig)
	a.handle("PUT /api/v2/installs/{id}/configs/{idx}", "installs.config.write", auth.InstallsManage, a.writeInstallConfig)
	a.handle("GET /api/v2/installs/{id}/params/custom", "installs.params_custom_get", auth.ModelsRead, a.getCustomParams)
	a.handle("PUT /api/v2/installs/{id}/params/custom", "installs.params_custom_set", auth.ModelsEdit, a.putCustomParams)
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
	if a.d.Facts != nil {
		facts := a.d.Facts.Get(r.Context()).Env()
		for i := range list {
			if list[i].Source == "builtin" {
				if rec, err := a.d.Catalog.Get(list[i].ID); err == nil {
					ok, reasons := rec.CheckCompatibility(facts)
					list[i].Compatible = &ok
					list[i].Unmet = reasons
					continue
				}
			}
			if len(list[i].Requires) > 0 {
				ok, reasons := recipe.CheckRequirements(list[i].Requires, facts, nil)
				list[i].Compatible = &ok
				list[i].Unmet = reasons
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
	if a.d.SetCustomParams != nil {
		note("its custom parameter schema", a.d.SetCustomParams(ctx, id, nil))
	}
	if a.d.Library != nil {
		note("its active preset", a.d.Library.ClearActiveINI(ctx, id))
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

// ---- config files ----------------------------------------------------------

const maxConfigBytes = 1 << 20

type configFileEntry struct {
	Index  int    `json:"index"`
	Label  string `json:"label"`
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Size   int64  `json:"size"`
}

func (a *API) installConfigFiles(ctx context.Context, id string) (*installer.Install, []recipe.ConfigFile, error) {
	in, err := a.d.Installer.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	rec, err := in.Recipe()
	if err != nil {
		return nil, nil, err
	}
	if in.RecipeSource == "builtin" && a.d.Catalog != nil && len(rec.ConfigFiles) == 0 {
		if cur, err := a.d.Catalog.Get(in.RecipeID); err == nil {
			return in, cur.ConfigFiles, nil
		}
	}
	return in, rec.ConfigFiles, nil
}

func resolveConfigPath(instDir, cfgPath string) (string, error) {
	if strings.TrimSpace(cfgPath) == "" || strings.ContainsRune(cfgPath, 0) {
		return "", fmt.Errorf("invalid config path %q", cfgPath)
	}
	base, err := filepath.Abs(instDir)
	if err != nil {
		return "", fmt.Errorf("invalid install directory %q: %w", instDir, err)
	}
	resolvedBase, err := resolveWithExistingAncestor(base)
	if err != nil {
		return "", fmt.Errorf("invalid install directory %q: %w", instDir, err)
	}
	var candidate string
	if filepath.IsAbs(cfgPath) {
		candidate = filepath.Clean(cfgPath)
	} else {
		norm := strings.ReplaceAll(cfgPath, "\\", "/")
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return "", fmt.Errorf("invalid config path %q", cfgPath)
			}
		}
		candidate = filepath.Join(base, filepath.FromSlash(norm))
	}
	resolvedTarget, err := resolveWithExistingAncestor(candidate)
	if err != nil {
		return "", fmt.Errorf("invalid config path %q", cfgPath)
	}
	rel, err := filepath.Rel(resolvedBase, resolvedTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("invalid config path %q", cfgPath)
	}
	return resolvedTarget, nil
}

func resolveWithExistingAncestor(p string) (string, error) {
	cur := filepath.Clean(p)
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", fmt.Errorf("dangling symlink %q", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func (a *API) selectInstallConfig(w http.ResponseWriter, r *http.Request) (*installer.Install, recipe.ConfigFile, string, bool) {
	in, files, err := a.installConfigFiles(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeEngineErr(w, err)
		return nil, recipe.ConfigFile{}, "", false
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "invalid config index")
		return nil, recipe.ConfigFile{}, "", false
	}
	if idx < 0 || idx >= len(files) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "config file not found")
		return nil, recipe.ConfigFile{}, "", false
	}
	resolved, err := resolveConfigPath(in.Dir, files[idx].Path)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, recipe.ConfigFile{}, "", false
	}
	return in, files[idx], resolved, true
}

func (a *API) listInstallConfigs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	in, files, err := a.installConfigFiles(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	out := make([]configFileEntry, 0, len(files))
	for i, cf := range files {
		entry := configFileEntry{Index: i, Label: cf.Label, Path: cf.Path}
		if resolved, err := resolveConfigPath(in.Dir, cf.Path); err == nil {
			if fi, err := os.Stat(resolved); err == nil && !fi.IsDir() {
				entry.Exists = true
				entry.Size = fi.Size()
			}
		}
		out = append(out, entry)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"configs": out})
}

func (a *API) readInstallConfig(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	_, cf, resolved, ok := a.selectInstallConfig(w, r)
	if !ok {
		return
	}
	f, err := os.Open(resolved)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpx.WriteError(w, http.StatusNotFound, "not_found", "config file does not exist")
			return
		}
		a.writeEngineErr(w, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if fi.IsDir() {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "config path is a directory")
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		a.writeEngineErr(w, err)
		return
	}
	if len(data) > maxConfigBytes {
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "config file exceeds 1 MiB")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"label":   cf.Label,
		"path":    cf.Path,
		"content": string(data),
	})
}

func (a *API) writeInstallConfig(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	in, cf, resolved, ok := a.selectInstallConfig(w, r)
	if !ok {
		return
	}
	var body struct {
		Content *string `json:"content"`
	}
	if httpx.DecodeJSON(w, r, &body, maxBody+maxBody) != nil {
		return
	}
	if body.Content == nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "content is required")
		return
	}
	if len(*body.Content) > maxConfigBytes {
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "config content exceeds 1 MiB")
		return
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(resolved); err == nil {
		if fi.IsDir() {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "config path is a directory")
			return
		}
		mode = fi.Mode().Perm()
	}
	if err := writeFileAtomic(resolved, []byte(*body.Content), mode); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	httpx.SetOp(r, "installs.config.write", in.ID)
	httpx.SetSummary(r, fmt.Sprintf("updated config %s on %s", cf.Path, in.ID))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "size": len(*body.Content)})
}

func writeFileAtomic(dst string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".llbox-cfg-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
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

// ---- custom parameter schema -----------------------------------------------

func (a *API) getCustomParams(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	id := r.PathValue("id")
	if _, err := a.d.Installer.Get(ctx, id); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	var overrides []params.CustomParam
	if a.d.CustomParams != nil {
		var err error
		overrides, err = a.d.CustomParams(ctx, id)
		if err != nil {
			a.internal(w, err)
			return
		}
	}
	if overrides == nil {
		overrides = []params.CustomParam{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"overrides": overrides})
}

var customParamKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (a *API) putCustomParams(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	ctx := r.Context()
	id := r.PathValue("id")
	if _, err := a.d.Installer.Get(ctx, id); err != nil {
		a.writeEngineErr(w, err)
		return
	}
	var in struct {
		Overrides []params.CustomParam `json:"overrides"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if in.Overrides == nil {
		in.Overrides = []params.CustomParam{}
	}
	seen := make(map[string]bool, len(in.Overrides))
	for i := range in.Overrides {
		o := &in.Overrides[i]
		o.Key = strings.TrimSpace(o.Key)
		if o.Key == "" {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "each override must have a non-empty key")
			return
		}
		if !customParamKeyRe.MatchString(o.Key) {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("invalid key %q: must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$", o.Key))
			return
		}
		if seen[o.Key] {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("duplicate key %q", o.Key))
			return
		}
		seen[o.Key] = true
		if o.Type != "" {
			switch o.Type {
			case params.TypeInt, params.TypeFloat, params.TypeBool, params.TypeString, params.TypePath, params.TypeChoice:
			default:
				httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("unknown type %q for key %q", o.Type, o.Key))
				return
			}
		}
		if o.Type == params.TypeChoice && len(o.Options) == 0 {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("choice key %q must have non-empty options", o.Key))
			return
		}
		if o.Min != nil && (math.IsNaN(*o.Min) || math.IsInf(*o.Min, 0)) {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("min for key %q must be finite", o.Key))
			return
		}
		if o.Max != nil && (math.IsNaN(*o.Max) || math.IsInf(*o.Max, 0)) {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("max for key %q must be finite", o.Key))
			return
		}
		if o.Min != nil && o.Max != nil && *o.Min > *o.Max {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", fmt.Sprintf("min (%v) must be <= max (%v) for key %q", *o.Min, *o.Max, o.Key))
			return
		}
	}
	if a.d.SetCustomParams == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "unsupported", "custom parameter overrides are not available on this node")
		return
	}
	if err := a.d.SetCustomParams(ctx, id, in.Overrides); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetOp(r, "installs.params_custom", id)
	httpx.SetSummary(r, "updated custom parameter schema for "+id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"overrides": in.Overrides})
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
