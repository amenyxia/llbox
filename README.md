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
- **Multi-engine & non-LLM services:** Built-in recipes for `llama.cpp`, `vLLM`, `SGLang`, `KTransformers`, `ComfyUI`, `Unsloth Studio`, and custom shareable recipes.
- **Models, presets & layers:** Manage models by tag, edit per-model settings or raw `.ini` presets with per-engine preset switching, and download directly from Hugging Face.
- **Unified gateway & MCP:** OpenAI (`/v1/*`) and Anthropic (`/anthropic/*`) endpoints, custom API key prefixes, rate/spend limits, Activity Stats charts, and built-in Streamable HTTP + stdio MCP (`llbox mcp`).
- **Multi-computer mesh:** Link your own computers (and untrusted worker nodes) with Ed25519-signed requests, automatic LAN/VPN failover, and live 0-downtime binary hotswap.
- **Simple by default:** Starts with just the basics; personal and server-wide advanced toggles live in **Settings → Features**, and full in-app docs live under **Docs**.

See [DESIGN.md](DESIGN.md) for the full architecture.

## Screenshots

<table>
  <tr>
    <td width="50%">
      <strong>Overview &amp; Live Telemetry</strong><br>
      <img src="docs/assets/screenshot-home.png" alt="llbox Overview with GPU/CPU telemetry, scheduler budget, and active workloads">
    </td>
    <td width="50%">
      <strong>Models &amp; Per-Engine Presets</strong><br>
      <img src="docs/assets/screenshot-models.png" alt="llbox Models and per-engine .ini presets with one-click switching">
    </td>
  </tr>
  <tr>
    <td width="50%">
      <strong>Activity → Stats</strong><br>
      <img src="docs/assets/screenshot-stats.png" alt="llbox Activity Stats with hourly token/request charts and per-model throughput breakdown">
    </td>
    <td width="50%">
      <strong>Settings → Features (Simple vs. Advanced)</strong><br>
      <img src="docs/assets/screenshot-features.png" alt="llbox Settings Features split into Your view and Server-wide toggles">
    </td>
  </tr>
</table>

## Quick start

