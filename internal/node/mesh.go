package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/gateway"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/usage"
)

// openMesh sets up this node's mesh identity, replicated record kinds and
// the capture hooks (DESIGN §15).
func (n *Node) openMesh() error {
	id, err := mesh.LoadIdentity(filepath.Join(n.Layout.Dir, "node.key"))
	if err != nil {
		return err
	}
	addrs := n.Config.MeshAddresses()
	n.meshAddrs.Store(&addrs)
	n.mesh = mesh.New(mesh.Deps{
		DB: n.db, Identity: id, Log: n.Log,
		Name:          func() string { return n.Config.Node.Name },
		Addresses:     n.MeshAddresses,
		URL:           func() string { return cands0(n.MeshAddresses()) },
		Describe:      n.describe,
		LocalCounters: n.localCounters,
		Forward:       n.serveMeshForward,
		Changed:       n.meshChanged,
		RoleChanged:   n.roleChanged,
		ClientIP:      func(r *http.Request) string { return clientIPOf(r) },
	})
	for _, k := range n.meshKinds() {
		n.mesh.Records.Register(k)
	}
	capture := func(kind, id string) {
		if err := n.mesh.Records.Capture(context.Background(), kind, id); err != nil {
			n.Log.Warn("mesh: capture", "kind", kind, "id", id, "err", err)
		}
	}
	n.auth.SetOnChange(capture)
	n.meter.SetOnChange(func(keyID string) { capture("key_limits", keyID) })
	n.meter.SetRemote(n.remoteUsage)
	n.meshRemote = &meshRemote{n: n}
	return nil
}

// meshChanged reacts to replicated changes from peers.
func (n *Node) meshChanged(kind string) {
	switch kind {
	case "account", "role":
		n.events.Publish("accounts.changed", map[string]string{"kind": kind})
	case "key", "key_limits":
		n.events.Publish("keys.changed", map[string]string{"kind": kind})
	case "peer":
		n.events.Publish("mesh.changed", nil)
	}
}

// ---- descriptor -----------------------------------------------------------

// Descriptor is what a node advertises to its peers.
type Descriptor struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Version  string            `json:"version"`
	OS       string            `json:"os"`
	Arch     string            `json:"arch"`
	Uptime   int64             `json:"uptime"`
	Models   []DescribedModel  `json:"models"`
	Mounts   []DescribedMount  `json:"mounts"`
	GPUs     []DescribedGPU    `json:"gpus"`
	RAM      uint64            `json:"ram"`
	InFlight int               `json:"in_flight"`
	Extra    map[string]string `json:"extra,omitempty"`
}

// DescribedModel is one model route and its load state.
type DescribedModel struct {
	Model     string   `json:"model"`
	Install   string   `json:"install"`
	Protocols []string `json:"protocols"`
	Loaded    bool     `json:"loaded"`
	Busy      int      `json:"busy"`
}

// DescribedMount is one mount and whether it is running.
type DescribedMount struct {
	Name    string `json:"name"`
	Install string `json:"install"`
	UI      string `json:"ui"`
	Running bool   `json:"running"`
}

// DescribedGPU summarizes a GPU.
type DescribedGPU struct {
	Name string `json:"name"`
	VRAM uint64 `json:"vram"`
}

func (n *Node) describe(ctx context.Context) json.RawMessage {
	d := Descriptor{
		ID: n.mesh.ID.ID, Name: n.Config.Node.Name, Version: n.Version,
		OS: runtime.GOOS, Arch: runtime.GOARCH, Uptime: int64(time.Since(n.started).Seconds()),
		Models: []DescribedModel{}, Mounts: []DescribedMount{}, GPUs: []DescribedGPU{},
	}
	running := map[string]string{} // model id or install id -> instance id
	for _, x := range n.engines.List() {
		if x.State != "ready" {
			continue
		}
		if x.Model != nil {
			running[x.Model.ID] = x.ID
		} else {
			running[x.InstallID] = x.ID
		}
	}
	t := n.gw.Routes(ctx)
	for _, m := range t.Models {
		inst, loaded := running[m.Model]
		busy := 0
		if loaded {
			busy = n.gw.InFlight(inst)
			d.InFlight += busy
		}
		d.Models = append(d.Models, DescribedModel{Model: m.Model, Install: m.Install, Protocols: m.Protocols, Loaded: loaded, Busy: busy})
	}
	for _, m := range t.Mounts {
		_, up := running[m.Install]
		d.Mounts = append(d.Mounts, DescribedMount{Name: m.Name, Install: m.Install, UI: m.UI, Running: up})
	}
	f := n.facts.Get(ctx)
	for _, g := range f.GPUs {
		if g.VRAM > 0 { // skip CPU-only placeholders
			d.GPUs = append(d.GPUs, DescribedGPU{Name: g.Name, VRAM: g.VRAM})
		}
	}
	d.RAM = f.RAM
	b, _ := json.Marshal(d)
	return b
}

