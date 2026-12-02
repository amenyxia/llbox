# llbox — Design (draft v0.8)

## 1. Who it's for

| User | Wants | Must never need to |
|---|---|---|
| **Owner** (you) | Full control of their own nodes: author recipes, tune params, wire rules; help friends by sharing recipes/bundles | Hand-edit shell one-liners per OS |
| **Friend** (zero knowledge) | Pick a model → it runs. Click *Install & Build* → an engine tuned for *their* hardware appears. Test it, see speed | Know what cmake, CUDA arch, `-ngl`, or a quant is |

Design rule: **every power feature has a sane automatic default** and lives
behind "Advanced". Simple/advanced is a UI preference, not a permission.

## 2. Concepts

| Concept | What it is |
|---|---|
| **Node** | One machine running llbox. One owner's nodes form a flat mesh (one trust domain). |
| **Recipe** | Portable YAML describing how to detect, install, build, launch, control, and display an engine or service. The unit of sharing. |
| **Install** | A recipe instantiated on a node with resolved inputs + a lock (commit, inputs, detected hw). Kind `runner` or `service`. |
| **Runner** | Install that serves models through the proxy (llama.cpp, vLLM, …). |
| **Service** | Install that is a standalone app (ComfyUI, Unsloth Studio, …). Not model-routed. |
| **Model** | A configured model on a runner: weights + params. (Replaces INI sections.) |
| **Profile** | Named set of param overrides layered on models (e.g. "tensor split"). Replaces swapping whole .ini files. |
| **Action** | Typed, parameterized operation (HTTP / exec / builtin / sequence). |
| **Panel** | A built-in widget type (TPS, prompt tester, workflow, actions…) placed on an install's page by its recipe. |
| **Rule / Group** | Resource scheduling policy: who can coexist, who evicts whom, how (free vs stop). |
| **Task** | Small, local record of one long-running thing (build, download, action run) with streamed progress. |

## 3. Recipes

One YAML file (optionally a folder with extra files: param catalogs, widget
defs, icons). Expressions use `${{ … }}` (GitHub-Actions-like), evaluated by
**expr-lang/expr** — sandboxed, no I/O, no shell.

### 3.1 Example: llama.cpp

```yaml
recipe: 1
id: llama.cpp
name: llama.cpp
version: 2026.11.1
kind: runner
description: Fast GGUF inference. Built from source for your exact hardware.
homepage: https://github.com/ggml-org/llama.cpp

inputs:
  method:
    type: choice
    label: Install method
    options:
      - { value: build,    label: "Build for this machine (fastest, ~5–15 min)" }
      - { value: prebuilt, label: "Download prebuilt (quick, generic)" }
    default: ${{ tools.cmake && tools.cxx ? 'build' : 'prebuilt' }}
  backend:
    type: choice
    label: Accelerator
    options:
      - { value: cuda,   label: NVIDIA (CUDA),  when: ${{ gpus.any(.vendor == 'nvidia') }} }
      - { value: rocm,   label: AMD (ROCm),     when: ${{ gpus.any(.vendor == 'amd') && sdk.rocm }} }
      - { value: vulkan, label: Vulkan,         when: ${{ sdk.vulkan }} }
      - { value: metal,  label: Apple (Metal),  when: ${{ os == 'darwin' }} }
      - { value: cpu,    label: CPU only }
    default: ${{ first(available) }}          # first option whose `when` holds
  devices:
    type: devices                              # renders a GPU picker from detect.gpus
    label: GPUs to build for
    default: ${{ gpus }}
  native_cpu: { type: bool, label: Optimize for this CPU, default: true, advanced: true }
  ref:        { type: text, label: Git ref, default: master, advanced: true }

requires:
  - check: ${{ inputs.method != 'build' || tools.cmake }}
    fix: Install CMake (https://cmake.org/download) — or choose "Download prebuilt".
  - check: ${{ inputs.backend != 'cuda' || inputs.method != 'build' || sdk.cuda }}
    fix: Install the CUDA Toolkit ${{ gpus.nvidia.max_cuda }} or newer.

source:
  - when: ${{ inputs.method == 'build' }}
    git: { repo: https://github.com/ggml-org/llama.cpp, ref: ${{ inputs.ref }} }
  - when: ${{ inputs.method == 'prebuilt' }}
    release:
      github: ggml-org/llama.cpp
      asset: ${{ match_asset([os, arch, inputs.backend]) }}

install:
  - name: Configure
    when: ${{ inputs.method == 'build' }}
    run:
      - cmake
      - -S .
      - -B build
      - -DCMAKE_BUILD_TYPE=Release
      - { arg: -DGGML_CUDA=ON,   when: ${{ inputs.backend == 'cuda' }} }
      - { arg: "-DCMAKE_CUDA_ARCHITECTURES=${{ join(inputs.devices.map(.cuda_arch), ';') }}",
          when: ${{ inputs.backend == 'cuda' }} }
      - { arg: -DGGML_HIP=ON,    when: ${{ inputs.backend == 'rocm' }} }
      - { arg: -DGGML_VULKAN=ON, when: ${{ inputs.backend == 'vulkan' }} }
      - { arg: -DGGML_NATIVE=OFF, when: ${{ !inputs.native_cpu }} }
  - name: Build
    when: ${{ inputs.method == 'build' }}
    run: [cmake, --build, build, --config, Release, -j, "${{ cpu.threads }}", --target, llama-server]
    progress: { regex: '\[\s*(\d+)%\]' }      # drives the progress bar
update: { reuse: install, pull: true }

binary: ${{ inputs.method == 'build' ? 'build/bin/llama-server' : 'llama-server' }}

launch:
  run: ["${{ binary }}", --host, 127.0.0.1, --port, "${{ port }}"]
  params:
    style: gnu                                # key → --key value, bool → --key
    rename: { model: -m }
  health: { http: "http://127.0.0.1:${{ port }}/health" }
  ready_timeout: 10m

params:
  catalog: params/llama-server.yaml           # curated labels / ranges / basic set
  discover: ["${{ binary }}", --help]         # fill gaps by parsing --help

lifecycle:
  prefer: free                                 # default eviction mode (§7)
  free:                                        # release VRAM, keep process
    http: { method: POST, url: "http://127.0.0.1:${{ port }}/models/unload", json: { model: ${{ model.id }} } }
  stop: { signal: TERM, grace: 10s }

metrics:
  source: llama.cpp                            # reads `timings` → PP/TG tok/s

panels:                                       # install page layout (§6)
  - { widget: tps }
  - { widget: prompt-tester, size: wide }
  - { widget: logs, collapsed: true }
```

### 3.2 Key properties

- **Argv lists, never shell strings.** Conditional args via `{arg, when}`.
  `shell: true` exists as an explicit escape hatch and is flagged in review.
- **Param mapping is Go code** (`style: gnu | single-dash | positional`, `rename`),
  so there are no per-OS shell loops and no Windows variant files.
- **Per-OS differences** are just `when: ${{ os == … }}` on steps/args.
- **Inputs render as a form**: `choice`, `bool`, `number` (slider w/ range),
  `text`, `path`, `devices`, `secret`. Options can be hidden by `when`.
- **Lock** written after install: recipe version + hash, resolved inputs,
  git commit / asset URL + sha, detected hardware snapshot. Rebuild = replay lock.
- **Params catalog** gives friendly editing (label, help, unit, range,
  basic/advanced, group). `discover` parses `--help` so new upstream flags
  still appear (as advanced, raw).
  After an install or update, and the first time the settings editor opens
  without a cached result, llbox runs the engine's `--help` (a runner with a
  params catalog gets `<program> --help`; `params.discover: [...]` says how
  for anything else) inside the install folder, with a plain environment, a
  30 s limit and a 2 MB output cap, parses it, and keeps the result on the
  install, tagged with the program's sha256, so it is only redone when the
  program changes. Flags the curated catalog doesn't cover are merged in as
  advanced ones ("from the engine"), shown with the raw engine flags feature.
  The run has no network: on Linux the program starts in a new network
  namespace (plus a user namespace mapping the current user to itself, unless
  llbox runs as root); on macOS it runs under `sandbox-exec` with
  `(deny network*)`; on Windows there is no simple way, so only the offline
  environment settings apply. If the system refuses to start the sandbox (not
  when the program itself fails), llbox logs it once and runs the program the
  plain way: the engine is something the owner installed and runs with network
  anyway. A run that hits the time limit is killed together with everything it
  started (process group, or `taskkill /T` on Windows).

### 3.3 Hardware detection (`detect` facts, available in every expression)

`os, arch, cpu{model, cores, threads, flags[avx2,avx512,…]}, ram{total}`,
`gpus[{index, vendor, name, vram, cuda_arch, driver}]`,
`sdk{cuda, rocm, vulkan, metal, xcode}` (versions or null),
`tools{git, cmake, cxx, uv, python, ninja}` (paths or null), `disk{free}`.
Sources: nvidia-smi / rocm-smi / vulkaninfo / system_profiler / /proc / PATH.
Cached, re-detectable from the UI.

### 3.4 Sharing

- **Formats:** `.yaml` file · URL (raw GitHub/gist) · **share code** (compressed,
  base64url, pasteable in chat) · push to another node in your own mesh.
- **Bundle:** recipe + (optional) model configs in one export, so
  "here's my Qwen setup" is a single paste.
- **Catalogs:** a catalog is just a raw URL to an index file. Default
  catalog = the owner's GitHub repo (raw `index.yaml`); users can add more URLs.
  Installs track their source → "update available" badge.