### Prebuilt binary (Linux / macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/amenyxia/llbox/main/scripts/install.sh | bash
llbox                      # runs the node; prints a one-time setup code
```

### Build from source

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

1. Tell each computer the addresses the others reach it on, with
   **Network → This computer → Edit addresses**, `llbox init`, or
   `llbox addresses set 192.168.1.20 my-vpn-name`. Put the address that
   works at home first, then any VPN or public address for when it's away:
   `mesh: {addresses: [http://192.168.1.20:8470, http://10.8.0.3:8470]}` in
   `config.yaml` (the older single `mesh.url` still works). A bare IP or
   name gets llbox's port. Changes apply at once, without a restart.
2. On the first node: **Network → Link a computer** (or `llbox link invite`)
   makes one line to paste on the new machine (valid 15 minutes, works once):

       llbox join <code>

   It is the same line for one of your own computers and for a worker. You
   can give the new computer a name, an address and (for your own computers)
   whether its web page is on, only on that computer, or off. The code
   carries the first computer's addresses; the new one tries them in order.
3. On the new machine, paste the line. That's all. `llbox join` writes the
   settings from the code (name, link port, web page, addresses), installs
   llbox as a background service, starts it and links. Add `--foreground` to
   run llbox in that window instead of installing a service (Ctrl-C stops
   it), `--yes` to skip the questions, `--data-dir DIR` to keep its data
   elsewhere. A computer of yours adopts the group's accounts, keys and
   settings; its own accounts are replaced (it says so first and asks), and
   its models and engines stay. A computer that is already linked is refused,
   with how to unlink it. For a computer that is already running,
   **Network → Link a computer → Join** (or `llbox link join <code>`) does
   only the linking.

Each computer remembers which address works for each of the others and
switches to the next one if it stops answering. Every five minutes it
quietly tries the earlier addresses again, so a laptop goes back to the home
network address when it gets home. Only an address that answers with the
other computer's own signature is used, so a wrong computer at an old
address is ignored. Reaching is one way: A reaching B says nothing about B
reaching A.

### What's shared between your computers

Linked computers share accounts, API keys and their limits, prices (Settings → Pricing), share links and the catalog list. They also share *numbers*: every computer keeps everyone's usage counts and hourly request summaries, so Access → Usage shows the whole group and still has a computer's numbers when it is offline ("offline — as of 2 hours ago"). Usage limits count all computers together. Raw request history, models, files and logs stay on the computer they belong to. A computer that is offline is listed with "Offline since …" and what it last said it had; llbox never sends requests to it based on that. Workers are different: they get and give no usage numbers, and the computer that served their traffic counts it.

### Your recipes and .ini files are shared

Recipes you write or import (**Catalog → New recipe**, or **Import → Add to
your recipes**) and `models.ini` files you keep in the shared library
(**Models → Import / export**, "Keep a copy in the shared library") are one
copy for all your linked computers. Add, edit or delete one anywhere and it
happens everywhere; they show under "Your recipes" on the Catalog and "Shared
model files" on the Models page. Using them is still per computer: you
install an engine from a recipe on each computer you want it on, and a
computer gets models from a shared `.ini` by importing it there. An engine
keeps the exact recipe it was installed from; when the shared recipe is
edited, the engine shows "Your recipe was edited" and you choose when to
update it. Workers don't get the library. Recipes from the built-in list and
from catalogs aren't copied into it: they are available everywhere already.
Each file can be up to 256 KB, with up to 500 recipes and 500 `.ini` files.

### Workers

A **worker** is a machine you don't fully trust, such as a rented VPS or GPU
box. It runs recipes and models for you without ever getting access to your
things in return.

Add one from **Network → Link a computer → A worker**: give it a name and,
if you know it, the address your computers use to reach it (leave that empty
to use the address it connects from). You get one line to paste on the worker:

    llbox join <code>

That is all. The worker sets itself up (no web interface, link port open,
that name), installs llbox as a background service, starts it and links. If
your computers can't reach it afterwards, you're told in plain words what to
open ("open port 8470 in your provider's firewall"). Add `--foreground` to run
llbox in that window instead of installing a service (Ctrl-C stops it). The
same line comes from `llbox link invite --worker [--name N] [--address A]`.
`llbox init --worker` also offers a worker setup by hand (then `llbox link join <code>`).

- A worker learns only the list of your computers (names, keys, addresses).
  No accounts, keys, limits, shares or settings are copied to it, and its own
  files and installs are not touched.
- It runs only the link port: no web interface, no management API, no MCP, no
  model gateway. `llbox ui on` is refused on it. Its local console still
  works, and `llbox status` shows it is a worker and for whom.
- Your computers ignore everything a worker sends except that it is alive and
  what it calls itself and where it can be reached (`llbox addresses set` on
  the worker reaches them), and refuse its API and gateway calls. Workers never
  forward to anyone. A model or app your own computers serve is never sent to a
  worker; workers get only what none of them has. A worker's web app is served
  only on its own subdomain (set a base domain in Settings).
- You manage it from any of your computers (Network, or
  `/api/v2/nodes/<worker>/...`) with your own capabilities; its history shows
  `<computer>/<user>`. Clients use its models through your computers, which
  check the key, enforce its limits and count the usage.
- Removing a worker (`llbox link remove`) revokes it; it notices, forgets the
  member list and is an ordinary unlinked computer again (web interface still
  off; `llbox ui on` turns it back on). Its installs and models stay. A
  fresh code lifts the removal: a removed computer or worker joins again with
  a new code (`llbox join <new code>`).

### Backups, and replacing a computer

Every computer keeps a small backup of its own configuration and every other
computer keeps a copy, so a dead drive loses nothing. The backup holds the
model settings and their layers and profiles, what each engine was installed
from (its recipe and your choices; not the files), panel layouts, the loading
rules and groups, and the config file without anything that looks like a
secret. It never holds passwords, tokens, API keys, accounts, models,
downloaded files, logs, request history or usage. It is made when something
changes (a minute after, at most) and at least once a day, and a copy kept
here is never applied here. If one is past 20 MB it isn't kept, and the card
says "Backup too big". A worker's backup is kept by your computers too; a
worker is never sent anyone's backup.

Each card on **Network** says "Backed up 5 minutes ago (1.2 MB)" and has
**Download backup** (the raw bundle: a gzip file of JSON you can read) for
anyone who may manage the network. `llbox link list` shows the same.

When a computer is gone for good, open its card (it has to be offline) and
choose **Replace this computer**, or run `llbox link replace <computer>`. You
get a line like the one above. On the new machine:

    llbox join <code>

The new computer takes over the old one's name, model prefix and role
(a worker is replaced by a worker). Its settings come back from the last
backup: model settings, panel layouts, rules, a few config settings, and each
engine is installed again from its saved recipe and choices, as tasks you can
watch in Activity. Models download again the first time they're needed. When
it's done you're told in plain words what was restored, what needs you
(for example, "Set your Hugging Face token again"; passwords and tokens are
never in a backup) and what was left alone (where the old computer listened,
its files). The old computer is removed as soon as the new one joins and can't
come back with its old identity; a fresh code would be needed. If no backup
was kept you can still replace it **without restoring**
(`llbox link replace <computer> --without-restore`): the new computer takes
over the name and prefix and starts empty.

If a computer's own addresses don't work from where you are (say, a VPN
address only your computer can use), choose others for just that computer:
**Network → the computer's card → Advanced → Reach it at…**, or
`llbox link pin workshop 10.8.0.3` (`llbox link pin workshop --clear` goes
back to the addresses it gives). Nothing else is affected.

**If only one of two computers can reach the other, that's enough.** A
laptop at home behind a router can reach your server, but the server can't
reach the laptop. The laptop then keeps one connection open to the server, and
the server sends its requests back through it: syncing, managing the laptop
from the server, and using its models all work both ways. It's the same
encryption and the same signed requests as any other link. A worker with no
address your computers can use does the same, so it needs no open port
(opening port 8470 is still faster). And a worker that can't reach your
computer at home (but is reachable itself) gets a connection opened to it by
your computer, so it still learns about changes and removal. The computer's card says "It connects to
this computer" while this is in use.

**Two computers that can't reach each other can still use a third.** If your
laptop and your server at work both link to your home computer, the laptop
reaches the server through it, with no setup: your computers pass each
other's requests along (at most two computers in between; a worker is never
one of them). Each request is still signed by the computer that made it and
checked by the one it is for, so the one in the middle can't read or change
more than any linked computer already could. The card says "Reached through
home" while this is in use.

**Encryption.** Links across the internet are encrypted for you, with
nothing to set up: llbox makes its own certificate from the computer's key,
and the other computer checks it against the key it learned when you linked
them (no domain names, no certificate files). On your home network or a VPN
(Tailscale and the like) the link stays plain, because those are already
private. Each computer's card has **Advanced → Encryption**: *Automatic*
(the default), *Always encrypted*, or *Never encrypted*; the last asks you to
confirm when the other computer is on the internet, and
`llbox link encryption workshop auto|always|off` does the same. By default a
computer also turns away unencrypted link requests that come from the
internet (a reverse proxy on the same computer that ends HTTPS counts as
safe); `llbox link encryption --this-computer optional` lifts that, and can
only be run on that computer itself, never from another one. Because both
ends have to agree, turning a link *off* needs both ends to allow it.
`llbox doctor` lists any link left unencrypted across the internet.

**Public address.** One setting for the whole group (**Network → Public
address**, replicated to every linked computer) is the internet-facing
address people outside use for share links. Any linked computer can answer
a share link, so it is usually your one internet-facing computer. A
computer's own `network.public_url` in `config.yaml` overrides it for share
links made on that computer; with neither, links use the address the
request came in on.

Removing a node revokes its key everywhere. API calls can target another
node with `/api/v2/nodes/<node-id>/…`.

### Choosing a computer: prefixes and key model patterns

Every linked computer has a short **prefix** (`d` for the desktop, `m` for
the Mac). It starts as the first letter of the computer's name, made unique
(`d`, then `de`, `des`, …), and you can change it on the computer's card in
**Network** or with `llbox link prefix desktop d`. A computer can change its
own and its workers' prefixes; another computer's is changed on that
computer. A computer that isn't linked has none.

An app asks for `d:qwen3:8b` to use that computer only: there is no
fallback, and you get "desktop is offline" if it is down. The computer runs
`qwen3:8b`. Only a known prefix counts, so `qwen3:8b` and other Ollama-style
`name:tag` names keep working. A plain name (`qwen3:8b`) means any computer
that has it: one that already has it loaded, then the least busy, and your own
computers before workers.

What an API key may use is set by its **model patterns**:

| Pattern | Means |
| --- | --- |
| `*` | every model |
| `qwen*` | a glob: every model starting with `qwen` |
| `re:^qwen3-(8\|14)b$` | a regular expression (anchored; no `re:` means glob) |
| `d:qwen*` | that pattern, only on the computer whose prefix is `d` |
| *(none)* | no models |

A key that can't use a computer (its **nodes** setting) never reaches it,
even as a fallback. Turn off **Let apps pick which computer runs the model**
(`choose_computer`) and a key can only use plain names, with automatic
failover. `GET /v1/models` lists exactly what the key can ask for: each
plain name that some computer it may use has, plus `<prefix>:<model>` for
each of those computers. The key form shows that list as you type.

## Optional features and cost estimates

llbox starts with just the basics. **Settings → Your features** switches on
the rest: costs & pricing, limits & spend caps, macros in settings, linking
computers (the Network page), workers, panel editing and raw engine flags.
The switches are yours (every person has their own, the same on all your
computers). A feature that is off only hides its screens, and one you already
use stays visible. New accounts, including the first owner on the setup page,
choose Basic or Advanced; `llbox init` asks the same question
(`--features basic|advanced`) and pre-selects it on the setup page.
`llbox features [name on|off] [--account NAME]` does it from a terminal.

With costs on, tell llbox what each computer costs per hour (a rented price,
or watts × your electricity price: Settings → Pricing, the computer's card in
Network, or `llbox cost <computer> 0.50/h` / `--watts 450 --kwh 0.30`).
llbox then estimates a model's cost per million tokens from its measured
speed (or a benchmark from the prompt tester), offers it as the price ("Use
estimate"), and the Usage page shows estimated and running costs. Prices are
per computer (each computer's prices are saved on their own, so two people
editing two computers never overwrite each other). Estimates assume one
request at a time.

**Cheapest or fastest computer.** With costs on, an app can add a suffix to a
plain model name: `qwen3:8b:cheap` goes to the computer with the lowest price
for that model (its own price, else the cost estimate), even if the model has
to load there first; `qwen3:8b:fast` goes to the highest measured speed,
weighed by how busy each computer is. If that computer can't answer, the next
best one does. The suffix is never listed in `/v1/models`, doesn't combine
with a computer prefix, and with costs off it is simply ignored.

## Preferences that follow you

Your theme, the tab you last had open on each page, list choices and the page
you were last on are saved with your account and shared by your linked
computers. Sign in on another computer or browser and llbox opens dark (or
light) on the page you left, on the same computer you were managing if it is
still online. A link someone sends you always opens where it points.

## Sharing and catalogs

- **Share code:** Engines or Models → **Share** gives a pasteable code (or
  YAML) of a recipe and its model settings, with secrets and local paths
  removed. **Catalog → Import** accepts a code, YAML, an https URL or a share
  link, and always shows the trust review before installing.
- **Share links:** `https://<node>/s/<token>` — temporary (default 24 h),
  revocable, optionally download-limited; set the public address under
  Network (or `network.public_url` on the node people should fetch from).
- **Catalogs:** a catalog is an `index.yaml` URL listing recipes (with
  sha256 pins). This repository's [`catalog/`](catalog/) is one; add
  catalogs under Settings → Catalogs. `scripts/build.sh` makes this
  repository's catalog the default; `LLBOX_CATALOG_URL=… scripts/build.sh`
  picks another (empty = none).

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
llbox link invite        make the one line to run on a new machine (--worker, --name N, --address A, --port P, --ui on|local|off)
llbox join CODE          set this machine up from a code and link it: your own computer or a worker
                         (--foreground, --user|--system, --run-as USER: needed with --system when logged in as root)
                         (--foreground to run it in this window, --yes, --data-dir DIR)
llbox link replace C     make the line for a machine that replaces the offline computer C (--without-restore)
llbox link join CODE     link a computer that is already running to the computers behind a code
llbox link list|remove   see (with each one's backup) or remove linked computers
llbox link pin C ADDR... choose the addresses to reach computer C at (--clear to undo)
llbox link prefix C P    set the model prefix of computer C (this one, or a worker) to P
llbox link encryption C auto|always|off   how this computer talks to C (--this-computer required|optional: what it accepts from the internet)
llbox addresses [set A...|clear]  show or set the addresses other computers use for this one
llbox features [N on|off] show or turn an account's optional features on or off (--account NAME, default the owner)
llbox cost C 0.50/h      set what computer C costs per hour (--watts N --kwh P for your own hardware, --clear)
llbox ui [on|local|off]  show or set who can open the web interface
llbox setup-code         print a fresh first-run setup code
llbox reset-password U   reset an account's password (needs access to the data dir)
llbox mcp                MCP over stdio for desktop AI clients ($LLBOX_API_KEY, $LLBOX_URL)
llbox version
```

## Managing from a terminal

Everything basic works without the web interface, including over SSH:

```sh
llbox init                      # name, address, web access (flags: --name --address --ui --yes ...)
llbox status                    # is it up, who is linked, what is loaded
llbox link invite               # on the first computer: prints a line to run on the new machine
llbox join <code>               # on the new machine: sets itself up and links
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

cd web && npm test && cd ..                                 # UI unit tests (Vitest)
go test -race ./...
for os in linux darwin windows; do for arch in amd64 arm64; do
  GOOS=$os GOARCH=$arch go build -o /dev/null ./cmd/llbox; done; done
```

## License

[MIT](LICENSE)