// ---- counters -------------------------------------------------------------

func (n *Node) localCounters(ctx context.Context, fromDay int) ([]mesh.CounterRow, error) {
	if err := n.meter.Flush(ctx); err != nil {
		return nil, err
	}
	rows, err := n.db.QueryContext(ctx,
		"SELECT key_id, target, unit, day, amount FROM usage_daily WHERE key_id <> '' AND day >= ?", fromDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mesh.CounterRow
	for rows.Next() {
		var c mesh.CounterRow
		if err := rows.Scan(&c.KeyID, &c.Target, &c.Unit, &c.Day, &c.Amount); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (n *Node) remoteUsage(ctx context.Context, keyID string, today int) (day, month map[string]usage.Units, err error) {
	rows, err := n.mesh.RemoteUsage(ctx, keyID, today-today%100+1)
	if err != nil || len(rows) == 0 {
		return nil, nil, err
	}
	day, month = map[string]usage.Units{}, map[string]usage.Units{}
	add := func(m map[string]usage.Units, c mesh.CounterRow) {
		u := m[c.Target]
		if u == nil {
			u = usage.Units{}
			m[c.Target] = u
		}
		u[c.Unit] += c.Amount
	}
	for _, c := range rows {
		add(month, c)
		if c.Day == today {
			add(day, c)
		}
	}
	return day, month, nil
}

// ---- serving forwarded requests --------------------------------------------

// serveMeshForward serves /mesh/api/… and /mesh/gateway/… requests a peer
// signed on behalf of one of the mesh's accounts or keys.
func (n *Node) serveMeshForward(w http.ResponseWriter, r *http.Request, c *mesh.Caller) {
	var p *auth.Principal
	var err error
	if n.mesh.IsWorker() {
		// A worker has no accounts: the member that forwarded the request
		// says who the caller is and what they may do, and the worker trusts
		// the member (never the other way round).
		var via string
		if peer, perr := n.mesh.Peer(r.Context(), c.Node); perr == nil && peer.Role == mesh.RoleMember {
			via = peer.Name
			p, err = auth.PrincipalFromClaim(c.OnBehalf, via)
		} else {
			err = auth.ErrInvalidCredentials
		}
	} else {
		p, err = n.auth.PrincipalFor(r.Context(), c.OnBehalf)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "the forwarded identity is unknown, disabled or revoked on this node")
		return
	}
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/mesh/api/"):
		if n.api == nil {
			httpx.WriteError(w, http.StatusNotFound, "not_found", "no API")
			return
		}
		r.URL.Path, r.URL.RawPath = strings.TrimPrefix(path, "/mesh"), ""
		n.api.ServeAs(w, r, p)
	case strings.HasPrefix(path, "/mesh/gateway/"):
		r.URL.Path, r.URL.RawPath = strings.TrimPrefix(path, "/mesh/gateway"), ""
		n.gw.ServeForwarded(w, r, p)
	default:
		http.NotFound(w, r)
	}
}

// ---- forwarding to peers ----------------------------------------------------

// meshRemote implements gateway.Remote from the peers' descriptors.
type meshRemote struct {
	n *Node

	mu    sync.Mutex
	at    time.Time
	peers []remotePeer
}

type remotePeer struct {
	peer mesh.Peer
	desc Descriptor
}

// live returns peers that were seen recently, with parsed descriptors
// (cached for a second).
func (m *meshRemote) live(ctx context.Context) []remotePeer {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.at) < time.Second {
		return m.peers
	}
	peers, err := m.n.mesh.Peers(ctx)
	if err != nil {
		return m.peers
	}
	cut := time.Now().Add(-30 * time.Second).UnixMilli()
	var out []remotePeer
	for _, p := range peers {
		if p.RevokedAt != nil || !p.Reachable() || p.LastSeen == nil || *p.LastSeen < cut || len(p.Descriptor) == 0 {
			continue
		}
		var d Descriptor
		if json.Unmarshal(p.Descriptor, &d) != nil {
			continue
		}
		out = append(out, remotePeer{peer: p, desc: d})
	}
	m.peers, m.at = out, time.Now()
	return out
}

