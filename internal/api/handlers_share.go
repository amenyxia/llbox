package api

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/share"
)

// shareRoutes registers exports, imports, share links and catalogs.
func (a *API) shareRoutes() {
	if a.d.Installer != nil {
		a.handle("GET /api/v2/installs/{id}/bundle", "installs.bundle", auth.InstallsRead, a.exportInstall)
		a.handle("POST /api/v2/import/resolve", "import.resolve", auth.InstallsRead, a.importResolve)
		if a.d.Models != nil {
			a.handle("POST /api/v2/import/models", "import.models", auth.ModelsEdit, a.importModels)
		}
	}
	if a.d.Models != nil {
		a.handle("GET /api/v2/models/{id}/bundle", "models.bundle", auth.ModelsRead, a.exportModel)
	}
	if a.d.Shares != nil {
		a.handle("POST /api/v2/shares", "shares.create", auth.SharesCreate, a.createShare)
		a.handle("GET /api/v2/shares", "shares.list", auth.SharesCreate, a.listShares)
		a.handle("DELETE /api/v2/shares/{id}", "shares.revoke", auth.SharesCreate, a.revokeShare)
		a.shareLimit = httpx.NewIPRateLimiter(1, 30)
		a.public("GET /s/{token}", "shares.fetch", a.serveShare)
	}
	if a.d.Remote != nil {
		a.handle("GET /api/v2/catalogs", "catalogs.list", auth.InstallsRead, a.listCatalogs)
		a.handle("PUT /api/v2/catalogs", "catalogs.put", auth.SettingsManage, a.putCatalogs)
		a.handle("POST /api/v2/catalogs/refresh", "catalogs.refresh", auth.SettingsManage, a.refreshCatalogs)
	}
}

// fetchError marks a failure to download something from a remote host.
type fetchError struct{ err error }

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

// writeShareErr maps sharing-related errors, falling back to the engine mapping.
func (a *API) writeShareErr(w http.ResponseWriter, err error) {
	var fe *fetchError
	var ve *share.Invalid
	switch {
	case errors.As(err, &ve):
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.As(err, &fe):
		httpx.WriteError(w, http.StatusBadGateway, "fetch_failed", err.Error())
	case errors.Is(err, share.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, share.ErrForbidden):
		httpx.WriteError(w, http.StatusForbidden, "forbidden", err.Error())
	default:
		a.writeModelsErr(w, err)
	}
}

// ---- recipe references (catalog) ---------------------------------------------

// resolveRef turns request input into an installer reference, fetching the
// recipe from a remote catalog when asked.
func (a *API) resolveRef(ctx context.Context, in recipeRefInput) (installer.Ref, error) {
	if in.Library != "" {
		if in.Catalog != "" || in.Source != "" || in.RecipeID != "" {
			return installer.Ref{}, &share.Invalid{Msg: "give either a shared-library recipe, a catalog recipe or recipe source, not several"}
		}
		if !a.libraryOn() {
			return installer.Ref{}, catalog.ErrNotFound
		}
		rec, err := a.d.Library.Recipe(ctx, in.Library)
		if err != nil {
			if errors.Is(err, library.ErrNotFound) {
				return installer.Ref{}, catalog.ErrNotFound
			}
			return installer.Ref{}, err
		}
		return installer.Ref{Source: []byte(rec.YAML), Library: rec.ID}, nil
	}
	if in.Catalog == "" {
		return in.ref(), nil
	}
	if in.Source != "" {
		return installer.Ref{}, &share.Invalid{Msg: "give either a catalog recipe or recipe source, not both"}
	}
	if in.RecipeID == "" {
		return installer.Ref{}, &share.Invalid{Msg: "recipe_id is required with catalog"}
	}
	rr, err := a.resolveRemote(ctx, in.Catalog, in.RecipeID)
	if err != nil {
		return installer.Ref{}, err
	}
	return installer.Ref{Source: rr.YAML, Catalog: in.Catalog, CatalogSHA256: rr.SHA256}, nil
}

