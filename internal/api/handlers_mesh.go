package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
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
	// Replace makes a code for a computer that takes over from the offline
	// computer id (mesh.ErrStillOnline, mesh.ErrNoBackup, mesh.ErrUnknownPeer).
	Replace(ctx context.Context, accountID, id string, withoutRestore bool) (ReplaceCode, error)
	// Backup returns the bundle of a computer for download.
	Backup(ctx context.Context, id string) (BackupFile, error)
	Remove(ctx context.Context, id string) error
	// Addresses are the addresses other computers use for this one.
	Addresses() []string
	// SetPinned chooses the addresses this node uses for a peer (empty
	// clears them) and returns the cleaned list.
	SetPinned(ctx context.Context, id string, addrs []string) ([]string, error)
	// SetEncryption chooses how this node talks to a peer: auto, always or
	// off. Off for a peer with a public address needs confirm
	// (mesh.ErrNeedConfirm otherwise).
	SetEncryption(ctx context.Context, id, mode string, confirm bool) error
	// SetPrefix changes the model prefix of this computer or of one of its
	// workers (mesh.ErrNotYours for another member's).
	SetPrefix(ctx context.Context, id, prefix string) (string, error)
	// Forward proxies an API request to another node (or serves it here
	// when node is this node) on behalf of p.
	Forward(w http.ResponseWriter, r *http.Request, node, rest string, p *auth.Principal)
}

// ReplaceCode is a code for a computer that replaces another.
type ReplaceCode struct {
	Code    string
	Expires time.Time
	Name    string // the computer being replaced
	Worker  bool
}

// BackupFile is a bundle for download.
type BackupFile struct {
	Name string
	Data []byte
	At   time.Time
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
	a.handle("POST /api/v2/mesh/peers/{id}/replace", "mesh.replace", auth.MeshManage, a.meshReplace)
	a.handle("GET /api/v2/mesh/peers/{id}/backup", "mesh.backup", auth.MeshManage, a.meshBackup)
	a.handle("GET /api/v2/mesh/addresses", "mesh.addresses", auth.SystemRead, a.meshAddresses)
	a.handle("GET /api/v2/mesh/address-suggestions", "mesh.address_suggestions", auth.MeshManage, a.meshAddressSuggestions)
	a.handle("PUT /api/v2/mesh/peers/{id}/addresses", "mesh.pin", auth.MeshManage, a.meshPin)
	a.handle("PUT /api/v2/mesh/peers/{id}/prefix", "mesh.set_prefix", auth.MeshManage, a.meshSetPrefix)
	a.handle("PUT /api/v2/mesh/peers/{id}/encryption", "mesh.peer_encryption", auth.MeshManage, a.meshPeerEncryption)
	if a.d.MeshEncryption != nil && a.d.SetMeshEncryption != nil {
		a.handle("GET /api/v2/mesh/encryption", "mesh.encryption", auth.SystemRead, a.getMeshEncryption)
		a.handle("PUT /api/v2/mesh/encryption", "mesh.set_encryption", auth.MeshManage, a.putMeshEncryption)
	}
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
		// What to call the new computer, the address your computers use to
		// reach it ("" = the address it connects from, for a worker) and its
		// llbox port. All optional.
		Name    string `json:"name"`
		Address string `json:"address"`
		Port    int    `json:"port"`
		// A member's web interface on the new computer: on, local or off
		// (default: what this computer has).
		UI string `json:"ui"`
	}
	if r.ContentLength != 0 && httpx.DecodeJSON(w, r, &in, 4<<10) != nil {
		return
	}
	o := mesh.InviteOpts{Worker: in.Worker, Name: in.Name, Port: in.Port, Ui: in.UI}
	if in.Worker && in.UI != "" && in.UI != config.UIOff {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "a worker never has a web interface")
		return
	}
	if !in.Worker && o.Ui == "" && a.d.UIMode != nil {
		o.Ui = a.d.UIMode()
	}
	if o.Ui != "" && !mesh.ValidUI(o.Ui) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "the web interface can be on, local (only on that computer) or off")
		return
	}
	if strings.TrimSpace(in.Address) != "" {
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
	httpx.WriteJSON(w, http.StatusOK, codeAnswer(code, exp))
}

// codeAnswer describes a new pairing code: the code, when it expires, what
// the new computer will be set up as, and the one line to run on it.
func codeAnswer(code string, exp time.Time) map[string]any {
	out := map[string]any{"code": code, "expires_at": exp, "command": "llbox join " + code}
	if cs, err := mesh.ParseCode(code); err == nil {
		out["worker"], out["name"], out["port"], out["address"], out["ui"] = cs.Worker, cs.Name, cs.Port, cs.Address, cs.Ui
		out["replace"] = cs.Replace != ""
	}
	return out
}

// meshReplace makes a code for a computer that takes over from an offline one.
func (a *API) meshReplace(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var in struct {
		WithoutRestore bool `json:"without_restore"`
	}
	if r.ContentLength != 0 && httpx.DecodeJSON(w, r, &in, 1<<10) != nil {
		return
	}
	id := r.PathValue("id")
	rc, err := a.d.Mesh.Replace(r.Context(), p.AccountID, id, in.WithoutRestore)
	switch {
	case err == nil:
	case errors.Is(err, mesh.ErrUnknownPeer):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such computer (or it was already removed)")
		return
	case errors.Is(err, mesh.ErrStillOnline):
		httpx.WriteError(w, http.StatusConflict, "still_online", "That computer is still online: remove it first, or wait until it is really gone.")
		return
	case errors.Is(err, mesh.ErrNoBackup):
		httpx.WriteError(w, http.StatusConflict, "no_backup", "No backup of that computer is kept. You can replace it without restoring: the new computer takes over its name and prefix and starts empty.")
		return
	default:
		httpx.WriteError(w, http.StatusConflict, "not_ready", err.Error())
		return
	}
	httpx.SetSummary(r, "created a code to replace "+rc.Name)
	httpx.WriteJSON(w, http.StatusOK, codeAnswer(rc.Code, rc.Expires))
}