// reachable is live filtered to the nodes p may target (nil p: all).
func (m *meshRemote) reachable(ctx context.Context, p *auth.Principal) []remotePeer {
	all := m.live(ctx)
	if p == nil || p.Grants == nil || len(p.Grants.Nodes) == 0 {
		return all
	}
	var out []remotePeer
	for _, rp := range all {
		if p.AllowsNode(rp.peer.Name, rp.peer.ID) {
			out = append(out, rp)
		}
	}
	return out
}

// PickModel prefers, in order: a node that already has the model loaded
// (least busy first; this node wins ties), then this node if it has the
// route, then the least busy node that can load it. Never last-write-wins.
func (m *meshRemote) PickModel(ctx context.Context, p *auth.Principal, model, proto string, local bool) string {
	if m.n.mesh.Revoked() || m.n.mesh.IsWorker() { // workers never forward
		return ""
	}
	localLoaded := false
	if local {
		for _, x := range m.n.engines.List() {
			if x.Model != nil && x.Model.ID == model && x.State == "ready" {
				localLoaded = true
				break
			}
		}
		if localLoaded {
			return ""
		}
	}
	type cand struct {
		id     string
		name   string
		loaded bool
		busy   int
	}
	var cands, workers []cand
	for _, rp := range m.reachable(ctx, p) {
		for _, dm := range rp.desc.Models {
			if dm.Model != model || !speaks(dm.Protocols, proto) {
				continue
			}
			c := cand{rp.peer.ID, rp.peer.Name, dm.Loaded, rp.desc.InFlight}
			if rp.peer.Role == mesh.RoleWorker {
				workers = append(workers, c)
			} else {
				cands = append(cands, c)
			}
		}
	}
	// A worker is only asked for a model none of your own computers serve:
	// it can't pull traffic away from them by claiming the same name.
	if len(cands) == 0 && !local {
		cands = workers
	}
	if len(cands) == 0 {
		return ""
	}
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.loaded != b.loaded {
			return a.loaded
		}
		if a.busy != b.busy {
			return a.busy < b.busy
		}
		return a.name < b.name
	})
	if cands[0].loaded || !local {
		return cands[0].id
	}
	return ""
}

func speaks(protos []string, p string) bool {
	if len(protos) == 0 {
		return true
	}
	for _, x := range protos {
		if x == p {
			return true
		}
	}
	return false
}