// resolveRemote fetches a recipe from a configured catalog; download
// failures come back as *fetchError.
func (a *API) resolveRemote(ctx context.Context, catalogURL, id string) (*catalog.RemoteRecipe, error) {
	if a.d.Remote == nil {
		return nil, catalog.ErrNotFound
	}
	rr, err := a.d.Remote.Fetch(ctx, catalogURL, id)
	if err != nil {
		var pe *recipe.ParseError
		if errors.Is(err, catalog.ErrNotFound) || errors.As(err, &pe) {
			return nil, err
		}
		return nil, &fetchError{err}
	}
	return rr, nil
}

// ---- exports -------------------------------------------------------------------

func truthy(s string) bool { return s == "1" || s == "true" || s == "yes" }

// bundleResponse sanitizes b and renders it in every form.
func bundleResponse(b *share.Bundle, wantCode bool) (map[string]any, error) {
	notes := share.Sanitize(b)
	if err := b.Validate(); err != nil {
		return nil, &share.Invalid{Msg: err.Error()}
	}
	y, err := b.YAML()
	if err != nil {
		return nil, err
	}
	out := map[string]any{"bundle": b, "yaml": string(y), "notes": nonNil(notes)}
	if wantCode {
		code, err := share.Encode(b)
		if err != nil {
			return nil, &share.Invalid{Msg: err.Error()}
		}
		out["code"] = code
	}
	return out, nil
}

// profileLayers returns every stored profile layer.
func (a *API) profileLayers(ctx context.Context) (map[string]map[string]string, error) {
	names, err := a.d.Models.Profiles(ctx)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	out := map[string]map[string]string{}
	for _, n := range names {
		p, err := a.d.Models.GetLayer(ctx, models.ProfileScope(n))
		if err != nil {
			return nil, err
		}
		if len(p) > 0 {
			out[n] = p
		}
	}
	return out, nil
}

// installBundle snapshots an install's recipe (and optionally its models).
func (a *API) installBundle(ctx context.Context, p *auth.Principal, installID string, withModels bool) (*share.Bundle, string, error) {
	in, err := a.d.Installer.Get(ctx, installID)
	if err != nil {
		return nil, "", err
	}
	rec, err := in.Recipe()
	if err != nil {
		return nil, "", err
	}
	b := &share.Bundle{Version: 1, Kind: share.KindRecipe, Recipe: string(rec.Raw)}
	if withModels && a.d.Models != nil {
		if !p.Can(auth.ModelsRead) {
			return nil, "", &share.Invalid{Msg: "including models needs the models.read capability"}
		}
		list, err := a.d.Models.List(ctx, installID)
		if err != nil {
			return nil, "", err
		}
		if len(list) > 0 {
			b.Kind = share.KindBundle
			b.Models = share.FromModels(list)
			if b.Profiles, err = a.profileLayers(ctx); err != nil {
				return nil, "", err
			}
		}
	}
	title := rec.Name
	if title == "" {
		title = in.ID
	}
	return b, title, nil
}

func (a *API) modelBundle(ctx context.Context, id string) (*share.Bundle, string, error) {
	m, err := a.d.Models.Get(ctx, id)
	if err != nil {
		return nil, "", err
	}
	b := &share.Bundle{Version: 1, Kind: share.KindModel, Models: share.FromModels([]models.Model{*m})}
	if b.Profiles, err = a.profileLayers(ctx); err != nil {
		return nil, "", err
	}
	title := m.Name
	if title == "" {
		title = m.ID
	}
	return b, title, nil
}

