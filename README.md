# llbox

Self-hosted manager for local AI engines and services: install and build
engines from shareable recipes, run models and apps on demand, and serve them
through one gateway with accounts, API keys, and limits.

> **Status: early development.** Recipes and installs, models and profiles,
> Hugging Face downloads, scheduling, the gateway with keys and limits,
> actions and panels, MCP and the web UI are in place; linking nodes
> (mesh) and the shared recipe catalog come next — see [DESIGN.md](DESIGN.md).

## Quick start

```sh
scripts/build.sh           # builds the web UI, then ./llbox
./llbox                    # runs the node; prints a one-time setup code
```

(`go build ./cmd/llbox` also works: the built UI is committed in
`internal/webui/dist`.)

Open <http://127.0.0.1:8470>, enter the setup code, and create the owner
account.

| Port | Default          | Serves                                   |
|------|------------------|------------------------------------------|
| llbox   | `127.0.0.1:8470` | admin UI, management API (`/api/v2`), MCP, mesh |
| gateway | `127.0.0.1:8471` | model routes (`/v1`, `/anthropic`) and mounts |

Both bind to loopback until you change `config.yaml` in the data directory.
To expose llbox publicly, put it behind an HTTPS reverse proxy and list the
proxy in `network.trusted_proxies`.

## Commands

```text
llbox [serve]            run the node
llbox install            install as a service (--user default on Linux/macOS; --system runs as the
                         installing user, override with --run-as; Windows is always system)
llbox uninstall          remove the service (--purge also deletes data)
llbox doctor [--fix]     check data dir, config, ports, database, service, exposure
llbox setup-code         print a fresh first-run setup code
llbox reset-password U   reset an account's password (needs access to the data dir)
llbox mcp                MCP over stdio for desktop AI clients ($LLBOX_API_KEY)
llbox version
```

Data directory (`--data-dir` or `$LLBOX_DATA_DIR` override):

| OS      | per-user                                 | system                         |
|---------|------------------------------------------|--------------------------------|
| Linux   | `~/.local/share/llbox`                   | `/var/lib/llbox`               |
| macOS   | `~/Library/Application Support/llbox`    | `/Library/Application Support/llbox` |
| Windows | `%LOCALAPPDATA%\llbox`                   | `%ProgramData%\llbox`          |

## Development

```sh
cd web && LLBOX_DEV_TARGET=http://127.0.0.1:8470 npx vite   # UI with live reload

go test -race ./...
for os in linux darwin windows; do for arch in amd64 arm64; do
  GOOS=$os GOARCH=$arch go build -o /dev/null ./cmd/llbox; done; done
```