// meshBackup downloads a computer's backup bundle.
func (a *API) meshBackup(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	f, err := a.d.Mesh.Backup(r.Context(), r.PathValue("id"))
	switch {
	case err == nil:
	case errors.Is(err, mesh.ErrUnknownPeer):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such computer")
		return
	case errors.Is(err, mesh.ErrNoBackup):
		httpx.WriteError(w, http.StatusNotFound, "no_backup", "No backup of that computer is kept yet.")
		return
	default:
		a.internal(w, err)
		return
	}
	name := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, f.Name)
	httpx.SetSummary(r, "downloaded the backup of "+f.Name)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="llbox-backup-`+name+"-"+f.At.UTC().Format("20060102-1504")+`.json.gz"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(f.Data)))
	extendWrite(w, time.Minute)
	w.Write(f.Data)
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
	extendWrite(w, 3*time.Minute) // fetching and applying a backup can take a while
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

// meshSetPrefix changes a computer's model prefix: this one's, a worker's,
// or (sent on to it) another member's, which only that computer may change.
func (a *API) meshSetPrefix(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id := r.PathValue("id")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	if err != nil {
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "request too large")
		return
	}
	var in struct {
		Prefix string `json:"prefix"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "send {\"prefix\": \"d\"}")
		return
	}
	prefix, err := a.d.Mesh.SetPrefix(r.Context(), id, in.Prefix)
	var pe *mesh.PrefixError
	switch {
	case err == nil:
		httpx.SetSummary(r, "set the model prefix of node "+id+" to "+prefix)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"prefix": prefix})
	case errors.Is(err, mesh.ErrUnknownPeer):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such node")
	case errors.Is(err, mesh.ErrNotYours):
		if p.Kind == consoleKind {
			httpx.WriteError(w, http.StatusConflict, "not_yours", err.Error())
			return
		}
		// The member itself changes it: send the request there.
		r.Body = io.NopCloser(bytes.NewReader(raw))
		a.d.Mesh.Forward(w, r, id, "mesh/peers/"+id+"/prefix", p)
	case errors.As(err, &pe):
		status := http.StatusBadRequest
		if strings.Contains(pe.Msg, "already used") {
			status = http.StatusConflict
		}
		httpx.WriteError(w, status, "invalid", pe.Msg)
	case errors.Is(err, mesh.ErrNotLinked):
		httpx.WriteError(w, http.StatusConflict, "not_linked", err.Error())
	default:
		a.internal(w, err)
	}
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

// plainWarning is what turning encryption off or optional is warned with.
const plainWarning = "Anyone between these computers can read prompts and replies."

// meshPeerEncryption sets how this computer talks to one linked computer.
func (a *API) meshPeerEncryption(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Mode    string `json:"mode"`
		Confirm bool   `json:"confirm"`
	}
	if httpx.DecodeJSON(w, r, &in, 1<<10) != nil {
		return
	}
	if !mesh.ValidEncryption(in.Mode) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "mode must be auto, always or off")
		return
	}
	if err := a.d.Mesh.SetEncryption(r.Context(), r.PathValue("id"), in.Mode, in.Confirm); err != nil {
		switch {
		case errors.Is(err, mesh.ErrUnknownPeer):
			httpx.WriteError(w, http.StatusNotFound, "not_found", "no such node")
		case errors.Is(err, mesh.ErrNeedConfirm):
			httpx.WriteError(w, http.StatusConflict, "confirm_needed", plainWarning)
		default:
			httpx.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		}
		return
	}
	httpx.SetSummary(r, "set encryption to "+in.Mode+" for node "+r.PathValue("id"))
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"mode": in.Mode})
}

func (a *API) getMeshEncryption(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"mode": a.d.MeshEncryption()})
}

// putMeshEncryption sets what this computer asks of connections from the
// internet. It can be changed from this computer only (its own console or a
// session on it): a request another node forwarded is refused, so no other
// computer of the mesh can ever turn it down.
func (a *API) putMeshEncryption(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if forwardedPrincipal(r) != nil {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "This can only be changed on this computer itself, not from another one.")
		return
	}
	var in struct {
		Mode    string `json:"mode"`
		Confirm bool   `json:"confirm"`
	}
	if httpx.DecodeJSON(w, r, &in, 1<<10) != nil {
		return
	}
	if !config.ValidMeshEncryption(in.Mode) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "mode must be required or optional")
		return
	}
	if in.Mode == config.EncryptionOptional && !in.Confirm {
		httpx.WriteError(w, http.StatusConflict, "confirm_needed", plainWarning)
		return
	}
	if err := a.d.SetMeshEncryption(r.Context(), in.Mode); err != nil {
		a.internal(w, err)
		return
	}
	httpx.SetSummary(r, "set the encryption other computers must use to "+in.Mode)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"mode": in.Mode})
}