func (a *API) exportInstall(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	q := r.URL.Query()
	b, _, err := a.installBundle(r.Context(), p, r.PathValue("id"), truthy(q.Get("models")))
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	out, err := bundleResponse(b, truthy(q.Get("code")))
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (a *API) exportModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	b, _, err := a.modelBundle(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	out, err := bundleResponse(b, truthy(r.URL.Query().Get("code")))
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// ---- import ----------------------------------------------------------------------

// githubRaw rewrites github.com/<o>/<r>/blob/<ref>/<path> to the raw host.
func githubRaw(u *url.URL) *url.URL {
	if u.Host != "github.com" {
		return u
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 5)
	if len(parts) == 5 && parts[2] == "blob" {
		return &url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + parts[0] + "/" + parts[1] + "/" + parts[3] + "/" + parts[4]}
	}
	return u
}

// loadInput turns an import input (code, YAML, URL, share link) into a bundle.
func (a *API) loadInput(ctx context.Context, input string) (*share.Bundle, string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, "", &share.Invalid{Msg: "input is required"}
	}
	if len(input) > share.MaxInput {
		return nil, "", &share.Invalid{Msg: "input is too large"}
	}
	if a.d.Fetcher != nil && !strings.ContainsAny(input, "\r\n \t") &&
		(strings.HasPrefix(input, "https://") || strings.HasPrefix(input, "http://")) {
		u, err := a.d.Fetcher.Validate(input)
		if err != nil {
			return nil, "", &share.Invalid{Msg: err.Error()}
		}
		u = githubRaw(u)
		if strings.HasPrefix(u.Path, "/s/") && u.Query().Get("raw") == "" {
			q := u.Query()
			q.Set("raw", "1")
			u.RawQuery = q.Encode()
		}
		res, err := a.d.Fetcher.Get(ctx, u.String(), http.Header{"Accept": {"application/json, application/yaml, text/plain, */*"}})
		if err != nil {
			return nil, "", &fetchError{err}
		}
		b, err := share.Parse(string(res.Body))
		if err != nil {
			return nil, "", &share.Invalid{Msg: "that URL does not hold a recipe or bundle: " + err.Error()}
		}
		return b, input, nil
	}
	b, err := share.Parse(input)
	if err != nil {
		return nil, "", &share.Invalid{Msg: err.Error()}
	}
	return b, "", nil
}

func (a *API) importResolve(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Input string `json:"input"`
	}
	if httpx.DecodeJSON(w, r, &in, share.MaxInput+4096) != nil {
		return
	}
	ctx := r.Context()
	b, origin, err := a.loadInput(ctx, in.Input)
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	// Imported content is untrusted: shown and applied sanitized.
	notes := share.Sanitize(b)
	out := map[string]any{"bundle": b, "notes": nonNil(notes), "preview": nil}
	if origin != "" {
		out["origin"] = origin
	}
	if b.Recipe != "" {
		pv, err := a.d.Installer.PreviewInstall(ctx, installer.Ref{Source: []byte(b.Recipe)}, nil)
		if err != nil {
			out["preview_error"] = err.Error()
		} else {
			out["preview"] = pv
		}
	}
	httpx.SetSummary(r, "resolved import "+b.Kind)
	httpx.WriteJSON(w, http.StatusOK, out)
}

