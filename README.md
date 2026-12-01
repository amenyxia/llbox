# llbox

Self-hosted manager for local AI engines and services: install and build
engines from shareable recipes, run models and apps on demand, and serve them
through one gateway with accounts, API keys, and limits.

> **Status: early development.** Recipes and installs, models and profiles,
> Hugging Face downloads, scheduling, the gateway with keys and limits,
> actions and panels, MCP, the web UI, linking computers (mesh), sharing
> and recipe catalogs are in place — see [DESIGN.md](DESIGN.md).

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

## Linking your computers

Nodes owned by one person can be linked so they share accounts, API keys,
limits, share links and the catalog list, and so any node's gateway serves
models running on another (preferring one where the model is already
loaded). Every node-to-node request is signed with the node's ed25519 key;
use HTTPS or a private network (LAN, VPN) for privacy.

1. On each node set the address the others reach it on, in `config.yaml`:
   `mesh: {url: http://10.0.0.5:8470}` (or `network.public_url`).
2. On the first node: **Network → Link a computer → Add** shows a one-time
   code (15 minutes).
3. On the new node: **Network → Link a computer → Join** and paste it. The
   new node adopts the group's accounts and keys (its own are replaced).

Removing a node revokes its key everywhere. API calls can target another
node with `/api/v2/nodes/<node-id>/…`.

## Sharing and catalogs

- **Share code:** Engines or Models → **Share** gives a pasteable code (or
  YAML) of a recipe and its model settings, with secrets and local paths
  removed. **Catalog → Import** accepts a code, YAML, an https URL or a share
  link, and always shows the trust review before installing.
- **Share links:** `https://<node>/s/<token>` — temporary (default 24 h),
  revocable, optionally download-limited; set `network.public_url` on the
  node people should fetch from.
- **Catalogs:** a catalog is an `index.yaml` URL listing recipes (with
  sha256 pins). This repository's [`catalog/`](catalog/) is one; add
  catalogs under Settings → Catalogs, or bake a default into your build with
  `LLBOX_CATALOG_URL=… scripts/build.sh`.

## Commands

```text
llbox [serve]            run the node
llbox install            install as a service (--user default on Linux/macOS; --system runs as the
                         installing user, override with --run-as; Windows is always system)
llbox uninstall          remove the service (--purge also deletes data)
llbox doctor [--fix]     check data dir, config, ports, database, service, exposure
llbox init               first-time setup: name, address other computers use, web access
                         (asks questions on a terminal; flags for scripts)
llbox status [--json]    this node, linked computers, loaded models, running tasks
llbox link invite        make a one-time code for another computer
llbox link join CODE     join the computers behind a code
llbox link list|remove   see or remove linked computers
llbox ui [on|local|off]  show or set who can open the web interface
llbox setup-code         print a fresh first-run setup code
llbox reset-password U   reset an account's password (needs access to the data dir)
llbox mcp                MCP over stdio for desktop AI clients ($LLBOX_API_KEY)
llbox version
```

## Managing from a terminal

Everything basic works without the web interface, including over SSH:

```sh
llbox init                      # name, address, web access (flags: --name --address --ui --yes ...)
llbox status                    # is it up, who is linked, what is loaded
llbox link invite               # on the first computer: prints a code
llbox link join <code>          # on the second computer
llbox ui off                    # turn the web interface off on this computer
```

A running node listens on a control socket, `control.sock` in its data
folder (mode 0600; only the owner of that folder can use it). `status`,
`link` and `ui` talk to it as the owner, and show up in the activity log as
"console". If the node isn't running they say so. The data folder path must
be short enough for a Unix socket (about 100 characters).

Web interface modes (`ui.mode` in `config.yaml`, or `llbox ui`): `on` is the
default, `local` answers only requests made from this computer (a reverse
proxy in front doesn't count), `off` serves no web interface or management
API on the network. Linking with other computers, `/health` and share links
work in every mode, and a node with the interface off can still be managed
from any linked computer or from its own console.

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
