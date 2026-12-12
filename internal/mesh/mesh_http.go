package mesh

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/amenyxia/llbox/internal/store"
)

// ---- server ---------------------------------------------------------------

// Handler serves /mesh/... on the llbox port.
func (m *Mesh) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mesh/join", m.serveJoin)
	mux.HandleFunc("GET /mesh/sync", m.signedWith(m.verifyAny, true, true, maxControlBody, m.serveSync))
	mux.HandleFunc("POST /mesh/poke", m.signedWith(m.verify, false, true, maxControlBody, m.servePoke))
	mux.HandleFunc("POST /mesh/probe", m.serveProbe)
	mux.HandleFunc("GET /mesh/backup", m.signedWith(m.verify, false, true, 4<<10, m.serveBackup))
	mux.HandleFunc("POST /mesh/reverse", m.signedWith(m.verify, false, true, 4<<10, m.serveReverse))
	mux.HandleFunc(relayPrefix, m.serveRelay)
	mux.HandleFunc("POST "+tunnelPath, m.signedWith(m.verify, false, false, streamBody, m.serveTunnel))
	fwd := m.signedWith(m.verify, false, false, maxForwardBody, func(w http.ResponseWriter, r *http.Request, c *Caller) {
		if m.d.Forward == nil {
			writeErr(w, http.StatusNotFound, "not_found", "forwarding is not available on this node")
			return
		}
		m.d.Forward(w, r, c)
	})
	mux.HandleFunc("/mesh/api/", fwd)
	mux.HandleFunc("/mesh/gateway/", fwd)
	mux.HandleFunc("/mesh/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "no such mesh endpoint")
	})
	return mux
}

type callerKey struct{}

// CallerFrom returns the verified mesh caller of a request, if any.
func CallerFrom(ctx context.Context) *Caller {
	c, _ := ctx.Value(callerKey{}).(*Caller)
	return c
}

// streamBody as maxBody means the request's body is a stream that the
// handler takes over (a tunnel): only the head is verified.
const streamBody = -1

// signedWith verifies the request signature and who the caller is before
// calling h. This is the one place that decides what a caller may do:
//
//   - a worker (a machine that is not fully trusted) may only do what
//     workerOK routes allow: show it is alive (sync, poke). Nothing it sends is
//     ever taken as data, and it can't call this node's API or gateway;
//   - a removed node is refused everywhere, except that allowRevoked routes
//     tell it (signed) that it was removed.
func (m *Mesh) signedWith(v *Verifier, allowRevoked, workerOK bool, maxBody int64, h func(http.ResponseWriter, *http.Request, *Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.Revoked() {
			writeErr(w, http.StatusForbidden, "revoked", "this node was removed from the mesh")
			return
		}
		var c *Caller
		var err error
		if maxBody == streamBody {
			c, _, err = v.VerifyHead(r)
		} else {
			c, _, err = v.Verify(r, maxBody)
		}
		if err != nil {
			m.log.Warn("mesh request rejected", "from", r.Header.Get(HeaderFrom), "path", r.URL.Path, "err", err)
			writeErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
			return
		}
		peer, err := m.Peer(r.Context(), c.Node)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "bad_signature", err.Error())
			return
		}
		c.Role, c.Revoked = peer.Role, peer.RevokedAt != nil
		w.Header().Set(HeaderReach, m.reachHint(peer))
		if c.Revoked && !allowRevoked {
			writeErr(w, http.StatusUnauthorized, "bad_signature", ErrUnknownPeer.Error())
			return
		}
		if c.Role == RoleWorker && !workerOK {
			m.log.Warn("mesh: refused a worker's request", "from", peer.Name, "path", r.URL.Path)
			writeErr(w, http.StatusForbidden, "worker_refused", "workers can't do that")
			return
		}
		if m.d.Now == nil && !c.Revoked {
			m.touchLastSeen(r.Context(), c.Node)
		}
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
		h(w, r, c)
	}
}

// touchLastSeen records that peer id was seen, debounced to at most one
// SQLite write per 30 seconds per peer so hot mesh traffic avoids DB churn.
func (m *Mesh) touchLastSeen(ctx context.Context, peerID string) {
	now := store.Now()
	const debounceMS = 30_000
	if prev, ok := m.lastSeenAt.Load(peerID); ok && now-prev.(int64) < debounceMS {
		return
	}
	m.lastSeenAt.Store(peerID, now)
	_, _ = m.db.ExecContext(ctx, "UPDATE mesh_peers SET last_seen = ? WHERE id = ?", now, peerID)
}

