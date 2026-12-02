package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/netaddr"
)

// Mesh is the mesh as the management API sees it.
type Mesh interface {
	Status(ctx context.Context) (any, error)
	// Invite makes a pairing code for a member or a worker (see InviteOpts).
	Invite(ctx context.Context, accountID string, o mesh.InviteOpts) (code string, expires time.Time, err error)
	Join(ctx context.Context, code string) (any, error)
	Remove(ctx context.Context, id string) error
	// Addresses are the addresses other computers use for this one.
	Addresses() []string
	// SetPinned chooses the addresses this node uses for a peer (empty
	// clears them) and returns the cleaned list.
	SetPinned(ctx context.Context, id string, addrs []string) ([]string, error)
	// Forward proxies an API request to another node (or serves it here
	// when node is this node) on behalf of p.
	Forward(w http.ResponseWriter, r *http.Request, node, rest string, p *auth.Principal)
}

func (a *API) meshRoutes() {
	if a.d.NetPublicURL != nil && a.d.SetNetPublicURL != nil {
		a.handle("GET /api/v2/network/public-url", "network.public_url", auth.SystemRead, a.getPublicURL)
		a.handle("PUT /api/v2/network/public-url", "network.set_public_url", auth.SettingsManage, a.putPublicURL)
	}
	if a.d.Mesh == nil {
		return
	}
	a.handle("GET /api/v2/mesh", "mesh.status", auth.SystemRead, a.meshStatus)
	a.handle("POST /api/v2/mesh/invite", "mesh.invite", auth.MeshManage, a.meshInvite)
	a.handle("POST /api/v2/mesh/join", "mesh.join", auth.MeshManage, a.meshJoin)
	a.handle("DELETE /api/v2/mesh/peers/{id}", "mesh.remove", auth.MeshManage, a.meshRemove)
	a.handle("GET /api/v2/mesh/addresses", "mesh.addresses", auth.SystemRead, a.meshAddresses)
	a.handle("GET /api/v2/mesh/address-suggestions", "mesh.address_suggestions", auth.MeshManage, a.meshAddressSuggestions)
	a.handle("PUT /api/v2/mesh/peers/{id}/addresses", "mesh.pin", auth.MeshManage, a.meshPin)
	if a.d.SetMeshAddresses != nil {
		a.handle("PUT /api/v2/mesh/addresses", "mesh.set_addresses", auth.MeshManage, a.meshSetAddresses)
	}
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
	var in struct {
		Worker bool `json:"worker"`
		// For a worker: what to call it, the address your computers use to
		// reach it ("" = the address it connects from) and its llbox port.
		Name    string `json:"name"`
		Address string `json:"address"`
		Port    int    `json:"port"`
	}
	if r.ContentLength != 0 && httpx.DecodeJSON(w, r, &in, 4<<10) != nil {
		return
	}
	o := mesh.InviteOpts{Worker: in.Worker, Name: in.Name, Port: in.Port}
	if !in.Worker && (in.Name != "" || in.Address != "" || in.Port != 0) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "a name, address and port only apply to a worker")
		return
	}
	if in.Worker && strings.TrimSpace(in.Address) != "" {
		port := in.Port
		if port == 0 {
			port = mesh.DefaultWorkerPort
		}
		addr, err := netaddr.Normalize(strings.TrimSpace(in.Address), strconv.Itoa(port))
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
			return
		}
		o.Address = addr
	}
	code, exp, err := a.d.Mesh.Invite(r.Context(), p.AccountID, o)
	if err != nil {
		httpx.WriteError(w, http.StatusConflict, "not_ready", err.Error())
		return
	}
	if in.Worker {
		httpx.SetSummary(r, "created a pairing code for a worker")
	} else {
		httpx.SetSummary(r, "created a pairing code")
	}
	out := map[string]any{"code": code, "expires_at": exp, "worker": in.Worker}
	if in.Worker {
		if ws, ok := mesh.CodeWorkerSetup(code); ok {
			out["name"], out["port"], out["address"] = ws.Name, ws.Port, ws.Address
		}
		out["command"] = "llbox worker " + code
	}
	httpx.WriteJSON(w, http.StatusOK, out)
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
	res, err := a.d.Mesh.Join(r.Context(), in.Code)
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
	httpx.WriteJSON(w, http.StatusOK, res)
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

// getPublicURL reports the group-wide public address and the one this
// computer overrides it with (config network.public_url), if any.
func (a *API) getPublicURL(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	override := ""
	if a.d.Config != nil {
		override = a.d.Config.Network.PublicURL
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"public_url": a.d.NetPublicURL(r.Context()), "this_computer_override": override,
	})
}

func (a *API) putPublicURL(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		PublicURL string `json:"public_url"`
	}
	if httpx.DecodeJSON(w, r, &in, 4<<10) != nil {
		return
	}
	if err := a.d.SetNetPublicURL(r.Context(), in.PublicURL); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.SetSummary(r, "changed the public address")
	a.getPublicURL(w, r, nil)
}

func (a *API) meshAddresses(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"addresses": nonNil(a.d.Mesh.Addresses())})
}

func (a *API) meshSetAddresses(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Addresses []string `json:"addresses"`
	}
	if httpx.DecodeJSON(w, r, &in, 16<<10) != nil {
		return
	}
	list, err := a.d.SetMeshAddresses(r.Context(), in.Addresses)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.SetSummary(r, "changed the addresses other computers use for this one")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"addresses": nonNil(list)})
}

// meshAddressSuggestions lists this computer's home-network and VPN
// addresses, with the llbox port, for the "Edit addresses" dialog.
func (a *API) meshAddressSuggestions(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	port := ""
	if a.d.Config != nil {
		port = netaddr.Port(a.d.Config.Listen.Llbox)
	}
	s := netaddr.Suggestions(port)
	if s == nil {
		s = []netaddr.Suggestion{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"suggestions": s})
}

func (a *API) meshPin(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Addresses []string `json:"addresses"`
	}
	if httpx.DecodeJSON(w, r, &in, 16<<10) != nil {
		return
	}
	norm := make([]string, 0, len(in.Addresses))
	for _, s := range in.Addresses {
		if strings.TrimSpace(s) == "" {
			continue
		}
		v, err := netaddr.Normalize(s, a.pinPort())
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
			return
		}
		norm = append(norm, v)
	}
	list, err := a.d.Mesh.SetPinned(r.Context(), r.PathValue("id"), norm)
	if err != nil {
		if errors.Is(err, mesh.ErrUnknownPeer) {
			httpx.WriteError(w, http.StatusNotFound, "not_found", "no such node")
			return
		}
		httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	httpx.SetSummary(r, "chose the addresses to reach node "+r.PathValue("id")+" at")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"addresses": nonNil(list)})
}

func (a *API) pinPort() string {
	if a.d.Config != nil {
		return netaddr.Port(a.d.Config.Listen.Llbox)
	}
	return ""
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