// PickMount serves locally when the install is here; otherwise a node
// where it runs, else any node that has it.
func (m *meshRemote) PickMount(ctx context.Context, p *auth.Principal, name string, local bool) string {
	if local || m.n.mesh.Revoked() || m.n.mesh.IsWorker() {
		return ""
	}
	// Workers only when no member has the mount (same rule as models).
	for _, workers := range []bool{false, true} {
		best, bestRunning := "", false
		for _, rp := range m.reachable(ctx, p) {
			if (rp.peer.Role == mesh.RoleWorker) != workers {
				continue
			}
			for _, dm := range rp.desc.Mounts {
				if dm.Name == name && (best == "" || dm.Running && !bestRunning) {
					best, bestRunning = rp.peer.ID, dm.Running
				}
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

// Models lists other nodes' model routes.
func (m *meshRemote) Models(ctx context.Context, p *auth.Principal) []gateway.ModelRoute {
	var out []gateway.ModelRoute
	if m.n.mesh.IsWorker() {
		return nil
	}
	// Names a member serves (here or elsewhere) are never listed from a
	// worker: that is where the requests for them go.
	member := map[string]bool{}
	for _, mr := range m.n.gw.Routes(ctx).Models {
		member[mr.Model] = true
	}
	reach := m.reachable(ctx, p)
	for _, rp := range reach {
		if rp.peer.Role != mesh.RoleWorker {
			for _, dm := range rp.desc.Models {
				member[dm.Model] = true
			}
		}
	}
	for _, rp := range reach {
		for _, dm := range rp.desc.Models {
			if rp.peer.Role == mesh.RoleWorker && member[dm.Model] {
				continue
			}
			out = append(out, gateway.ModelRoute{Model: dm.Model, Name: dm.Model, Install: dm.Install, Protocols: dm.Protocols})
		}
	}
	return out
}

// Forward proxies a gateway request to a peer.
func (m *meshRemote) Forward(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal) {
	m.n.forward(w, r, node, "/mesh/gateway"+path, body, p, true, nil)
}

// Worker reports whether node is a worker of this mesh.
func (m *meshRemote) Worker(node string) bool {
	peer, err := m.n.mesh.Peer(context.Background(), node)
	return err == nil && peer.Role == mesh.RoleWorker
}

// ForwardWith is Forward with a hook on the answer.
func (m *meshRemote) ForwardWith(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal, modify func(*http.Response) error) {
	m.n.forward(w, r, node, "/mesh/gateway"+path, body, p, true, modify)
}

// maxForwardBody matches the receiving side's limit.
const maxForwardBody = 64 << 20

// forward proxies r to peer node at path (below its /mesh/), signed on
// behalf of p, streaming the response (including WebSocket upgrades).
// Mount responses keep their cookies; API responses never set cookies on
// this origin.
func (n *Node) forward(w http.ResponseWriter, r *http.Request, node, path string, body []byte, p *auth.Principal, keepCookies bool, modify func(*http.Response) error) {
	if n.mesh.IsWorker() {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "a worker doesn't forward requests")
		return
	}
	peer, err := n.mesh.Peer(r.Context(), node)
	if err != nil || peer.RevokedAt != nil || !peer.Reachable() {
		httpx.WriteError(w, http.StatusBadGateway, "node_unavailable", "that node isn't reachable")
		return
	}
	if body == nil && r.Body != nil && r.Body != http.NoBody {
		body, err = io.ReadAll(io.LimitReader(r.Body, maxForwardBody+1))
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "bad_request", "could not read the request body")
			return
		}
		if len(body) > maxForwardBody {
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large to forward")
			return
		}
	}
	onBehalf := p.OnBehalf()
	if peer.Role == mesh.RoleWorker {
		// The worker has no accounts to look the caller up in: say who they
		// are and what they may do. The worker trusts this because it is signed
		// by a member.
		onBehalf = p.Claim()
	}
	// The mesh picks the address (and falls back to the peer's other ones);
	// the proxy only needs a placeholder origin and the path below /mesh/.
	target := &url.URL{Scheme: "http", Host: "mesh.invalid"}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = path
			pr.Out.URL.RawPath = ""
			// The peer trusts our signature, not the caller's credentials:
			// never pass those on.
			for _, h := range []string{"Authorization", "X-Api-Key", "Cookie", "X-Csrf-Token", "Proxy-Authorization"} {
				pr.Out.Header.Del(h)
			}
			for k := range pr.Out.Header {
				if strings.HasPrefix(k, "Llbox-") {
					pr.Out.Header.Del(k)
				}
			}
			if keepCookies {
				// Mount apps' own cookies (not llbox's) still go through.
				for _, c := range r.Cookies() {
					if !strings.HasPrefix(c.Name, "llbox_") {
						pr.Out.AddCookie(c)
					}
				}
			}
			pr.SetXForwarded()
		},
		Transport:     n.mesh.RoundTripper(peer, onBehalf, body, n.meshTransport()),
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			if !keepCookies {
				res.Header.Del("Set-Cookie")
			} else if peer.Role == mesh.RoleWorker {
				dropLlboxCookies(res.Header) // a worker can't touch this node's gateway sessions
			}
			for k := range res.Header {
				if strings.HasPrefix(k, "Llbox-") {
					res.Header.Del(k)
				}
			}
			if modify != nil {
				return modify(res)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			n.Log.Warn("mesh forward failed", "node", peer.Name, "err", err)
			httpx.WriteError(w, http.StatusBadGateway, "node_unavailable", peer.Name+" didn't answer: "+err.Error())
		},
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	rp.ServeHTTP(w, r)
}

// dropLlboxCookies removes Set-Cookie headers for llbox's own cookies
// (llbox_ prefix), keeping the mounted app's.
func dropLlboxCookies(h http.Header) {
	cs := h.Values("Set-Cookie")
	if len(cs) == 0 {
		return
	}
	h.Del("Set-Cookie")
	for _, c := range cs {
		if name, _, _ := strings.Cut(strings.TrimSpace(c), "="); !strings.HasPrefix(strings.ToLower(name), "llbox_") {
			h.Add("Set-Cookie", c)
		}
	}
}

