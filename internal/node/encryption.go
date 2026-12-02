package node

import (
	"context"
	"net/http"
	"net/netip"
	"path"
	"strings"

	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/netaddr"
)

// MeshEncryption is what this computer asks of mesh connections: required
// (a plain request from the internet is refused) or optional. It can change
// while the node runs, and only ever from this computer.
func (n *Node) MeshEncryption() string {
	if m := n.meshEnc.Load(); m != nil {
		return *m
	}
	return config.EncryptionRequired
}

// SetMeshEncryption writes mesh.encryption to config.yaml and applies it to
// the very next request.
func (n *Node) SetMeshEncryption(_ context.Context, mode string) error {
	if err := config.Set(n.Layout.Config, []string{"mesh", "encryption"}, mode); err != nil {
		return err
	}
	n.meshEnc.Store(&mode)
	n.Log.Info("mesh encryption requirement changed", "mode", mode)
	return nil
}

// EncryptionRefusal is what a plain mesh request from the internet is told.
const EncryptionRefusal = "This computer only accepts encrypted connections from the internet."

// encryptionGate is the llbox port's rule about encryption:
//   - over TLS only /mesh/ and /health are served: the web interface, API,
//     MCP and share links never go over the self-signed link, so a browser
//     is never asked to trust it;
//   - a plain /mesh/ request whose TCP peer is a public address is refused
//     while mesh.encryption is required, unless a trusted reverse proxy
//     says the client used HTTPS (httpx honours that header from trusted
//     proxies only).
func (n *Node) encryptionGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			if !meshOrHealth(r) {
				refuseWith(w, r, "This encrypted port only carries the links between your computers.")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if isMeshPath(r) && n.MeshEncryption() == config.EncryptionRequired &&
			tcpPeerPublic(r) && httpx.Info(r).Scheme != "https" {
			httpx.WriteError(w, http.StatusForbidden, "encryption_required", EncryptionRefusal)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isMeshPath(r *http.Request) bool {
	return strings.HasPrefix(path.Clean("/"+r.URL.Path), "/mesh/")
}

// tcpPeerPublic reports whether the machine at the other end of the
// connection itself (not whoever a proxy says is behind it) is on the
// internet.
func tcpPeerPublic(r *http.Request) bool {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return true // can't tell: treat as exposed
	}
	return netaddr.IsPublicIP(ap.Addr())
}
