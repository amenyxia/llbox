<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/logo-light.svg">
    <img alt="llbox — local AI engine & gateway manager" src="docs/assets/logo-dark.svg" width="380">
  </picture>
</p>

Self-hosted, single-binary manager for local AI engines and services: install
and build engines from shareable recipes, run models and web apps on demand,
and serve them across one or more machines through a unified gateway with
accounts, API keys, usage stats, and MCP.

## Highlights

- **Single static binary:** Go backend + embedded React UI + pure-Go SQLite (no CGO, no Docker required).
- **Multi-engine & non-LLM services:** 19 built-in recipes (`llama.cpp`, `ik_llama.cpp`, `strix-llama.cpp`, `Basalt`, `PolyStrata`, `Gufo`, `vLLM`, `SGLang`, `MLX`, `oMLX`, `KTransformers`, `TabbyAPI`, `whisper.cpp`, `Speaches`, `Kokoro-FastAPI`, `ComfyUI`, `Unsloth Studio`, `Open WebUI`, `SillyTavern`) with automatic hardware compatibility filtering, optional in-process model switching (`lifecycle.mode: shared`), and custom shareable recipes.
- **Models, presets & layers:** Manage models by tag, edit per-model settings or raw `.ini` presets with per-engine preset switching, and download directly from Hugging Face.
- **Unified gateway & MCP:** OpenAI (`/v1/*`) and Anthropic (`/anthropic/*`) endpoints, custom API key prefixes, rate/spend limits, Activity Stats charts, and built-in Streamable HTTP + stdio MCP (`llbox mcp`).
- **Multi-computer mesh:** Link your own computers (and untrusted worker nodes) with Ed25519-signed requests, automatic LAN/VPN failover, automatic backups, and live zero-downtime binary hotswap.
- **Simple by default:** Starts with just the basics; personal and server-wide advanced toggles live in **Settings → Features**, and full in-app docs live under **Docs**.

## Screenshots

### Overview & Live Telemetry
![llbox Overview with GPU/CPU telemetry, scheduler budget, and active workloads](docs/assets/screenshot-home.png)

### Models & Per-Engine Presets
![llbox Models and per-engine .ini presets with one-click switching](docs/assets/screenshot-models.png)

### Activity → Stats
![llbox Activity Stats with hourly token/request charts and per-model throughput breakdown](docs/assets/screenshot-stats.png)

### Settings → Features (Simple vs. Advanced)
![llbox Settings Features split into Your view and Server-wide toggles](docs/assets/screenshot-features.png)

## Install

### Linux & macOS

```sh
curl -fsSL https://raw.githubusercontent.com/amenyxia/llbox/main/scripts/install.sh | bash
llbox                      # runs the node; prints a one-time setup code
```

To install as a background service (`systemd` on Linux, `launchd` on macOS):

```sh
llbox install
```

### Windows

Download `llbox-windows-amd64.exe` (or `llbox-windows-arm64.exe`) from the [Releases](https://github.com/amenyxia/llbox/releases) page and run it in PowerShell:

```powershell
.\llbox-windows-amd64.exe  # runs the node; prints a one-time setup code
```

To install as a Windows Service (run from an elevated PowerShell):

```powershell
.\llbox-windows-amd64.exe install
```

### Docker

Multi-arch images (`linux/amd64`, `linux/arm64`) are published to GHCR on every release:

```sh
docker run -d --name llbox \
  -p 127.0.0.1:8470:8470 -p 127.0.0.1:8471:8471 \
  -v llbox-data:/data \
  ghcr.io/amenyxia/llbox:latest
```

Or use the included [docker-compose.yml](docker-compose.yml) (includes a commented NVIDIA GPU passthrough block):

```sh
docker compose up -d
```

Run `docker logs llbox` to see the one-time setup code.

### Build from source (all platforms)

Requires Go 1.26+ (and Node.js 20+ only if rebuilding the web UI; the prebuilt UI is embedded in `internal/webui/dist`):

```sh
git clone https://github.com/amenyxia/llbox.git
cd llbox
go build -o llbox ./cmd/llbox   # or scripts/build.sh to rebuild the web UI too
./llbox
```

### First run

Open <http://127.0.0.1:8470>, enter the one-time setup code printed in the terminal, and create the owner account.

| Port | Default | Serves |
| --- | --- | --- |
| llbox | `127.0.0.1:8470` | Admin UI, management API (`/api/v2`), MCP, mesh |
| gateway | `127.0.0.1:8471` | Model routes (`/v1`, `/anthropic`) and mounted web apps |

Both bind to loopback by default. To expose llbox publicly, put it behind an HTTPS reverse proxy and list the proxy in `network.trusted_proxies`.

## Documentation

Full guides live in the **[GitHub Wiki](https://github.com/amenyxia/llbox/wiki)** (and offline inside the app under **Docs**):

| Guide | Covers |
| --- | --- |
| [Overview & Getting Started](https://github.com/amenyxia/llbox/wiki/Overview) | Core concepts, first-run checklist, and keyboard shortcuts |
| [Models & Presets](https://github.com/amenyxia/llbox/wiki/Models-and-Presets) | `.ini` presets, tags & layers, precedence, `env.*`, and routing prefixes/suffixes |
| [Engines & Recipes](https://github.com/amenyxia/llbox/wiki/Engines-and-Recipes) | Installing runners/services, recipe YAML, catalogs, and custom parameter schemas |
| [Files & Downloads](https://github.com/amenyxia/llbox/wiki/Files-and-Downloads) | Hugging Face downloader, folder tree picker, and cross-node file pulls |
| [Access & API Keys](https://github.com/amenyxia/llbox/wiki/Access-and-Keys) | Accounts, scoped API keys, model patterns, rate/spend limits, and usage |
| [Linking, Workers & Backups](https://github.com/amenyxia/llbox/wiki/Linking-Workers-and-Backups) | Multi-computer mesh, untrusted workers, backups, reverse links, relaying, and encryption |
| [Settings & Scheduling](https://github.com/amenyxia/llbox/wiki/Settings-and-Scheduling) | Visual scheduling rules, VRAM budgets, Simple vs. Advanced toggles, and hotswap |
| [API & MCP](https://github.com/amenyxia/llbox/wiki/API-and-MCP) | OpenAI/Anthropic gateway, mounted apps, and Streamable HTTP / stdio MCP |
| [CLI & Terminal Reference](https://github.com/amenyxia/llbox/wiki/CLI-and-Terminal) | Every `llbox` subcommand, `control.sock`, UI modes, data directories, and dev commands |
| [Architecture (`DESIGN.md`)](DESIGN.md) | Full technical design and threat model |

## Development

```sh
cd web && LLBOX_DEV_TARGET=http://127.0.0.1:8470 npx vite   # UI with live reload
cd web && npm test -- --run && cd ..                        # UI unit tests (Vitest)
go test -race ./...                                         # Go tests
```

## License

[MIT](LICENSE)
