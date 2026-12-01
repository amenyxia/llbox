package node

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/httpx"
)

// ControlSocketName is the control socket's file name inside the data dir.
const ControlSocketName = "control.sock"

// maxSocketPath is a safe bound for sun_path (104 bytes on macOS, 108 on
// Linux, including the terminating NUL).
const maxSocketPath = 100

// ControlSocketPath is where a node for dataDir listens for console commands.
func ControlSocketPath(dataDir string) string { return filepath.Join(dataDir, ControlSocketName) }

// startControl opens the control socket and serves the console API on it.
// It returns nil, nil when the socket can't be used (the node runs without
// it and says why in the log).
func (n *Node) startControl() (*http.Server, net.Listener, error) {
	sock := ControlSocketPath(n.Layout.Dir)
	if len(sock) > maxSocketPath {
		n.Log.Warn("control socket disabled: the data directory path is too long for a Unix socket; `llbox status` and friends won't work. Use a shorter --data-dir",
			"path", sock, "max", maxSocketPath)
		return nil, nil, nil
	}
	// We hold the data-dir lock, so any leftover file is from a crashed run.
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, nil, err
	}
	// On Windows (AF_UNIX works on 10+) chmod does nothing; the data
	// directory's ACL is what keeps other users out of it.
	if err := os.Chmod(sock, 0o600); err != nil && !strings.Contains(err.Error(), "not supported") {
		ln.Close()
		os.Remove(sock)
		return nil, nil, err
	}

	// Only the management API: no web UI, /mcp, /mesh, share links.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/", n.api.ServeConsole)
	h := httpx.Chain(mux,
		httpx.WithRequestInfo(httpx.NewClientIP(nil), "console"),
		httpx.WithHistory(n.history, nil),
	)
	srv := httpx.NewServer(sock, h, httpx.ServerOptions{
		ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second,
	})
	return srv, ln, nil
}
