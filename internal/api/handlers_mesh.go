package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/mesh"
)

// Mesh is the mesh as the management API sees it.
type Mesh interface {
	Status(ctx context.Context) (any, error)
	Invite(ctx context.Context, accountID string) (code string, expires time.Time, err error)
	Join(ctx context.Context, code string) (any, error)
	Remove(ctx context.Context, id string) error
	// Forward proxies an API request to another node (or serves it here
	// when node is this node) on behalf of p.
	Forward(w http.ResponseWriter, r *http.Request, node, rest string, p *auth.Principal)
}

func (a *API) meshRoutes() {
	if a.d.Mesh == nil {
		return
	}
	a.handle("GET /api/v2/mesh", "mesh.status", auth.SystemRead, a.meshStatus)
	a.handle("POST /api/v2/mesh/invite", "mesh.invite", auth.MeshManage, a.meshInvite)
	a.handle("POST /api/v2/mesh/join", "mesh.join", auth.MeshManage, a.meshJoin)
	a.handle("DELETE /api/v2/mesh/peers/{id}", "mesh.remove", auth.MeshManage, a.meshRemove)
	// Any API call on another node of the mesh, as the same caller; that
	// node checks the caller's capabilities itself.
	a.handle("/api/v2/nodes/{node}/{rest...}", "mesh.forward", anyAuthenticated, a.meshForward)
}

func (a *API) meshStatus(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	st, err := a.d.Mesh.Status(r.Context())
	if err != nil {
		a.internal(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (a *API) meshInvite(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	code, exp, err := a.d.Mesh.Invite(r.Context(), p.AccountID)
	if err != nil {
		httpx.WriteError(w, http.StatusConflict, "not_ready", err.Error())
		return
	}
	httpx.SetSummary(r, "created a pairing code")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"code": code, "expires_at": exp})
}

func (a *API) meshJoin(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind != "account" && p.Kind != consoleKind {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "joining a mesh needs a signed-in account")
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if httpx.DecodeJSON(w, r, &in, 8<<10) != nil {
		return
	}
	peer, err := a.d.Mesh.Join(r.Context(), in.Code)
	if err != nil {
		var re *mesh.RemoteError
		if errors.As(err, &re) {
			httpx.WriteError(w, http.StatusBadGateway, "join_failed", re.Error())
			return
		}
		httpx.WriteError(w, http.StatusBadRequest, "join_failed", err.Error())
		return
	}
	httpx.SetSummary(r, "joined a mesh")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"peer": peer})
}

func (a *API) meshRemove(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if err := a.d.Mesh.Remove(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, mesh.ErrUnknownPeer) {
			httpx.WriteError(w, http.StatusNotFound, "not_found", "no such node")
			return
		}
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.SetSummary(r, "removed node "+r.PathValue("id")+" from the mesh")
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) meshForward(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	rest := r.PathValue("rest")
	// Sign-in, setup and nested forwarding make no sense across nodes.
	if rest == "" || strings.HasPrefix(rest, "auth/") || strings.HasPrefix(rest, "setup") || strings.HasPrefix(rest, "nodes/") {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "this endpoint can't be used on another node")
		return
	}
	if forwardedPrincipal(r) != nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no nested forwarding")
		return
	}
	if p.Kind == consoleKind {
		// The other computer only knows accounts and keys; it can't tell who
		// the console is. Run the command on that computer instead.
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "the console can manage this computer only; run the command on the other computer, or use the web interface")
		return
	}
	httpx.SetOp(r, "mesh.forward", r.PathValue("node"))
	extendWrite(w, loadTimeout) // e.g. a model load on the other node
	a.d.Mesh.Forward(w, r, r.PathValue("node"), rest, p)
}