type renamed struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (a *API) importModels(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		InstallID  string        `json:"install_id"`
		Bundle     *share.Bundle `json:"bundle"`
		OnConflict string        `json:"on_conflict"` // rename (default) | skip
		Only       []string      `json:"only"`        // model ids to import (default all)
	}
	if httpx.DecodeJSON(w, r, &in, share.MaxInput) != nil {
		return
	}
	ctx := r.Context()
	if in.Bundle == nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "bundle is required")
		return
	}
	if in.OnConflict != "" && in.OnConflict != "rename" && in.OnConflict != "skip" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "on_conflict must be rename or skip")
		return
	}
	if err := a.requireInstall(ctx, in.InstallID); err != nil {
		a.writeModelsErr(w, err)
		return
	}
	if err := in.Bundle.Validate(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	warnings := share.Sanitize(in.Bundle)
	cat, err := a.catalogFor(ctx, in.InstallID)
	if err != nil {
		a.writeModelsErr(w, err)
		return
	}
	only := map[string]bool{}
	for _, id := range in.Only {
		only[id] = true
	}
	created, skipped, renames := []string{}, []string{}, []renamed{}
	for _, mc := range in.Bundle.Models {
		if len(only) > 0 && !only[mc.ID] {
			continue
		}
		m := models.Model{
			InstallID: in.InstallID, Name: mc.Name, Family: mc.Family, Params: canonParams(cat, mc.Params),
			Tags: mc.Tags, Notes: mc.Notes,
		}
		for _, f := range mc.Files {
			mf := models.File{Path: f.Name, Role: f.Role, Source: f.Source()}
			m.Files = append(m.Files, mf)
			if a.d.Files != nil && mf.Source == "" {
				if _, err := a.d.Files.Stat(f.Name); err != nil {
					warnings = append(warnings, mc.ID+": file "+f.Name+" is not in the models folder yet")
				}
			}
		}
		id := mc.ID
		var out *models.Model
		for n := 1; ; n++ {
			m.ID = id
			out, err = a.d.Models.Create(ctx, m)
			if !errors.Is(err, models.ErrExists) || in.OnConflict == "skip" || n > 99 {
				break
			}
			id = fmt.Sprintf("%s-%d", mc.ID, n+1)
		}
		switch {
		case errors.Is(err, models.ErrExists):
			skipped = append(skipped, mc.ID)
		case err != nil:
			a.writeModelsErr(w, err)
			return
		default:
			created = append(created, out.ID)
			if out.ID != mc.ID {
				renames = append(renames, renamed{From: mc.ID, To: out.ID})
			}
		}
	}
	profiles := []string{}
	for name, p := range in.Bundle.Profiles {
		if len(only) > 0 {
			break // a partial import leaves global profiles alone
		}
		cur, err := a.d.Models.GetLayer(ctx, models.ProfileScope(name))
		if err != nil {
			a.writeModelsErr(w, err)
			return
		}
		if len(cur) > 0 {
			warnings = append(warnings, "profile "+name+" already exists; kept yours")
			continue
		}
		if err := a.d.Models.SetLayer(ctx, models.ProfileScope(name), canonParams(cat, p)); err != nil {
			a.writeModelsErr(w, err)
			return
		}
		profiles = append(profiles, name)
	}
	httpx.SetSummary(r, fmt.Sprintf("imported %d model(s) into %s", len(created), in.InstallID))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"created": created, "skipped": skipped, "renamed": renames, "profiles_created": profiles, "warnings": nonNil(warnings),
	})
}

// ---- share links -----------------------------------------------------------------

// publicBase is the origin share links are built from: this computer's own
// public address (config), else the group's (replicated), else the address
// the request came in on.
func (a *API) publicBase(r *http.Request) string {
	if a.d.Config != nil && a.d.Config.Network.PublicURL != "" {
		return strings.TrimRight(a.d.Config.Network.PublicURL, "/")
	}
	if a.d.NetPublicURL != nil {
		if u := a.d.NetPublicURL(r.Context()); u != "" {
			return strings.TrimRight(u, "/")
		}
	}
	info := httpx.Info(r)
	return info.Scheme + "://" + info.Host
}

type shareInput struct {
	Kind          string `json:"kind"`
	InstallID     string `json:"install_id"`
	ModelID       string `json:"model_id"`
	IncludeModels *bool  `json:"include_models"`
	Title         string `json:"title"`
	ExpiresIn     int64  `json:"expires_in"` // seconds
	MaxDownloads  int    `json:"max_downloads"`
}

func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100])
	}
	return s
}

