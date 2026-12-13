package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/config"
)

// cmdMCP bridges MCP over stdio (what desktop MCP clients launch) to the
// node's /mcp endpoint, so both transports share one implementation and the
// same permission checks.
func cmdMCP(args []string, stdout, stderr io.Writer) int {
	return runMCPBridge(args, os.Stdin, stdout, stderr)
}

func runMCPBridge(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlags("mcp", stderr)
	dataDir := dataDirFlag(fs)
	urlFlag := fs.String("url", "", "llbox URL (default: this node's llbox port from config.yaml)")
	keyFile := fs.String("key-file", "", "file holding the API key (default: $LLBOX_API_KEY)")
	if fs.Parse(args) != nil {
		return 2
	}
	key := strings.TrimSpace(os.Getenv("LLBOX_API_KEY"))
	if *keyFile != "" {
		b, err := os.ReadFile(*keyFile)
		if err != nil {
			fmt.Fprintln(stderr, "llbox mcp:", err)
			return 1
		}
		key = strings.TrimSpace(string(b))
	}
	if key == "" {
		fmt.Fprintln(stderr, "llbox mcp: set LLBOX_API_KEY (or --key-file) to an llbox API key; the tools offered match its permissions")
		return 2
	}
	base := *urlFlag
	if base == "" {
		addr := config.DefaultLlboxAddr
		if c, err := config.Load(filepath.Join(dataDir(), "config.yaml")); err == nil {
			addr = c.Listen.Llbox
		}
		host, port, _ := net.SplitHostPort(addr)
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		base = "http://" + net.JoinHostPort(host, port)
	}
	endpoint := strings.TrimRight(base, "/") + "/mcp"
	client := &http.Client{Timeout: 20 * time.Minute} // loads and benchmarks can be slow

	in := bufio.NewScanner(stdin)
	in.Buffer(make([]byte, 64<<10), 8<<20)
	out := bufio.NewWriter(stdout)
	for in.Scan() {
		line := bytes.TrimSpace(in.Bytes())
		if len(line) == 0 {
			continue
		}
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
			fmt.Fprintln(stderr, "llbox mcp:", err)
			return 1
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := client.Do(req)
		if err != nil {
			fmt.Fprintln(stderr, "llbox mcp: can't reach llbox at", base+":", err)
			writeBridgeError(out, line, "llbox is not reachable at "+base)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
		res.Body.Close()
		trimmed := bytes.TrimSpace(body)
		switch {
		case res.StatusCode == http.StatusAccepted:
			// notification: no response
		case res.StatusCode == http.StatusOK && len(trimmed) > 0 && trimmed[0] == '{':
			out.Write(trimmed)
			out.WriteByte('\n')
		default:
			msg := strings.TrimSpace(string(body))
			if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
				msg = "llbox refused the API key: " + msg
			}
			writeBridgeError(out, line, msg)
		}
		out.Flush()
	}
	if err := in.Err(); err != nil {
		fmt.Fprintln(stderr, "llbox mcp:", err)
		return 1
	}
	return 0
}

// writeBridgeError answers a request (not a notification) with a JSON-RPC error.
func writeBridgeError(w *bufio.Writer, req []byte, msg string) {
	var m struct {
		ID any `json:"id"`
	}
	if json.Unmarshal(req, &m) != nil || m.ID == nil {
		return // unparsable or a notification: nothing to answer
	}
	id, _ := json.Marshal(m.ID)
	msgJSON, _ := json.Marshal(msg)
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":%s}}`+"\n", id, msgJSON)
	w.Flush()
}