- **Temporary share links:** if any node in the mesh has a `public_url`,
  a user with `shares.create` can share a recipe / bundle / model config as
  `https://<public node>/s/<token>`.
  - Content is **snapshotted** at creation (blob + sha256); secrets and local
    absolute paths are stripped.
  - Expires (default 24h), optional max downloads, revocable anytime; token is
    128-bit random, stored hashed. Expired → 410.
  - Share records replicate across the mesh (§15), so a share created on an
    internal node is served by the exposed one.
  - `/s/<token>` is the only unauthenticated content route; rate-limited and
    recorded in the request history. In a browser it shows a small landing page ("paste this
    link into llbox → Import"); llbox's importer accepts the URL directly.
  ```yaml
  catalog: 1
  name: community recipes
  recipes:
    - id: llama.cpp
      version: 2026.11.1
      kind: runner
      description: Fast GGUF inference, built for your hardware.
      url: recipes/llama.cpp/recipe.yaml   # relative to the index URL
      sha256: 9f2c…                          # optional integrity pin
      tags: [gguf, cuda, rocm, vulkan, metal]
  ```
  Multi-file recipes (custom widgets, params catalogs) list their files
  relative to the recipe URL; everything is fetched over plain HTTPS GET.
- **Trust review (mandatory on import):** shows detected hardware, chosen
  inputs, every command/URL that will run, and highlights `shell: true`,
  `sudo`, and non-catalog download hosts. Then **Install & Build**.

## 4. Models & profiles (replaces INI presets)

- Stored structurally (SQLite) per runner: `{id, files[], params{}, profile
  overrides, group, tags, notes}`.
- Layering: `recipe defaults → node global → family → model → profile → request`.
  The editor shows each value's **source layer** ("inherited from global").
- Editor = form generated from the recipe's params catalog; Basic shows ~6
  knobs (context, GPU offload, threads, sampling preset…); Advanced shows all +
  raw args box.
- **INI import/export** kept for llama.cpp `models.ini` compatibility.
- Profiles replace the active.ini symlink: switching profile is a state change,
  not a filesystem trick (works on Windows without dev mode).
- Later: VRAM fit estimate from GGUF metadata (layers, size, ctx, kv type).

### 4.1 One folder, portable settings

The **models folder** is the single place for everything a model needs —
weights, mmproj/draft files, LoRA adapters, chat templates, grammars — in
any subfolders. Settings refer to files by their place in that folder, so
a share code or `models.ini` works on another machine once its files are
downloaded there (from Hugging Face, as the share records) — files
themselves are never shared or copied by llbox.

- **Relative paths everywhere:** a relative path in a model's files or in
  any `path`-type setting (LoRA, chat template file, …) means "inside the
  models folder". Escaping it (`..`) is refused; absolute paths still work
  but are flagged as not portable.
- **Macros:** setting values (global, family, model, profile) and `.ini`
  values may use the recipe syntax `${{ … }}` with a small environment:
  `models` (the models folder), `model.id`, `model.file`, `model.dir`
  (folder of the main file), `install_dir`, and the hardware facts
  (`gpus`, `os`, `ram`, …). Recipes get `models` too. Examples:
  `${{ model.dir }}/template.jinja`,
  `${{ len(gpus) > 1 ? "layer" : "none" }}`. Evaluated at load time; an
  error is shown as a problem, not a crash.
- **Hugging Face references:** a model file may be given as
  `hf://org/repo[@revision]/path/file.gguf` (in the UI, the API, `.ini`,
  share codes), or in `.ini` with llama.cpp's own `hf-repo = org/repo:QUANT`
  (+ `hf-file`, `hf-repo-draft`), resolved at import to the exact files (all
  shards; Q4_K_M by default like llama.cpp; plus an mmproj when the repo has
  one). The file's place is fixed: `<models>/org/repo[@rev]/path`, so every
  computer resolves a reference to the same path, and the model remembers
  the source. Files → Download saves to the same place by default.
- **When downloads happen** — never behind your back:
  - *Import* (`.ini`, share codes) never downloads; the result lists models
    still to download, with "Download all".
  - *Model page* shows each file as downloaded / not downloaded /
    downloading (progress), with a **Download** button; the model list
    marks "not downloaded".
  - *Loading on purpose* (Load in the UI, the API, MCP, actions) downloads
    missing files first — before the scheduler plans, so nothing is evicted
    while it downloads; the plan says "will be downloaded first".
  - *Gateway requests* never download: an API key can't make the machine
    fetch gigabytes; it gets "not downloaded on this computer yet".
- **INI:** import turns absolute paths inside the models folder into
  relative ones (warns about the rest); export is portable by default
  (`hf://` for files with a source, relative paths otherwise),
  `?absolute=1` writes paths llama-server can use as is.
- **Sharing** carries settings, `.ini` and recipes only — never files.
  Paths inside the models folder stay relative (with subfolders) so the
  importer can download each file from its Hugging Face source to the same
  place; paths outside it are reduced to a file name.
- **Editor help:** path fields autocomplete from the models folder. A
  **Problems** check (`GET /api/v2/models/{id}/check`, also shown on the
  model page and in the list) reports missing files, paths that point
  nowhere, macro errors, unknown settings and invalid values before a load.
  The YAML/INI editors mark parse errors on their line.

## 5. Actions

```yaml
actions:
  free_vram:
    label: Free VRAM
    icon: memory
    confirm: false
    http: { method: POST, url: "http://127.0.0.1:${{ port }}/free",
            json: { unload_models: true, free_memory: true } }
  set_lora:
    label: Set LoRA scale
    inputs: { scale: { type: number, min: 0, max: 2, step: 0.05, default: 1 } }
    http: { method: POST, url: ..., json: { scale: ${{ inputs.scale }} } }
  low_power:
    type: toggle
    label: Low power mode
    state: { exec: [nvidia-smi, -q, -d, POWER], match: 'Power Limit\s*:\s*200' }
    on:  { exec: [sudo, nvidia-smi, -pl, "200"] }
    off: { exec: [sudo, nvidia-smi, -pl, "350"] }
```

- Kinds: `http`, `exec` (argv), `builtin` (`load`, `unload`, `restart`,
  `profile.set`, `free`, `stop`, …), `sequence: [action, …]`.
- Inputs are typed and substituted **per argument / JSON field** — no quoting bugs.
- Toggles read **real state** via `state:` probe; never drift.
- Output: `toast` | `log` | `json` | `table`. Each run is a Task (§10).
- Usable as buttons, toggles, in widgets, in the ⌘K palette, and as hooks.

## 6. Panels & widgets

No free-form Grafana-style grid editor (high cost, low benefit). A recipe
declares its install page as a list of **panels**; users can hide / reorder /
pin-to-Home (a tiny per-install overlay). Power users edit `panels:` in the
in-app YAML editor with live preview. Panels travel with the recipe.

```yaml
panels:
  - { widget: tps }
  - { widget: prompt-tester, size: wide }
  - { widget: form, title: Quick image, action: run_workflow, render: image }
  - { widget: custom, src: widgets/workflow-runner.html, size: full,
      permissions: [actions, proxy] }
```

Layout is a responsive flow (`size: normal | wide | full`). **Home** = node
summary, GPUs, loaded models, services, active tasks + pinned panels.

### Three tiers — so nothing is out of reach

1. **Built-in widgets** (polished, zero config): `tps`, `prompt-tester`,
   `logs`, `models`, `gpu`, `queue`, `action-panel`, `link`/`embed`, `markdown`.
2. **Generic declarative widgets** — cover most "custom" needs with no code:
   - `form`: typed inputs → any action → render result as
     `text | markdown | json | table | image | audio | stat`.
   - `value`: poll an HTTP endpoint / exec / metric, extract with a JSONPath /
     regex → render as `stat | gauge | sparkline | chart | table | badge`.
3. **Custom widgets** — HTML/JS files shipped inside the recipe folder, for
   anything else (e.g. a ComfyUI workflow runner with a gallery, a
   training-loss chart for Unsloth, a GPU fan curve editor).
   - Rendered in a sandboxed iframe (`sandbox="allow-scripts"`, opaque origin,
     CSP blocks network). Talks to llbox only through a small postMessage
     SDK: `llbox.action(name, inputs)`, `llbox.subscribe(metric|log|state)`,
     `llbox.fetch(path)` (via the install's own port, only with `proxy`),
     `llbox.storage` (per-widget KV), `llbox.theme` (design tokens).
   - Capabilities (`actions`, `proxy`, `metrics`, `logs`, `storage`) are
     declared in the recipe and shown in the trust review.
   - Built-in widgets use the same data contract, so a custom widget can do
     anything a built-in one can.

## 7. Resource scheduling (load / unload)

Superset of llama-swap's groups (swap / exclusive / persistent).

- **Resources** auto-derived from detect: `gpu0…gpuN` (VRAM), `ram`. Each
  model/service **claims** resources (declared, or estimated later).
- **Groups**: named sets of models/services with a mode:
  `swap` (one at a time), `exclusive` (evicts everything not in group when
  active), `persistent` (never evicted), `shared` (coexist freely).
- **Rules** (ordered, first match wins), e.g.
  ```yaml
  rules:
    - when: ${{ loading.group == 'image' }}
      evict: { group: chat }                  # each victim uses its preferred mode
    - when: ${{ loading.kind == 'runner' }}
      evict: { service: comfyui, via: free }  # explicit override
    - idle: { after: 30m, via: stop }
    - max_loaded: 2
  ```
- **Eviction modes**: each recipe's `lifecycle` defines `stop` (always) and
  optionally `free` (release VRAM, process stays → fast resume), plus a
  **`prefer: free | stop`** default. Overridable per install, and per rule
  via `via:`. E.g. vLLM recipes set `prefer: stop` because sleep mode frees
  little; ComfyUI sets `prefer: free`. If `free` isn't defined, `stop` is used.
- **Planner:** on a load request → compute plan (victims by rule, then
  priority, then LRU; mode per victim as above) → drain victims' in-flight
  requests → evict → verify resources actually released (fall back
  free → stop if not) → start → route. Per-node switch queue retained.
- **Explainable:** UI shows the plan before/while it executes: "Loading
  Qwen-27B will free ComfyUI VRAM and stop Gemma-31B." Dry-run endpoint.

## 8. Gateway (protocol-agnostic serving)

llbox serves two kinds of targets — model routes and mounted web apps —
with the same routing, on-demand start, scheduling, auth, limits,
and metrics:

| Target | Identified by | Access control | Examples |
|---|---|---|---|
| **Model routes** | protocol + model id | per model (patterns) | `/v1/chat/completions` with `model: qwen-27b` |
| **Mounts** | a path prefix | per mount, allow / deny | `/comfyui/…` (web UI + API), `/unsloth/…` |

### Model routes

- Installs declare protocols: `provides: [{protocol: openai, features: [chat,
  completions, embeddings, rerank]}, {protocol: anthropic}]`.
- **Protocol adapters** (small, in Go) find the routing key (`model`), map
  aliases, extract usage, handle streaming, and return protocol-correct errors
  (an OpenAI client gets an OpenAI-shaped 429). Initial: `openai`,
  `anthropic`. Later candidates: `ollama`.
- Paths: `/v1/…` (kept at root: OpenAI clients hardcode it),
  `/anthropic/v1/…` (base URL `…/anthropic`). `/v1/models` lists the models
  the caller's key can use.

### Mounts

- An install declares a mount; the owner can rename it per node:
  ```yaml
  mount:
    path: comfyui                 # → /comfyui/ on every node in the mesh
    upstream: "http://127.0.0.1:${{ port }}"
    websocket: true
    ui: prefix                    # prefix | subdomain | port   (see below)
    usage: { unit: image, count: ${{ len(response.outputs.images) }} }
  ```
- **Reachable from any node in the mesh**; non-local mounts are forwarded
  over the mesh (signed, §15) to the node running the install. Requests can start it on demand
  (and free an LLM per the rules); idle rules can stop it.
- Reserved top-level paths (`/v1`, `/anthropic`, `/s`, `/mcp`, `/_llbox`,
  `/health`) cannot be mount names.
- **How web UIs are served (`ui:`), declared by the recipe because apps differ:**
  - `prefix` — served under `/comfyui/`. Works only for apps that tolerate a
    path prefix (relative asset/API URLs, or a base-path flag the recipe
    passes at launch). No HTML/JS rewriting — that's fragile.
  - `subdomain` — with a configured base domain (e.g. `llm.site.com`), the
    mount is served at `comfyui.llm.site.com`. Works for any app, full origin
    isolation, ideal for public deployments. Needs wildcard DNS
    (`*.llm.site.com`) pointed at your reverse proxy, which forwards to
    llbox's gateway port with the `Host` header preserved (§12.4).
  - `port` — a dedicated gateway port per mount. Works for any app with zero
    setup; least pretty.
  API-only access (`/comfyui/prompt` etc.) works in all three modes.

### Auth: API clients vs browsers

- **API clients:** `Authorization: Bearer <key>` (also `x-api-key` for
  Anthropic-style clients). Same keys for model routes and mounts.
- **Browsers** (no credentials + `Accept: text/html`) are redirected to a
  small gate page: enter an **API key** or **llbox login**. On success llbox
  sets a mount-scoped cookie (`Path=/comfyui/`, HttpOnly, SameSite=Lax,
  Secure on HTTPS) holding a **gateway session** — never the raw key — bound
  to that key's/user's grants, expiry, and limits. After that the app works
  like any website, websockets included. Sign-out at `/_llbox/gate/logout`.
- llbox's own credentials (headers, cookies) are **stripped** before a
  request is forwarded upstream.

### Origin isolation (security)

A mounted web UI runs arbitrary third-party JS. If it shared an origin with
llbox's admin UI, it could call the admin API with the logged-in owner's
session. So:
- **Two ports:** the **llbox port** (admin UI, management API, MCP, mesh)
  and the **gateway port** (model routes + mounts). Mounted apps therefore
  never share an origin with the admin UI. (A single port with path
  separation would put third-party web UIs on the admin UI's origin, so the
  split is kept for isolation, not for tidiness.)
- `subdomain` / `port` mounts are also isolated from each other; `prefix`
  mounts share the gateway origin with each other (documented trade-off —
  use `subdomain` for anything public or less trusted).
- llbox always listens on **its own ports** (configurable defaults), never
  80/443. Public exposure goes through the user's reverse proxy, which can
  map hostnames however it likes, e.g. `llm.site.com` → gateway port,
  `*.llm.site.com` → gateway port (subdomain mounts), `admin.llm.site.com`
  → llbox port. Distinct hosts = distinct origins; all cookies are host-only
  (no `Domain=` attribute).

### Usage & metrics

- **Usage units** generalize limits and costs: `tokens_in`, `tokens_out`,
  `images`, `audio_seconds`, `requests`, and `gpu_seconds` (fallback for
  anything: wall time × GPUs held). Limits and costs are per unit (§12).
- Per target: latency, errors; TTFT + PP/TG tok/s for model routes;
  units/min and active sessions for mounts.
- **Pricing is per computer.** One replicated setting per computer
  (`pricing.<node id>`: prefixes can change) holds its **hourly
  cost** and its own model-pattern → per-unit prices, so two people saving
  two computers never overwrite each other. `PUT /api/v2/gateway/pricing`
  writes only the computers whose prices changed;
  `PUT /api/v2/gateway/pricing/computers/{id}` replaces one. The same model can
  cost differently on two computers. A request is priced by the computer that
  did the work (for traffic forwarded to a worker, the worker); each member
  prices what it serves or forwards and the "cost" counters add up across
  the group, so spend caps count every computer. The currency symbol is
  one net-wide setting. (An older single price list becomes every current
  computer's own record once, on first start, and is then deleted.)
- **Cost estimates** (optional feature `costs`, §16). A computer's hourly
  cost is either "I pay per hour" (a rate) or "My own hardware" (watts while
  busy, optional watts idle, electricity price per kWh; busy cost =
  watts ÷ 1000 × price). With a model's measured speed on that computer,
  llbox estimates cost per 1M input and output tokens:
  `hourly ÷ (tok/s × 3600) × 1e6`. The speed is the average of the last 7
  days of hourly rollups when at least 5 requests went into it (PP and TG
  each on their own), otherwise the latest benchmark from the prompt tester
  (saved per model per computer, one replicated setting per computer). No
  speed or no hourly cost means no estimate, never a divide by zero.
  Estimates are labelled as such, say where the speed came from and assume
  one request at a time (batching makes real cost lower). They show in
  Settings → Pricing (per model row "Use estimate" fills the prices; "Copy
  prices from" another computer), on a model's page, in the prompt tester
  after a benchmark, and on the computer's card in Network. The Usage page
  adds **Estimated cost** (busy time × hourly cost) and **Running cost**
  (rented computers: every hour of the period at the hourly price, busy or
  not; own hardware: idle hours × idle electricity). API:
  `GET /api/v2/costs/estimates?model=&computer=`, `GET /api/v2/costs/summary`,
  `PUT /api/v2/costs/computers/{id}/hourly`; CLI `llbox cost`.
- **Cached prompt tokens** are their own unit, `tokens_cached`. These are
  input tokens the engine reused from its prompt cache: they cost almost no
  compute. They're read from the engine's response (llama.cpp timings, or
  OpenAI's `cached_tokens`) and priced and limited separately: a request's
  `tokens_in` counts only the prompt tokens that had to be worked out, and
  `tokens_cached` the reused ones. The estimate prices them at 1% of input
  ("almost free").
- Route table = model routes + mounts → node + install, advertised across
  the mesh (§15). `/api/v2/routes` lists everything.
- **Computer prefixes.** Every computer has a short prefix, e.g. `d` for the
  desktop, `m` for the Mac, `s` for the server. The default is the first
  letter(s) of its name, made unique across the mesh; you can change it in
  Network or with `llbox link prefix`. It lives in the peer record, and
  members set it for workers. `d:qwen3:8b` always goes to the desktop: no
  fallback and no load balancing, and an error if the desktop is offline. A
  prefix is recognised only when the part before the first `:` is a known
  prefix, so Ollama-style `name:tag` names keep working. A plain name
  (`qwen3:8b`) means "any computer that has it": loaded first, then least
  busy, members before workers.
- **Routing choice:** a plain name routes the normal way (loaded first,
  then least busy). An app can ask for something else per request with a
  suffix on a plain name: `qwen3:8b:cheap` or `qwen3:8b:fast`.
  - `:cheap` picks the computer with the lowest price for that model (its
    own price, or the cost estimate when none is set). It picks it even if
    the model isn't loaded there and has to load first: that's the point.
  - `:fast` picks the highest measured speed for that model, weighed by
    how busy each computer is.
  - Ties and missing data fall back to the normal order (loaded first,
    least busy, this computer, members before workers). Computers with no
    price and no estimate rank after every priced one; for `:fast`, so do
    computers with no known speed. Speed is divided by 1 + requests in
    flight, and a computer that doesn't have the model loaded keeps 80% of
    its speed (it has to load first; load times aren't measured).
  - The candidates are the computers the key may use that serve the model,
    this one and **workers included**: asking for the cheapest or fastest is
    an explicit choice, unlike a plain name, which still reaches a worker
    only when no member has the model. Permission checks come first.
  - Failover: they're tried best first; a computer that is unreachable
    (502/503/504 before anything was sent) or can't load the model hands
    over to the next one. The last one's answer is what the caller gets.
  - The suffix is recognised only as the last segment of a plain name,
    never with a computer prefix (`d:qwen:cheap` is the model `qwen:cheap`
    on d), and a model really served under such a name is used as named. Names using it are never listed. There
    are no settings for it.
  - It belongs to the *costs* optional feature (§16). With costs off, a
    suffix is accepted but ignored (normal routing), so an app that uses it
    never breaks.
- **Model list** (`/v1/models` etc.) is exactly what the caller can
  request, nothing more:
  - every plain name that at least one computer it may use has;
  - plus, unless `choose_computer: false`, every prefixed name
    `<prefix>:<model>` it's allowed. A computer that isn't linked to any
    other has no prefix, so a single machine lists only plain names.
  There's no setting. A model listed is a model that works, and a model that
  works is listed. Tests check this both ways.
- **Permission checks come before routing.** A plain name is resolved only
  among computers where the caller may use that model (§12.3 grants). A
  computer the key can't use is never a candidate, not even as a fallback.
  If no allowed computer has the model, the result is the same "not found"
  as for a model that doesn't exist.

## 9. Model files & downloads (keep the `hf` CLI)

`hf` stays the download engine — it's the officially supported client and,
with a token + Xet, the fastest path. llbox improves everything *around* it:

- **Getting `hf`:** detected like any tool; if missing, one-click install
  (`uv tool install "huggingface_hub[hf_xet]"` / pip fallback) shown as a task.
- **Pick files, not repos:** llbox reads the repo's file tree from the HF
  metadata API (JSON only, no downloading) → GGUF-aware picker: quants grouped
  (Q4_K_M, Q6_K…), split shards joined, matching `mmproj` suggested, sizes and
  a "fits in your VRAM?" hint. The selection becomes `hf download --include …`.
- **Progress:** bytes-on-disk vs. expected sizes from the metadata → real
  progress bar, speed, ETA. Cancel = kill the process group; `hf` resumes.
- **Token** stored once as a secret (§12), passed via `HF_TOKEN`; optional
  `HF_XET_HIGH_PERFORMANCE`. Search box queries the HF API for repos.
- Downloads are Tasks (history survives restarts).
- After download: **"Add as model"** pre-fills a model config on a chosen runner.
- File manager: disk usage, which models reference which files, orphan
  detection, move/rename (updates references), delete with reference warning.

## 10. Tasks (deliberately small)

A task is a struct owned by the feature that created it — **not** a central
job system.

```go
type Task struct {
    ID, Kind, Title, Target string   // Target = install/model/download id
    Status   string                  // running | done | failed | canceled
    Progress *float64                // optional 0..1
    Step     string                  // current step label
    Started, Ended time.Time
    cancel   context.CancelFunc
}
```

- Created only by: install/update/build, download, action run, benchmark.
- Log lines → ring buffer + file; streamed via SSE; summary row in SQLite so a
  page refresh / restart shows history.
- **Not included:** retries, dependencies, scheduling, queues, priorities,
  cross-feature orchestration. Interrupted work restarts, it doesn't resume
  (`hf` resumes downloads on its own).

## 11. LLM integration (MCP, rebuilt)

Principle: **an MCP client can do exactly what its user could do in the UI —
no more, no less.** MCP is another front end over the same API operations and
the same permission checks (§12), not a separate privileged surface.

- **Transports:** streamable HTTP at `/mcp` and stdio via `llbox mcp`.
  Auth = an API key or session belonging to a user; the tool list is
  filtered to the capabilities that user holds.
- **Tools mirror UI features**, shaped the way the UI presents them (one
  call per thing a user would do on a screen), each declaring the capability
  it needs:
  - Home: `status` (loaded models, queue, GPUs, running tasks).
  - Models: `list_models`, `get_model` (effective params + source layers),
    `set_model_params` (validated against the params catalog), `load` /
    `unload` (return the scheduler plan), `plan_load` (dry run).
  - Testing: `prompt` (the prompt-tester), `benchmark` (PP/TG tok/s, TTFT,
    VRAM peak), `trial` / `promote_trial` (throwaway profile → benchmark →
    keep or revert — also a UI feature on the model page).
  - Engines: `list_installs`, `run_action`, `logs` (filtered), `diagnose`
    (the UI's "why did this fail" card), `recipe_preview`, `recipe_install`.
  - Files: `hf_search`, `hf_files`, `download`, `list_files`.
  - Activity: `tasks`, `events`.
- **Resources:** recipe JSON Schema, params catalogs, installed recipes — so an
  LLM can author and fix recipes (read access gated like the UI's recipe editor).
- **Prompts:** "tune <model> for max generation speed", "why did <model>
  fail to load", "write a recipe for <engine>".
- MCP calls appear in the request history with the user/key and `via: mcp`.
- Deferred: in-app assistant panel driven by the same tools.

## 12. Security & hardening

**Assumption: every node may be exposed to the public internet.** llbox is
designed to be self-hosted and exposed safely, so every default is hardened
for an exposed host.

### 12.1 Threat model

| Threat | Primary defenses |
|---|---|
| Internet attacker hitting either port | No unauthenticated surface except login/gate pages, `/s/` shares, minimal `/health`; rate limits; hardened HTTP server (§12.5); HTTPS via reverse proxy |
| Credential stuffing / brute force | argon2id, per-IP + per-account backoff and lockout |
| Stolen API key | Least-privilege grants, limits, expiry, instant revoke, hashed at rest, usage anomalies visible |
| Malicious recipe / catalog | Mandatory trust review, catalog sha256 pins, no root, flagged `shell`/`sudo`/hosts |
| Malicious or buggy mounted web app | Origin isolation (§8), credential stripping, no admin cookies on gateway origins |
| Malicious custom widget | Sandboxed iframe, opaque origin, CSP, declared capabilities only (§6) |
| SSRF via actions / widgets / imports | Outbound allowlists (§12.6) |
| Path traversal in file manager / recipes | All file access through Go `os.Root` confined to data + model dirs |
| Compromised mesh node | Signed mesh requests + revocation. A mesh is **one trust domain**: a compromised node can act as any mesh user — the reason meshes are never shared between people (§15) |
| Leaked DB / backup | Key + token hashes only; secrets encrypted with master key outside the DB |

### 12.2 Identity & sessions

- **Permission model (single source of truth):** fine-grained capabilities
  (`models.read`, `models.load`, `models.edit`, `installs.manage`,
  `actions.run`, `files.manage`, `keys.manage`, `accounts.manage`,
  `mounts.use`, `shares.create`, …). Roles are named capability sets —
  built-in `owner | operator | viewer`, custom roles allowed. Sessions and API
  keys both resolve to a capability set; every API operation declares what it
  requires. The UI hides what you can't do; MCP lists only what you can do (§11).
- **No default credentials.** First run requires a one-time setup code
  (printed by `llbox install` / console, expires) to create the owner.
- **Passwords:** argon2id, minimum length + breached-password-style checks
  against a small embedded common-password list.
- **Sessions:** HttpOnly, SameSite=Strict, host-only cookies (Secure when the
  request arrived over HTTPS via a trusted proxy); idle
  timeout + absolute lifetime; rotated on login/privilege change; list and
  revoke sessions per account.
- **Brute force:** per-IP and per-account exponential backoff + temporary
  lockout on login, gate, and API-key failures; constant-time comparisons.
- **Nodes are independent trust domains.** Controlling one node never implies
  control of another unless both are in the same owner's mesh. Helping a
  friend = sharing recipes/bundles, or the friend explicitly creating a
  scoped, revocable account for you on *their* node.

### 12.3 API keys

- Format `llb_<id>_<secret>`; only `sha256(secret)` stored (256-bit random
  secrets, so a fast hash is correct) plus a display prefix. Shown once;
  lost = rotate. Prefix format is greppable for secret scanners.
- **Grants** (what a key can reach; empty = nothing):
  ```yaml
  grants:
    models: ["qwen-*", "gemma-*"]   # model routes (any protocol), glob patterns
    protocols: [openai]             # optional narrowing
    mounts: [comfyui]               # allow/deny per mount (API + web UI)
    nodes: [node-a]                 # optional: only targets on these nodes
    choose_computer: true           # false: plain model names only (§8 prefixes)
    capabilities: []                # management API / MCP, ≤ creator's
  ```
  Model patterns (`[]` = no models, `["*"]` = every model on the
  computers the key may use):
  - A pattern is a glob by default, or a regular expression with a `re:`
    prefix (`re:^qwen3-(8|14)b$`, anchored, RE2 so no catastrophic
    backtracking).
  - A pattern without a computer prefix (`qwen-*`) allows that model on
    every computer the `nodes` grant allows.
  - A pattern with one (`d:qwen-*`) allows it only on that computer.
  - `choose_computer: false` refuses prefixed requests: the key can only
    use plain names and gets automatic failover, but can't pick a machine.
    Example: two models hosted on the same two computers, one key per
    model, each with failover.
  A pure inference key has only `models`; a "use my ComfyUI" key has only
  `mounts`; an agent key may have `capabilities`. Accounts get mount access
  via `mounts.use`, so logging in at a gate works too.
- **Expiry** (default suggested, e.g. 90 days), optional **source-IP/CIDR
  allowlist**, last-used time + IP shown.
- **Limits** (enforced in the gateway, per key and optionally per
  model/mount; counters mesh-wide, §15): requests/min, max concurrent,
  per-unit quotas per day/month (tokens in/out, images, audio seconds, GPU
  seconds — §8), **spend cap** per day/month (from per-route `cost`),
  soft-warning threshold. Exceeding → protocol-correct 429 naming the limit
  and reset time. Usage visible per key.

### 12.4 Ports, HTTPS & exposure

- **Two own ports, plain HTTP.** The **llbox port** (admin UI, management
  API, MCP, and `/mesh/…` for node-to-node traffic) and the **gateway port**
  (model routes + mounts). Both configurable; never 80/443. llbox does **not**
  do TLS/certificates itself.
- **HTTPS = the user's reverse proxy** (Caddy, nginx, Traefik, Cloudflare
  Tunnel, …) — the only supported way to expose llbox publicly. Docs ship
  copy-paste configs for the common ones, including subdomain mounts.
- **Trusted proxies:** a `trusted_proxies` CIDR list (default: loopback).
  `X-Forwarded-For/-Proto/-Host` are honored only from those, so rate limits,
  the request log, and Secure cookies see the real client and scheme.
- **Binding:** each port binds separately (default `127.0.0.1` for both, so
  nothing is exposed until the user chooses to). The UI/management paths on
  the llbox port can be limited to CIDR allowlists while the gateway is
  public; `/mesh/…` is authenticated by request signatures (§15) instead,
  so peers can reach it without opening the UI.
- **Exposure report** in the UI and `llbox doctor`: which ports bind
  where, whether requests arrive over HTTPS (via the proxy), accounts and
  keys without expiry/limits.

### 12.5 HTTP hardening

- Server timeouts (read-header, read, idle) against slowloris; per-IP
  connection and pre-auth request caps; body size limits per route type.
- Admin UI: strict CSP (no inline script), `frame-ancestors 'none'`,
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`. No
  CORS on the admin API. CSRF tokens + SameSite=Strict.
- Gateway: CORS configurable per route/mount (off by default); llbox
  credentials stripped before forwarding; upstream response headers that set
  cookies for parent domains are dropped.
- `/health` reveals nothing beyond "ok" to unauthenticated callers.

### 12.6 Execution & supply chain

- llbox never runs as root: on Linux/macOS a `--system` install runs the
  service as the user who installed it (`sudo` → `$SUDO_USER`, or
  `--run-as`), who already has the GPU, toolchain and model access engines
  need. No dedicated service accounts. Windows services run as LocalSystem
  (a named user would require storing its password). `--here` is refused
  for system installs so the service binary is never user-writable. Recipes run as that user; `sudo` in a recipe is flagged
  and requires explicit approval per install.
- Argv everywhere; `shell: true` flagged in review.
- **Outbound allowlists:** `http` actions may only target their install's
  upstream (or hosts the recipe declares, shown in review); custom widgets
  can only reach their own install; catalog/recipe/share imports are HTTPS-only.
- **Reviewed text only:** the install and update dialogs send back the hash of
  the recipe they showed (`reviewed_hash`); if the catalog or the shared
  library changed in between, nothing is installed (409 `recipe_changed`) and
  the new text is shown for review. On a pin mismatch the index is read again
  once (it is cached for an hour) before the recipe is refused.
- **Catalog integrity:** sha256 pins in the index. Release binaries ship with
  checksums; `llbox update` verifies before replacing itself.
- Parsers (recipe YAML, expressions, INI, protocol adapters, share bundles)
  are fuzz-tested; `govulncheck` + dependency audit in CI; minimal deps.

### 12.7 Data protection & privacy

- Secrets (HF token, provider keys, ACME account) encrypted with a node master
  key stored outside the DB (0600 / OS-protected). Protects leaked DBs and
  backups, not a root compromise — documented honestly.
- Secrets never logged (log redaction) and never included in shares/bundles.
- Prompt/response bodies are **not stored** by default; analytics keep
  metadata only (model, units, latency, key id). Opt-in request logging per
  key for debugging, with retention.
- No telemetry.
- **Request history** (diagnostics + security): the last N requests
  (configurable count / age) across admin, gateway, MCP, and mesh — time,
  user or key, source IP, operation/route, target, status, duration, units,
  and a short summary of what changed for mutations. Searchable in the UI
  (Activity) and via MCP. No bodies.

## 13. Install, uninstall, doctor (from the binary)

- **`llbox install [--user | --system]`**
  - Linux: systemd unit (user or system; system runs as the installing
    user). macOS: launchd agent/daemon (daemon runs as the installing user).
    Windows: a real **Windows service** (no console window, no scheduled task).
  - Copies the binary to a standard location and uses a standard data dir
    (`~/.local/share/llbox`, `/var/lib/llbox`, `%ProgramData%\llbox`).
    `--here` keeps a portable in-place install (user scope only).
  - Prints the URL and the first-run setup code.
- **Running the binary never installs itself.** One persistence mechanism per
  OS, created only by `install`.
- **Single instance:** data-dir lock + port check; a second copy exits with
  "llbox is already running (pid, service name)".
- **`llbox uninstall [--purge]`**: stop + remove the service/autostart,
  remove the installed binary; `--purge` also deletes data (asks to confirm).
- **`llbox doctor [--fix]`**: checks llbox's own health — duplicate llbox
  registrations, stale locks, port conflicts, data-dir permissions, missing
  GPU tooling — and fixes what it can with `--fix`. No predecessor-specific
  cleanup code.
- **Console lifecycle (no web UI needed):** every basic lifecycle task
  works from a terminal, over SSH, with plain prompts (no full-screen TUI):
  - `llbox init` — interactive first-time setup: *basic* (name, the address
    other computers reach it on — detected LAN addresses offered —, whether
    the UI is reachable from the network) or *advanced* (ports, trusted
    proxies, public address, UI mode, data paths). Writes `config.yaml`;
    every prompt has a flag for scripted installs. `install` offers to run
    it.
  - A running node listens on a **control socket** (`<data>/control.sock`,
    mode 0600; Unix sockets also work on Windows 10+). Whoever can open it
    already controls the data dir, so it acts as the owner; its actions are
    logged as "console". Commands that use it: `llbox status`,
    `llbox link invite [--worker]`, `llbox link join <code>`,
    `llbox link list | remove <node>`, `llbox ui on | local | off`,
    `llbox setup-code`.
- **UI modes** (`ui:` in config, or `llbox ui …`): `on` (default), `local`
  (web UI + management API only from this machine), `off` (none at all; the
  mesh port stays open). A node with the UI off is still managed from any
  member's UI through the mesh, and from the console — so turning every
  UI off can't lock the owner out.
- Later: `llbox update` (self-update from releases, verified checksum).

## 14. Storage, API, live updates

- **config.yaml**: node identity, listen addresses, catalogs, rules
  (human-editable; everything else lives in the DB).
- **SQLite** (modernc.org/sqlite, pure Go → cross-compile intact), one file,
  WAL mode, one schema file (until the first release, changed in place rather than migrated): accounts, sessions, keys + usage, installs,
  locks, models, profiles, panel overlays, tasks, events, metrics (retention +
  downsampling), request analytics, request history, encrypted secrets, peers.
  No scattered JSON state files, marker files, or `.lock` files.
- **REST** under `/api/v2`, OpenAPI-described; **one SSE stream**
  (`/api/v2/stream`) for state, task progress, logs, metrics.
- Gateway (§8) on its own port; MCP rebuilt (§11).
- **Backup / restore:** `llbox backup <file>` writes a consistent snapshot
  while running (SQLite `VACUUM INTO` + config.yaml + the secrets master key,
  in one archive, mode 0600); `llbox restore <file>` refuses while the node
  is running. Model weights and engine installs are not included (they can
  be re-downloaded / rebuilt from locks).

## 15. Mesh

A mesh = **one owner's nodes** (one trust domain). Friends run their own
meshes; nothing links meshes. Node-to-node requests are **signed** with each
node's ed25519 key (method, path, timestamp, nonce, body hash; short replay
window) and verified against pinned peer keys. Signing works through any
reverse proxy or VPN.

**Encryption.** The mesh port also speaks TLS itself. The certificate is
made from the node's own ed25519 key, and peers check it against the pinned
key, so there are no certificates or domains to manage. One port does both:
the first byte tells a TLS handshake from plain HTTP. Each link has a
setting:
- *auto* (the default): encrypt whenever the path isn't already private.
  That means a plain `http://` address whose host isn't loopback, a private
  LAN range or a VPN range (e.g. 100.64/10). `https://` addresses (behind a
  proxy) are already encrypted.
- *always*: encrypt even on the LAN or VPN.
- *off*: never encrypt. Choosing it for a link that crosses the internet
  needs an explicit confirmation ("anyone between these computers can read
  prompts and replies"). The exposure report lists every such link. A direct
  plain link keeps unsigned, unencrypted streams (relays and reverse links
  protect theirs with a tunnel, which is always encrypted).
By default encryption is **required** on unprotected paths. A node refuses
plain mesh requests that arrive from a public address. A reverse proxy that
ends HTTPS on the same machine counts as protected. A node never sends a
signed request in plain text to a public address. A node's own
`mesh.encryption: required | optional` turns the refusal off. It's set
locally only (config/console/UI with the same confirmation), never by
another node. Turning a link *off* therefore needs both ends to agree.
Workers on rented servers are encrypted with no setup. Mesh endpoints live under `/mesh/…` on the llbox port;
cross-node gateway traffic is forwarded through them too.

### What is shared, and how

Every piece of data falls in exactly one class:

| Class | Data | Mechanism |
|---|---|---|
| **Shared library** (replicated, any member edits) | recipe files in the recipe book (`library_recipe`: id, YAML, source written/file/url, who and when), `.ini` files (`library_ini`: name, text, who and when) | One copy for the whole group: adding, editing or deleting one on one computer does it on all (the delete is a tombstone). Recipes from the built-in list and remote catalogs are *not* copied in (catalog URLs replicate already); recipes imported before the library existed are added once at the first start. The YAML must parse as a recipe and keep its id, and can't reuse a built-in's id; each file is at most 256 KB, 500 recipes and 500 `.ini` files, 4 MB per kind in all. Writing needs `installs.manage` (recipes) or `models.edit` (`.ini`), reading `installs.read` / `models.read`; the API is `/api/v2/library/recipes` and `/library/ini`, never forwarded to another computer. Using them stays per computer: engines are installed per computer from a book recipe like any other (an install keeps its own exact copy; when the book's copy differs it shows "Your recipe was edited" and can be updated to it), and a computer gets models from an `.ini` by importing it (the import dialog's choice: keep existing models, or update them). Workers hold no library and never receive it: members send the recipe text with install calls and a worker's own records of these kinds are ignored. |
| **Node-local, backed up** | model settings (models, parameter layers, active profiles), installed engines' install choices (recipe, recipe source, inputs without secret ones; not folders, binaries or build locks), actions (they live in those recipes), panel overlays, rules & groups (`sched.policy`), the node's config.yaml (minus anything that looks like a secret) and the *names* of its secrets | Owned and used only by that node. A copy is kept by every member (see *Backups*) so a dead drive loses nothing. Viewing/editing = forwarded as below. |
| **Node-local** (never copied) | installs themselves (binaries, venvs), model files, tasks, logs, request history, raw metrics, secrets, sessions | Owned by that node. Viewing/editing another node = the API call is forwarded to it over the mesh with your identity; *that* node authorizes it. |
| **Advertised** (one writer: the node itself) | liveness, route table entries (§8) + load state, hardware summary, live GPU/queue stats | Each node publishes a versioned **descriptor**. Peers hold a long-lived stream to each other (live deltas + heartbeat); a full re-fetch on reconnect or version gap. Replaces ping polling. |
| **Mesh-replicated** (any node may write) | accounts, roles, API keys (**hashes only**) + scopes + limits, share records, catalog list, gateway pricing, public address, mesh membership & revocations | Small LWW map: every record carries `(hybrid-logical-clock, origin node, tombstone)`. Peers exchange "changes since HLC x" on connect and push changes live. Conflicts are rare (one owner) and resolve deterministically. |
| **Counters** | per-key usage for limits and the usage pages | Each node counts its own usage; per-node counters replicate (G-counter, merged by max). Every member re-serves the counters it holds for *all* origins (pulled by a local sequence cursor), so counts spread along any path and an offline node's last counts survive on the others. Each node keeps a per-origin "as of" (when that node's counters were last current here, directly or through others). Enforcement and the usage pages use the same mesh-wide sum — eventually consistent, overshoot bounded by sync latency. Kept 400 days. Concurrency limits are per node. Workers send and receive none; members count worker traffic. |
| **Rollups** (immutable) | hourly request statistics per target and serving computer: requests, errors, tokens, sums+counts for latency, TTFT, PP/TG tok/s, busy seconds | Written once by the member that handled the requests when an hour closes (a restart inside an hour writes its own part; parts add up). Spread like counters, members only; workers' traffic is rolled up on the member that served it, attributed to the worker. Kept 90 days. Raw request history stays node-local. |
| **Last-known descriptor** (node-local) | each peer's last descriptor + when it was received | Kept while the peer is offline, for display only ("Offline since …"); routing uses descriptors seen within 30 seconds. |

- **Routing across nodes:** when several nodes can serve a route, prefer
  already-loaded → least busy → configured node priority → local. Never
  last-write-wins.
- **Forwarding:** the receiving node authenticates the key (replicated
  hashes), checks limits, and forwards a signed request with the key id attached so
  the serving node attributes usage correctly.
- **Join / leave:** pairing code → new node receives the replicated set.
  Removing a node = replicated revocation; its signing key is rejected
  everywhere.
- **UI:** node switcher across your mesh, per-node hardware + live stats in the
  network view, push recipes/bundles between your nodes.

### Members and workers

Two kinds of node, chosen when the pairing code is made:

| | **Member** | **Worker** |
|---|---|---|
| For | your own computers | machines you don't fully trust: a rented VPS/GPU box, a friend's machine |
| Gets | everything replicated (accounts, key hashes, limits, shares, settings) | only the member list (ids, public keys, addresses) |
| Runs | web UI, management API, MCP, gateway, mesh | **only the mesh port** — no UI, no accounts, no gateway |
| Accepted from it | sync, API forwarding, gateway forwarding | its own descriptor, and answers to requests members send it |
| Managed by | itself and other members | members, through the mesh; its console |

- A worker states its own name and addresses; when a member's copy of its
  entry (rewritten for a prefix change) replaces its own, it states them again.
- A worker trusts members (it acts on their signed, on-behalf requests and
  the capabilities they carry); members never trust a worker: its records
  are ignored, it can't call their APIs, and nothing secret is sent to it.
- Clients always enter through a member, which authenticates the key,
  enforces limits, records usage, and forwards to the worker (one hop —
  small next to inference time; it keeps the worker's attack surface to
  one signed port).
- **Its own information is its own.** A worker may publish changes to its
  own peer record (name, addresses) and descriptor; members accept those
  fields and nothing else from it (never its role, never another node's
  record).
- **One command, configured by the member.** "Add a worker" asks for a
  name and, optionally, the address your computers use to reach it (blank =
  the address it connects from). It shows one line to paste on the worker:
  `llbox join <code>` (since phase 19b, the same line as for a member). The code carries the member's addresses, the name,
  the port and the worker's address. The worker writes its config (UI off,
  mesh port open, that name), installs itself as a service, starts, and
  joins. The member then checks it can reach the worker back. If it can't,
  it says so in plain words ("open port 8470 in your provider's
  firewall"). Nothing is asked on the worker.
- **A worker can't pull traffic away.** A plain model name that a member
  serves is never routed to a worker. A worker gets plain-name traffic only
  for models no member has, and always gets traffic for its own prefix
  (§8). Unknown roles count as worker (fail closed). Members don't send their
  own descriptor to workers.
- **Worker mounts need their own origin.** A worker's web app (mount) is
  served only with subdomain routing. A path mount would share the gateway
  origin, cookies included, with the user's other mounts. No cookies other
  than those for that mount are forwarded to a worker.
- **Rejoining isn't blocked.** A fresh code is the owner's consent: joining
  with it lifts an earlier removal of that computer.
- Removing a worker revokes its key; its installs and files stay on the
  machine.

### Joining and backups

- **One command for any computer.** "Link a computer" (or `llbox link invite
  [--worker] [--name] [--address] [--port] [--ui on|local|off]`) makes a code
  for a member or a worker. Either way it shows one line to paste on the new
  machine: `llbox join <code>`. The code carries the role, optionally a name,
  an address, a port, and for a member the web page mode on the new computer
  (on / only on that computer / off; default = the inviter's mode; a worker's
  is always off). `llbox join <code> [--data-dir] [--foreground] [--yes]
  [--user|--system]` sets the machine up from it: it refuses a machine that is
  already linked, says (and asks, unless `--yes`) that a member join replaces
  the machine's own accounts with the group's, writes config.yaml (name, link
  port opened, web page mode, addresses), installs and starts the service (or
  runs in the window with `--foreground`), joins through the control socket
  and prints plain results (a worker or a member given an address is probed;
  an unreachable one that keeps a reverse link is fine). A member then adopts
  everything replicated, so a new computer starts with the group's accounts,
  keys, settings, catalogs, library and preferences. The old `llbox worker`
  command is gone. `llbox link join` stays for a computer that's already
  running (it does only the linking).
- **Backups.** Each node packs its backed-up data (the class above) into a
  *bundle*: gzip of one JSON document `{version, node, created_at, hash,
  data}`; the hash covers `data` only, so an unchanged configuration has an
  unchanged hash. Secrets never go in: the secrets table and secret-typed
  recipe inputs are left out (their names are kept so a restore can say what
  to enter again), config keys that look like secrets (token, password, key,
  cookie, session, auth, credential, private, ...) and URLs with credentials
  are dropped, and so are sessions, accounts, keys, files, logs, history,
  tasks, widget storage and usage. The bundle is published as a replicated
  record of kind `backup` keyed by the node's own id (one writer), as an
  envelope `{v, node, created_at, hash, size, too_big, data}`. Members keep the
  latest of every node, workers included. Nothing applies another node's
  bundle. It is made when the configuration changes (looked at once a minute,
  which debounces edits) and at least daily (a new `created_at` with the same
  hash), and skipped when the hash is unchanged. A node that isn't linked
  makes none. Compressed, a bundle is capped at 20 MB; a bigger one is not
  published, a short `too_big` stand-in is, and the card says "Backup too big".
  Transport: sync answers and backup answers may be up to about 28 MB (other
  mesh answers stay at 4 MB); a record bigger than the 1 MB batch budget goes
  alone, after which the rest follows.
- **Trust.** Members accept a backup record from any member (all members are
  trusted), checked against the id it is filed under. From a *worker* a member
  accepts only the record whose key is that worker's own id (like the worker's
  own peer record); it restamps it with its own clock and never applies it.
  Members never send backup records to workers (workers get peer records only,
  also in the join answer, which leaves backups out for everyone and lets
  them arrive through ordinary sync). The one exception is a replacement
  worker, below. The UI shows "Backed up 5 minutes ago (1.2 MB)", "No backup
  yet" or "Backup too big" on each card, and "Download backup" (mesh.manage)
  gives the raw gzip.
- **Replacing a computer.** On an *offline* computer's card (or `llbox link
  replace <computer> [--without-restore]`), "Replace this computer"
  (mesh.manage) explains what happens and makes a code with the same role as
  the old one, carrying its node id. An online computer is refused (409), and
  so is one with no backup (409; "replace without restoring" then takes over
  the name and prefix only). `llbox join <code>` on the new machine joins
  with its own new identity. When the code is used the inviter revokes the old
  identity (so it can't come back; a fresh code would be needed) and gives
  the new one the old name, prefix and role. Right after joining, the new
  node fetches the old bundle from the inviter (a signed `GET /mesh/backup`;
  a member may read any backup, a worker only that of the computer it replaces
  and only for a day) and restores it: model settings, layers, profiles, panel
  overlays, rules and groups, and the safe config keys (name, web page mode,
  models folder only if that path is valid here, base domain; never listen
  addresses, admin allow-lists or secrets), then reinstalls each engine from
  its saved recipe and inputs as ordinary install tasks (progress in
  Activity; one that can't start is listed in plain words and the rest
  continue). Models download again when needed (phase 11). It ends with what
  was restored, what needs attention (each secret name that existed, e.g. "Set
  your Hugging Face token again"; elevated-command approvals; a restart for a
  changed name or folder) and what was skipped. A replacement worker gets
  its predecessor's bundle onto itself and nothing else.
  **After the restore returns**, the report is kept on the computer (the local
  setting `restore.report`, never replicated, with what it takes to retry each
  engine: its recipe and the non-secret choices) and each engine's state is
  updated as its install finishes or fails: queued, installing, done, failed
  (with the install's own plain reason). The Home page shows a notice while
  anything is left: the engines that failed, each with its reason and "Try
  again", the "needs attention" list, and "Dismiss"
  (`GET /api/v2/restore`, `POST /api/v2/restore/retry {id}`,
  `DELETE /api/v2/restore`; reading needs `installs.read`, the others
  `installs.manage`; not recorded as mesh data). An engine still queued when
  llbox restarted is shown as "Not reinstalled" with Try again. These routes
  follow the computer switcher, so a member sees a worker's notice by viewing
  that worker (workers have no page of their own); a worker's own custom
  recipes are never run from a backup, so those have no Try again.

### Addresses and routing

- **Addresses:** each node advertises an ordered list (`mesh.addresses`:
  e.g. LAN, VPN, public). A node may also pin addresses for one specific
  peer ("reach *workshop* at 10.8.0.3"). Links are **directed**: A reaching B
  says nothing about B reaching A. Each node probes and remembers which
  address works for each peer.
- **Indirect links (relaying):** a node's descriptor lists the peers it
  reaches right now (`reach`: id and age in seconds; at its own addresses
  that just worked, or through a connection the peer holds open to it; never
  through a relay), and a node keeps what each *member* said for two minutes
  (a worker's list is never kept: workers don't relay). `hops()` is the one
  place that picks the way to a peer: its own addresses, then its reverse
  link, then relays: paths of at most 3 links (2 relays) over members, found
  from this node's own links and the stored lists; the target may be a
  worker. Fewer links first, then the relay that worked last, then name; a
  failed way falls through to the next (a relay that doesn't answer is
  skipped like a bad address). Replicated records already spread along any
  path, since every node re-serves the records it holds.
  *How:* the origin signs the request once, for the final node (`Llbox-To`,
  nonce, body hash), exactly as for a direct call, and sends it to the first
  relay as `METHOD /mesh/relay/<final>/mesh/<original path>`. That hop
  request is signed again, ordinary mesh signing from the previous hop to the
  relay (so plain HTTP between them is still authenticated, and replays are
  caught), with the original signature headers in `Llbox-Inner` and the
  relays so far in the hop's signed on-behalf field (`relay:id,id`; repeated
  as `Llbox-Via` for the final node, which ignores it). The relay refuses
  unless the previous hop and the origin (whose inner signature it checks
  itself) are known, non-removed *members*, and the final node is a known,
  non-removed peer; refuses if it is already on the list, the origin is, the
  previous hop isn't the last relay named, or it would be a third relay;
  only sync, poke and a tunnel (below) can pass. It then
  forwards the original request unchanged (method, path, signature
  headers) by its own `hops()` for the final node, avoiding nodes already
  visited, and streams the answer back untouched: the origin checks the
  final node's response signature, so a relay can't alter it. Bodies stream
  (a small one is kept so another way can be tried) and cancellation reaches
  the final node. A relay rate-limits each
  origin (40 requests/s, burst 80, 128 at once). The final node verifies as
  for any request, by the origin's role. Peers show `via: "relay"` and
  `relay: "<name>"`.
- **Tunnels (end to end through relays and reverse links).** Everything that
  streams (forwarded `/mesh/api/` and `/mesh/gateway/` traffic, WebSocket
  upgrades) goes through one mechanism: a byte pipe between the origin and
  the final node, with pinned TLS inside. The origin sends a signed
  `POST /mesh/tunnel` for the final node: an upgrade (`Upgrade: llbox-tunnel`,
  answered 101) on an HTTP/1.1 hop, one full-duplex stream on an HTTP/2 hop (a
  reverse link). A relay takes it through the same hop wrapper as any relayed
  request (inner signature, via list, loop/role/length checks, rate limits),
  opens the next leg itself (trying its ways in order) and then only copies
  bytes both ways; its target is only ever a known, non-removed peer, reached
  at that peer's own addresses or connection. The final node answers signed
  for the request's nonce. Then the origin is the TLS client and the final
  node the TLS server over the pipe, using the node-key certificate of §15
  *Encryption* (the origin accepts only a certificate made from the final
  node's pinned key; TLS 1.3, always on, whatever the outer links' setting).
  So a relay can't read the traffic, can't answer in the final node's place,
  and a changed or truncated stream is an error at the origin, never altered
  data. Inside the pipe the origin sends ordinary signed HTTP/1.1 requests,
  served by the normal mesh handler chain (every signature, role and
  revocation check applies) but only requests signed by the tunnel's origin and
  only for `/mesh/api/` and `/mesh/gateway/`: no other path, no other signer, no
  nested tunnel. Only members open tunnels as origin (a worker never; the
  target may be a worker). The ends frame the pipe (data and keepalive frames,
  16 KB at most; a relay never looks at them): each end pings when quiet and gives up
  after 70 seconds without any frame, and a relay closes a pipe that moved no
  byte for 90 seconds, so a quiet but open WebSocket stays open while a dead
  path is noticed end to end. A relay half-closes the other leg when one ends
  cleanly. Each node serves at most 64 tunnels per origin and 256 in all (as
  relay or final node), a leg and the TLS handshake have 15 seconds, and an
  origin keeps at most 64 connections to one node through one way. Removing a
  peer closes every tunnel it is part of at once, at the relay and at both
  ends (a once-per-two-seconds sweep catches anything that raced).
  *How the origin uses it:* a forwarded request that goes by a relay always
  uses a tunnel; over a reverse link, upgrades do, and so does everything
  while the link isn't encrypted (an encrypted link carries ordinary requests
  as before). Tunnels are pooled per final node and way (`http.Transport`), so
  a request doesn't pay a handshake; each request is signed afresh; a way that
  fails before the request was answered falls through to the next (another
  relay, another address). Plain direct links (the owner chose encryption
  *off*) keep unsigned streams, as they always did.
- **Reverse links:** when A reaches B but B can't reach A (A is behind a
  home router, B is a server), A keeps one connection open to B, and B sends
  its requests to A back through it. The requests are still signed end to
  end and encrypted as usual. Sync becomes two-way on whichever link exists.
  A node with no direct or reverse link is reached by relaying. A worker may
  open a reverse link to members, so a worker behind a router needs no open
  port. Its members still call it only with signed member requests, and the
  worker still can't call them.
  *How:* A sends `POST /mesh/reverse` (signed, `Upgrade: llbox-reverse`); B
  answers 101 (response-signed) and the same socket then carries HTTP/2 with
  A as the *server* and B the *client*, so only B can send requests and A has
  no client side on it. A serves them with its normal mesh handler (the full
  llbox middleware chain), restricted to B's own signed `/mesh/` requests. B
  accepts one link per known, non-removed peer (the newest replaces the old
  one; at most 64). A worker takes links only from members. A member also
  opens one to a worker, but only when the worker's answers say it can't reach
  the member (a worker never dials a worker); the worker's requests over it
  face the same role rules as direct ones (sync of peer records, poke; the
  rest 403). That link stays up a while after the worker is removed, so the
  worker still learns it was removed. Removing a peer closes its link at
  once. A opens a link when it has no addresses (to every member it reaches),
  or when B's signed answers carry `Llbox-Reach: no` (B's last try at A's
  addresses failed, or it has none); it drops the link two minutes after B
  stops saying so. B uses A's addresses first, except while its last try
  failed: then the link comes first and the addresses are retried quietly
  every minute. HTTP/2 has no protocol upgrades, so WebSocket upgrades (and,
  on a link that isn't encrypted, every forwarded request) go through a tunnel
  over the link.
- Relays are members, so they see what they pass on whole: sync and poke
  (replicated data every member holds anyway). They do *not* see forwarded
  prompts, replies, API calls or WebSocket traffic: that goes through a tunnel,
  encrypted end to end with the final node's pinned key, so a relay only sees
  who talks to whom and how many bytes. The outer hops keep their own
  encryption setting (§15 *Encryption*); the tunnel's inner TLS is always on.
- **Public address:** one net-wide setting (Settings → Network, replicated),
  used for share links and the addresses shown to people; any member can
  serve any share link, so it's usually the one internet-facing node.
  `network.public_url` in a node's config overrides it for that node.
- The address a node is reached at by its peers is set in `llbox init`, in
  the UI (Network → This computer), or in config.

## 16. Frontend

**Stack:** React 19 · TypeScript · Vite · Tailwind v4 · shadcn/ui (Radix) ·
TanStack Query + Router · Motion · CodeMirror 6 (YAML/INI with schema
completion) · cmdk (⌘K palette) · uPlot (fast charts). Embedded in the binary.

**Navigation:**

- **Home** — node overview + pinned panels
- **Models** — library, load/unload, settings editor · *Files & Downloads*
- **Engines** — installs (runners + services) with their panels · *Catalog*
- **Activity** — tasks, events, logs, request history
- **Network** — your nodes, pairing
- **Access** — accounts, API keys, limits & usage
- **Settings** — rules & groups, profiles, catalogs, secrets, appearance, simple/advanced

Top bar: node switcher · loaded-model pill · ⌘K · task indicator.

**Optional features:** things most people never need are off by default and
listed in Settings → *Your features*, each with one sentence on what it adds:
cost estimates & pricing (and later cheapest/fastest routing), limits &
spend caps, macros in settings, linking computers (Network), workers,
actions & panel editing, raw engine flags.

- **Per person.** Each account has its own switches, kept in a replicated
  per-account preferences record (`prefs.<account id>`, a setting family like
  benchmarks; other UI preferences join it later), so a person sees the same
  screens on every computer and nobody else's choices change them. Any
  signed-in account may change its own; switching never grants a capability,
  which still gates everything. An administrator can set another account's
  (`PUT /api/v2/settings/features/accounts/{name}`, `llbox features
  --account`).
- **Basic or Advanced when an account is made.** The setup page (first owner)
  and Access → Add a person both have a Basic / Advanced toggle, Basic by
  default: Basic leaves every switch off, Advanced turns them all on. There is
  no shared default. `llbox init` asks "Just the basics, or show advanced
  features?"; the answer is kept on that computer only (never replicated) until
  the owner exists and only pre-selects the toggle on the setup page; the owner
  gets it if setup is completed without changing it. (Run later on a node
  that has an owner, it sets the owner's switches.) `llbox features [name
  on|off] [--account NAME]` shows and edits one account's, the owner's by
  default.
- **In use beats off.** A feature something already depends on (a key with a
  limit, a linked computer) shows as on for everyone, with the reason, and its
  switch can't be turned off. Off only hides UI; it never changes behaviour or
  security.
- **Server effect.** Some features also do something on the server (today
  only *costs*, which gates the routing suffixes). `features.ServerOn(name)`
  says it is on when any enabled account has it on, or it is in use;
  `GET /api/v2/settings/features` returns it as `server_on` beside the
  caller's own switch and `in_use`, and the page explains it to administrators
  ("On for the server because alice uses it").

- **Preferences follow you.** The same per-account record
  (`prefs.<account id>`) also holds `ui` (theme, the tab last open on a
  page, list choices such as how Models are grouped, the Usage unit) and
  `last` (the page and `?on=` computer the person was last on).
  `GET/PATCH /api/v2/me/prefs` (accounts only; PATCH merges keys, `null`
  removes one; at most 64 KB). The UI keeps them in `usePref(key, default)`:
  a query of `/me/prefs` with localStorage only as a first-paint cache, the
  server's value winning, writes debounced about 3 s and sent when the page is
  hidden. When the app opens at the start page (`/` with nothing after it) it
  goes to `last` (replace); a deep link always wins; an `?on=` computer that is
  offline or gone is dropped; sign-in and setup pages are never saved. Node-local
  things (pinned panels) stay out of it.

- **Problems at their line.** Wherever people edit YAML or an .ini (recipes,
  the scheduling policy, models.ini import and the shared .ini files), the
  editor checks the text a moment after typing stops with
  `POST /api/v2/check/{recipe|ini|policy}` (nothing is saved, started or
  imported; not recorded in request history) and marks each problem: a dot in
  the gutter, an underline, the message on hover, and a list under the editor
  that jumps to the line. Problems come back as `{line, column, severity,
  message}`; a problem about the whole text has no line and shows in the list
  only. Recipe and policy Save is held back while the text has errors.
  A recipe that is written correctly also gets **warnings** from planning it on
  this computer: a requirement that isn't met, nothing under `source` that fits,
  an expression that can't be worked out, and `inputs.name` where no input has
  that name (`recipe.CheckPlan`). Warnings show with a triangle and a wavy
  underline (errors: red circle) and never hold back Save. The check only
  evaluates expressions: nothing is downloaded, written or run, and it uses
  the hardware facts already detected (until the first detection it adds no
  warnings rather than probing the machine).
- **Removing an engine** (`DELETE /api/v2/installs/{id}`) says first what
  goes (`GET .../removal`): it stops a running engine, deletes its folder (only
  a direct child of the installs folder, never through a link), its panel
  layout and saved panel data, its sudo approval and its install/update
  history. Models that use it need an answer: `?models=delete` removes them
  and their settings layers and profile; `?models=keep` leaves them, which
  then say they need an engine. An install still being built is refused.
  Model files on disk are never touched.
- **Updating from a newer recipe.** An install made from your shared recipes
  or a remote catalog shows when the recipe moved on; "Update to the newer
  recipe" first shows the versions (old to new) and what differs (steps,
  options, where it's fetched from, how it starts) from
  `GET .../update-plan?to=library|catalog`, then applies it with
  `POST .../update {"to_library"|"to_catalog": true}`.

Light/dark themes, responsive down to phone width.

## 17. Import & Migration

Generic importers only:
- **llama.cpp `models.ini` import/export** (§4).
- Built-in recipes for common engines and services (llama.cpp, vLLM, SGLang,
  ComfyUI, Unsloth Studio) are included in the default catalog.

## 18. Phases

0. ✅ Repo: git init, `.gitignore`, module layout.
1. ✅ **Foundation:** module layout, config.yaml, SQLite + migrations, the two
   ports + HTTP hardening + trusted proxies, accounts + login + sessions,
   permission model, hashed keys, request history, SSE,
   `install / uninstall / doctor` (incl. exposure report), single instance.
2. ✅ **Recipes:** detect, recipe parser + expr, install pipeline + tasks, launch
   + param mapping, lifecycle (free/stop/prefer). Port llama.cpp, vLLM,
   sglang, ComfyUI recipes.
3. ✅ **Models & files:** structured models/profiles, params catalog, `hf` picker
   + progress.
4. ✅ **Scheduling:** resources, groups, rules, planner, dry-run.
5. ✅ **Gateway & access:** protocol adapters, route table, key scopes + limits
   + usage units, metrics/TPS, share links.
6. ✅ **Actions & widgets:** action kinds, built-in + declarative + custom widgets.
7. ✅ **MCP.**
8. ✅ **Frontend** (built against the API as phases land; starts after 2).
9. ✅ **Mesh & sharing:** descriptors + replication + counters, share codes,
   bundles, catalogs, trust review.
10. ✅ Default catalog repo with recipes for the owner's current setup (`catalog/`).
11. ✅ **Portable settings:** models-folder-relative paths, macros in settings
    and `.ini`, Hugging Face references with on-demand downloads, portable
    INI/share paths, path autocomplete, Problems check.
12. ✅ **Console lifecycle:** control socket, `llbox init`, `status`, `link …`,
    UI modes (`on/local/off`).
13. ✅ **Addresses:** address lists, per-peer addresses, probing, net-wide
    public address.
14. ✅ **Workers:** worker pairing, filtered replication, member-only trust,
    worker management through the mesh.
    14c. ✅ **Worker setup & mesh encryption:** `llbox worker <code>` (now `llbox join <code>`) set up by
    the member, workers own their name/addresses, rejoin after removal,
    built-in TLS with pinned keys (auto/always/off, required on public paths unless a node opts out), computer prefixes for model names.
15. ✅ **Indirect links:** reachability in descriptors, reverse links, relaying over members.
16. ✅ **Shared state:** mesh-wide usage from replicated counters (per
    computer, "as of"), transitive counter gossip, replicated hourly request
    rollups, last-known descriptors for offline computers, pricing as a
    replicated setting.
17. ✅ **Optional features & cost estimates:** Settings → Your features
    (per account, replicated; Basic/Advanced when an account is made; "in use"
    forces a feature on; `ServerOn` for server effects), `llbox init
    --features` and `llbox features [--account]`, per-computer
    pricing with hourly cost, cost per token from measured speed or
    benchmarks, `tokens_cached` unit, estimated and running cost on Usage.
18. ✅ **Routing choice & preferences:** `:cheap` / `:fast` suffixes on plain
    model names (costs feature); pricing as one record per computer;
    replicated per-account UI preferences and last state (resume on another
    computer).
19. ✅ **Joining, shared library and backups:** shared recipe book and `.ini`
    files (19a); `llbox join <code>` for members and workers, per-node config
    backups kept by every member, "Replace this computer" restore (19b).

## 19. Testing strategy

- **Unit tests** per package (table-driven, `-race`), injected clocks for
  anything time-based, cheap argon2 params in tests only.
- **Integration tests** through the real handler chain (`httptest`) for every
  API route: auth, permissions, CSRF, history, SSE.
- **Contract tests** for recipes against fixture hardware profiles (no real
  builds), and protocol adapters against recorded upstream responses.
- **Fuzzing** for every parser (recipe YAML + expressions, INI, share
  bundles, adapters, X-Forwarded-For).
- **CI:** vet, `govulncheck`, test on linux/macOS/windows, cross-compile the
  full GOOS×GOARCH matrix, frontend typecheck + tests.

## 20. Open questions

1. ~~Default catalog repo URL~~ — `https://raw.githubusercontent.com/amenyxia/llbox/main/catalog/index.yaml`, set by `scripts/build.sh` (resolved).