// meshTransport is the HTTP transport for forwarded traffic.
func (n *Node) meshTransport() http.RoundTripper {
	n.meshOnce.Do(func() {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 10 * time.Minute // cold model loads
		n.meshRT = t
	})
	return n.meshRT
}

// forwardAPI proxies an /api/v2/nodes/<node>/… request to that node.
func (n *Node) forwardAPI(w http.ResponseWriter, r *http.Request, node, rest string, p *auth.Principal) {
	if node == n.mesh.ID.ID {
		r.URL.Path, r.URL.RawPath = "/api/v2/"+rest, ""
		n.api.ServeAs(w, r, p)
		return
	}
	n.forward(w, r, node, "/mesh/api/v2/"+rest, nil, p, false, nil)
}

// registerSharedKinds adds the record kinds whose stores are built after
// the mesh (shares need its clock).
func (n *Node) registerSharedKinds() {
	n.mesh.Records.Register(shareKind{n})
	n.mesh.Records.Register(settingKind{n})
	n.shares.OnChange = func(id string) {
		if err := n.mesh.Records.Capture(context.Background(), "share", id); err != nil {
			n.Log.Warn("mesh: capture share", "id", id, "err", err)
		}
	}
}

// isPeerHost lets the safe fetcher reach mesh peers on private networks
// (another node's /s/ links and catalogs).
func (n *Node) isPeerHost(host string) bool {
	peers, err := n.mesh.Peers(context.Background())
	if err != nil {
		return false
	}
	for _, p := range peers {
		if p.RevokedAt != nil {
			continue
		}
		// Every address the peer advertises and every one pinned for it.
		for _, a := range append(append([]string{p.URL}, p.Addresses...), p.Pinned...) {
			if u, err := url.Parse(a); err == nil && u.Hostname() != "" && strings.EqualFold(u.Hostname(), host) {
				return true
			}
		}
	}
	return false
}

func cands0(a []string) string {
	if len(a) == 0 {
		return ""
	}
	return a[0]
}

// meshAPI adapts the mesh for the management API.
type meshAPI struct{ n *Node }

// MeshStatus is GET /api/v2/mesh.
type MeshStatus struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	URL         string      `json:"url"` // the first address
	Addresses   []string    `json:"addresses"`
	Fingerprint string      `json:"fingerprint"`
	Revoked     bool        `json:"revoked,omitempty"`
	Role        string      `json:"role"` // this computer's role: member, or worker
	Self        Descriptor  `json:"self"`
	Peers       []mesh.Peer `json:"peers"`
}

func (m meshAPI) Status(ctx context.Context) (any, error) {
	peers, err := m.n.mesh.Peers(ctx)
	if err != nil {
		return nil, err
	}
	if peers == nil {
		peers = []mesh.Peer{}
	}
	var self Descriptor
	json.Unmarshal(m.n.describe(ctx), &self)
	addrs := m.n.MeshAddresses()
	if addrs == nil {
		addrs = []string{}
	}
	return MeshStatus{
		ID: m.n.mesh.ID.ID, Name: m.n.Config.Node.Name, URL: cands0(addrs), Addresses: addrs,
		Fingerprint: m.n.mesh.ID.Fingerprint(), Revoked: m.n.mesh.Revoked(), Role: m.n.mesh.Role(), Self: self, Peers: peers,
	}, nil
}

func (m meshAPI) Invite(ctx context.Context, accountID string, o mesh.InviteOpts) (string, time.Time, error) {
	return m.n.mesh.InviteWith(ctx, accountID, o)
}

func (m meshAPI) Join(ctx context.Context, code string) (any, error) {
	return m.n.mesh.JoinMesh(ctx, code)
}

func (m meshAPI) Addresses() []string { return m.n.MeshAddresses() }

func (m meshAPI) SetPinned(ctx context.Context, id string, addrs []string) ([]string, error) {
	return m.n.mesh.SetPinned(ctx, id, addrs)
}

func (m meshAPI) Remove(ctx context.Context, id string) error { return m.n.mesh.Remove(ctx, id) }

func (m meshAPI) Forward(w http.ResponseWriter, r *http.Request, node, rest string, p *auth.Principal) {
	m.n.forwardAPI(w, r, node, rest, p)
}

// clientIPOf is the address a request really came from, as the web server
// worked it out (trusted proxies respected).
func clientIPOf(r *http.Request) string {
	if a := httpx.Info(r).ClientIP; a.IsValid() {
		return a.Unmap().String()
	}
	return ""
}