// createShare snapshots and stores a share; it is shared by REST and MCP.
func (a *API) createShare(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == consoleKind {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "share links belong to an account: sign in to the web interface to create one")
		return
	}
	var in shareInput
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ctx := r.Context()
	kind := in.Kind
	if kind == "" {
		switch {
		case in.ModelID != "":
			kind = share.KindModel
		case in.IncludeModels != nil && *in.IncludeModels:
			kind = share.KindBundle
		default:
			kind = share.KindRecipe
		}
	}
	var (
		b     *share.Bundle
		title string
		err   error
	)
	switch kind {
	case share.KindRecipe, share.KindBundle:
		if in.InstallID == "" || a.d.Installer == nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "install_id is required")
			return
		}
		if !p.Can(auth.InstallsRead) {
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "missing capability "+string(auth.InstallsRead))
			return
		}
		withModels := kind == share.KindBundle
		if in.IncludeModels != nil {
			withModels = *in.IncludeModels
		}
		b, title, err = a.installBundle(ctx, p, in.InstallID, withModels)
	case share.KindModel:
		if in.ModelID == "" || a.d.Models == nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "model_id is required")
			return
		}
		if !p.Can(auth.ModelsRead) {
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "missing capability "+string(auth.ModelsRead))
			return
		}
		b, title, err = a.modelBundle(ctx, in.ModelID)
	default:
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "kind must be recipe, bundle or model")
		return
	}
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	if t := cleanTitle(in.Title); t != "" {
		title = t
	}
	title = cleanTitle(title)
	if in.ExpiresIn < 0 || in.ExpiresIn > int64(share.MaxTTL.Seconds()) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "expires_in must be between 1 second and 30 days")
		return
	}
	if in.MaxDownloads < 0 || in.MaxDownloads > 1_000_000 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "max_downloads out of range")
		return
	}
	b.Kind = share.BundleKind(b)
	notes := share.Sanitize(b)
	if err := b.Validate(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	blob, err := b.JSON()
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	rec, token, err := a.d.Shares.Create(ctx, share.CreateParams{
		Kind: b.Kind, Title: title, Blob: blob, CreatedBy: p.AccountID,
		TTL: time.Duration(in.ExpiresIn) * time.Second, MaxDownloads: in.MaxDownloads,
	})
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	httpx.SetOp(r, "shares.create", rec.ID)
	httpx.SetSummary(r, "created share link for "+title)
	sum := a.d.Shares.Summarize(rec)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"share": sum, "url": a.publicBase(r) + "/s/" + token, "notes": nonNil(notes),
	})
}

func (a *API) listShares(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	owner := p.AccountID
	if p.Can(auth.SettingsManage) && !truthy(r.URL.Query().Get("mine")) {
		owner = ""
	}
	list, err := a.d.Shares.List(r.Context(), owner)
	if err != nil {
		a.writeShareErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"shares": list})
}