// writeSigned writes a JSON response signed for the request's nonce.
func (m *Mesh) writeSigned(w http.ResponseWriter, r *http.Request, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "encode failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderFrom, m.ID.ID)
	w.Header().Set(HeaderResponseSignature, m.ID.SignResponse(r.Header.Get(HeaderNonce), status, body))
	w.WriteHeader(status)
	w.Write(body)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// syncResponse is a page of changes plus the peer's advertised state.
type syncResponse struct {
	Node       string          `json:"node"`
	Records    []Record        `json:"records"`
	Next       int64           `json:"next"`
	More       bool            `json:"more"`
	Descriptor json.RawMessage `json:"descriptor,omitempty"`
	// Shared state (gossip.go): every counter and hourly rollup this node
	// holds, any node's, paged by a cursor of its own (cs, rs).
	Counters []CounterRow `json:"counters,omitempty"`
	CNext    int64        `json:"cnext,omitempty"`
	Rollups  []Rollup     `json:"rollups,omitempty"`
	RNext    int64        `json:"rnext,omitempty"`
	// Origins says, per node, how fresh its counters are here (Unix ms);
	// sent with the last page.
	Origins map[string]int64 `json:"origins,omitempty"`
}

func (m *Mesh) serveSync(w http.ResponseWriter, r *http.Request, c *Caller) {
	ctx := r.Context()
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	resp := syncResponse{Node: m.ID.ID, Records: []Record{}, Next: since}
	switch {
	case c.Revoked:
		// The caller was removed from the mesh. Tell it so, and nothing
		// else: just its own (revoked) membership record.
		if rec, err := m.Records.get(ctx, "peer", c.Node); err == nil && rec != nil {
			resp.Records = append(resp.Records, *rec)
		}
		m.writeSigned(w, r, http.StatusOK, resp)
		return
	case m.IsWorker():
		// A worker holds nothing to replicate. The only thing it tells its
		// members is its own entry in the member list: its name and where
		// to reach it. (Another worker is told nothing.)
		if c.Role != RoleWorker {
			recs, next, err := m.Records.Since(ctx, since, syncBatch)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "sync failed")
				return
			}
			resp.Next, resp.More = next, len(recs) == syncBatch
			resp.Records = append(ownPeerRecord(recs, m.ID.ID), ownBackup(recs, m.ID.ID)...)
		}
	default:
		// A batch stays within what a peer reads in one go (the shared
		// library can hold large recipes).
		recs, next, big, err := m.Records.SinceBytes(ctx, since, syncBatch, syncBytes)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "sync failed")
			return
		}
		resp.Next, resp.More = next, big || len(recs) == syncBatch
		if c.Role == RoleWorker {
			// A worker learns who the members are and nothing more: no
			// accounts, keys, limits, shares, settings, usage.
			recs = onlyPeers(recs)
		}
		if recs != nil {
			resp.Records = recs
		}
		if c.Role != RoleWorker {
			m.fillGossip(ctx, r, c, &resp)
		}
	}
	if r.URL.Query().Get("full") == "1" || !resp.More {
		// Members don't tell a worker about themselves beyond who they are.
		if !(c.Role == RoleWorker && !m.IsWorker()) {
			var d json.RawMessage
			if m.d.Describe != nil {
				d = m.d.Describe(ctx)
			}
			if m.IsWorker() { // workers don't relay: no reach list
				resp.Descriptor = d
			} else {
				resp.Descriptor = m.withReach(ctx, d)
			}
		}
	}
	m.writeSigned(w, r, http.StatusOK, resp)
}

// ownPeerRecord keeps the record a node wrote about itself, if any.
func ownPeerRecord(recs []Record, self string) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == "peer" && r.ID == self && r.Origin == self && !r.Deleted {
			out = append(out, r)
		}
	}
	return out
}

// onlyPeers keeps the membership records.
func onlyPeers(recs []Record) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == "peer" {
			out = append(out, r)
		}
	}
	return out
}

func (m *Mesh) servePoke(w http.ResponseWriter, r *http.Request, c *Caller) {
	select {
	case m.poke <- c.Node:
	default:
	}
	m.writeSigned(w, r, http.StatusOK, map[string]bool{"ok": true})
}

// ---- client ---------------------------------------------------------------

// RemoteError is a non-2xx answer from a peer.
type RemoteError struct {
	Status  int
	Code    string
	Message string
}

func (e *RemoteError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "peer answered " + strconv.Itoa(e.Status)
}

func remoteError(status int, data []byte) error {
	var env struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	json.Unmarshal(data, &env)
	return &RemoteError{Status: status, Code: env.Error.Code, Message: env.Error.Message}
}