func (a *API) revokeShare(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if err := a.d.Shares.Revoke(r.Context(), r.PathValue("id"), p.AccountID, p.Can(auth.SettingsManage)); err != nil {
		a.writeShareErr(w, err)
		return
	}
	httpx.SetSummary(r, "revoked share "+r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// ---- GET /s/{token} (unauthenticated) ----------------------------------------------

var landingTmpl = template.Must(template.New("landing").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>{{.Heading}}</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:34rem;margin:12vh auto;padding:0 1rem;color:#1b1f24;background:#fafafa}
@media(prefers-color-scheme:dark){body{color:#e6e8eb;background:#14171a}code{background:#23282d}}
h1{font-size:1.3rem;margin:0 0 .25rem}p{margin:.5rem 0}.dim{opacity:.7;font-size:.9rem}
code{display:block;padding:.6rem .75rem;background:#eceff2;border-radius:6px;word-break:break-all;user-select:all}
</style></head><body>
<h1>{{.Heading}}</h1>
{{if .Body}}<p>{{.Body}}</p>{{end}}
{{if .Link}}<p>Paste this link into llbox &rarr; Catalog &rarr; Import:</p><code>{{.Link}}</code>
<p class="dim">{{.Detail}}</p>{{end}}
<p class="dim">llbox &middot; shared by a node owner. Nothing here runs until you review and confirm it in llbox.</p>
</body></html>`))

type landing struct{ Heading, Body, Link, Detail string }

func wantsHTML(r *http.Request) bool {
	if truthy(r.URL.Query().Get("raw")) {
		return false
	}
	acc := r.Header.Get("Accept")
	return strings.Contains(acc, "text/html") && !strings.Contains(acc, "application/json")
}

func writeLanding(w http.ResponseWriter, status int, l landing) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = landingTmpl.Execute(w, l)
}

func (a *API) serveShare(w http.ResponseWriter, r *http.Request) {
	html := wantsHTML(r)
	fail := func(status int, code, msg string) {
		w.Header().Set("Cache-Control", "no-store")
		if html {
			writeLanding(w, status, landing{Heading: "Share link unavailable", Body: msg})
			return
		}
		httpx.WriteError(w, status, code, msg)
	}
	// The token is a credential: keep it out of the request history.
	httpx.SetPath(r, "/s/{token}")
	if !a.shareLimit.Allow(httpx.Info(r).ClientIP) {
		w.Header().Set("Retry-After", "2")
		fail(http.StatusTooManyRequests, "rate_limited", "Too many requests. Try again in a moment.")
		return
	}
	token := r.PathValue("token")
	count := !html && r.Method == http.MethodGet
	rec, err := a.d.Shares.Open(r.Context(), token, count)
	switch {
	case errors.Is(err, share.ErrNotFound):
		fail(http.StatusNotFound, "not_found", "There is no such share link.")
		return
	case errors.Is(err, share.ErrGone):
		fail(http.StatusGone, "gone", "This share link has expired, been revoked or reached its download limit.")
		return
	case err != nil:
		a.log.Error("share open", "err", err)
		fail(http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if count {
		httpx.SetOp(r, "shares.download", rec.ID)
	} else {
		httpx.SetOp(r, "shares.view", rec.ID)
	}
	if html {
		exp := time.UnixMilli(rec.ExpiresAt).UTC().Format("2006-01-02 15:04 UTC")
		detail := rec.Kind + " · expires " + exp
		writeLanding(w, http.StatusOK, landing{
			Heading: rec.Title, Link: a.publicBase(r) + "/s/" + token, Detail: detail,
		})
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("ETag", `"`+rec.SHA256+`"`)
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(rec.Blob)))
	h.Set("Content-Disposition", `attachment; filename="llbox-share.json"`)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(rec.Blob)
}

// ---- catalogs -----------------------------------------------------------------------

func (a *API) listCatalogs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"catalogs": a.d.Remote.Status(r.Context())})
}

func (a *API) putCatalogs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		URLs []string `json:"urls"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if a.d.SaveCatalogs == nil || a.d.Fetcher == nil {
		httpx.WriteError(w, http.StatusNotImplemented, "unavailable", "catalogs are not configurable on this node")
		return
	}
	urls, err := catalog.ValidateURLs(a.d.Fetcher, in.URLs)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if err := a.d.SaveCatalogs(r.Context(), urls); err != nil {
		a.writeShareErr(w, err)
		return
	}
	httpx.SetSummary(r, "set "+strconv.Itoa(len(urls))+" catalog(s)")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"catalogs": a.d.Remote.Refresh(r.Context())})
}

func (a *API) refreshCatalogs(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"catalogs": a.d.Remote.Refresh(r.Context())})
}

// installView is an install plus catalog update information.
type installView struct {
	installer.Install
	UpdateAvailable bool   `json:"update_available"`
	LatestVersion   string `json:"latest_version,omitempty"`
	// UpdateFrom is "library" when the newer recipe is an edit in the shared
	// library (update with {"to_library": true}), "catalog" when a remote
	// catalog has a newer version ({"to_catalog": true}).
	UpdateFrom string `json:"update_from,omitempty"`
}

// withUpdates annotates installs whose source catalog has a newer version.
func (a *API) withUpdates(list []installer.Install) []installView {
	out := make([]installView, len(list))
	for i, in := range list {
		out[i] = a.withUpdate(in)
	}
	return out
}

func (a *API) withUpdate(in installer.Install) installView {
	v := installView{Install: in}
	if in.Lock.Library != "" && a.libraryOn() {
		// An edited recipe in the shared library: the install keeps its own
		// exact copy until the person chooses to update.
		if hash, ver, ok := a.d.Library.Hash(context.Background(), in.Lock.Library); ok && hash != in.RecipeHash {
			v.UpdateAvailable, v.LatestVersion, v.UpdateFrom = true, ver, "library"
		}
	}
	if a.d.Remote != nil && in.Lock.Catalog != "" {
		if e, ok := a.d.Remote.Latest(in.Lock.Catalog, in.RecipeID); ok && catalog.CompareVersions(e.Version, in.RecipeVersion) > 0 {
			v.UpdateAvailable, v.LatestVersion, v.UpdateFrom = true, e.Version, "catalog"
		}
	}
	return v
}
