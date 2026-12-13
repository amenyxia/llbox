import { Link } from "@tanstack/react-router";
import { Activity, KeyRound, Network, Settings, Terminal } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Table } from "@/components/ui/misc";
import { BulletList, Callout, CodeBlock, GlossaryGrid, Section, StepList, type TopicDef } from "./shared";

const API_KEY_GRANTS_JSON = `{
  "name": "laptop-coding",
  "grants": {
    "models": ["qwen*", "*-8b", "re:^qwen3-(8|14)b$", "d:qwen*", "s:*"],
    "protocols": ["openai", "anthropic"],
    "mounts": [],
    "nodes": ["desktop", "server"],
    "choose_computer": true,
    "capabilities": ["system.read", "models.read", "models.load"]
  },
  "allow_cidrs": ["192.168.1.0/24", "100.64.0.0/10", "127.0.0.1/32"]
}`;

const SCHEDULING_YAML_EXAMPLE = `# Named groups & coexistence behavior (swap | exclusive | persistent | shared)
groups:
  chat:
    mode: swap          # only one chat model loaded at a time
    members: ["qwen*", "llama*"]
  embeddings:
    mode: shared        # coexists in VRAM alongside chat models
    members: ["nomic-embed*"]
  image-gen:
    mode: exclusive     # evicts other groups when loaded
    members: ["comfyui", "flux*"]

# Higher priority models resist eviction when VRAM is tight
priority:
  "nomic-embed*": 10

# Always reserve VRAM/RAM headroom for the OS and desktop
reserve:
  gpu0: 1GiB
  ram: 4GiB

# Idle timeouts, conditional evictions & max loaded limits
rules:
  - idle:
      group: chat
      after: 30m
      via: free
  - when: '\${{ "image-gen" in loading.groups }}'
    evict:
      group: chat
      via: stop
  - max_loaded: 3`;

const CURL_HOTSWAP = `# First replace the llbox binary on disk (when supervised by systemd/launchd), then run:
curl -X POST http://localhost:8470/api/v2/system/hotswap \\
  -H "Authorization: Bearer llb_..."`;

const CURL_OPENAI = `curl http://localhost:8471/v1/chat/completions \\
  -H "Authorization: Bearer llb_..." \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "qwen3:8b",
    "messages": [{"role": "user", "content": "Summarize how VRAM eviction works."}]
  }'`;

const CURL_OPENAI_TRANSCRIPTION = `curl http://localhost:8471/v1/audio/transcriptions \\
  -H "Authorization: Bearer llb_..." \\
  -F file=@audio.wav \\
  -F model=whisper-large`;

const CURL_ANTHROPIC = `curl http://localhost:8471/anthropic/v1/messages \\
  -H "x-api-key: llb_..." \\
  -H "anthropic-version: 2023-06-01" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "qwen3:8b",
    "max_tokens": 512,
    "messages": [{"role": "user", "content": "Write a Go table-driven test."}]
  }'`;

const CLAUDE_CODE_ENV = `export ANTHROPIC_BASE_URL="http://localhost:8471/anthropic"
export ANTHROPIC_API_KEY="llb_..."`;

const MCP_STDIO_JSON = `{
  "mcpServers": {
    "llbox": {
      "command": "llbox",
      "args": ["mcp"],
      "env": {
        "LLBOX_API_KEY": "llb_..."
      }
    }
  }
}`;

const MCP_HTTP_JSON = `{
  "mcpServers": {
    "llbox": {
      "type": "http",
      "url": "http://localhost:8470/mcp",
      "headers": {
        "Authorization": "Bearer llb_..."
      }
    }
  }
}`;

export const OPS_TOPICS: TopicDef[] = [
  {
    id: "activity",
    title: "Activity & Logs",
    summary: "Background tasks, request history metrics (TTFT, tok/s), usage stats charts, live event stream, and daemon system logs.",
    icon: <Activity />,
    appRoute: { to: "/activity", label: "Open Activity" },
    keywords: [
      "activity",
      "events",
      "history",
      "requests",
      "stats",
      "charts",
      "ttft",
      "tokens",
      "tok/s",
      "tasks",
      "logs",
      "system log",
      "privacy",
    ],
    subdocs: [
      {
        id: "tabs-and-metrics",
        title: "Monitoring & metrics",
        summary: "Inspect background jobs, request timings (TTFT, tok/s), stats charts, live node events, and daemon system logs.",
        keywords: ["live events", "sse", "request history", "stats", "charts", "24h", "7d", "30d", "tasks", "system log", "ttft", "tok/s", "prompt tokens", "completion tokens", "privacy"],
        render: () => (
          <>
            <Section
              title="Five observability tabs"
              description="Everything happening right now on your node — plus what ran earlier."
            >
              <BulletList
                items={[
                  {
                    label: "Tasks",
                    text: "Tracks background jobs such as Hugging Face downloads, engine installs/builds, and recipe updates with step-by-step progress and a cancel button for active jobs.",
                  },
                  {
                    label: "Requests",
                    text: "A searchable, sortable log of recent API and UI requests showing which model, API key, and computer handled each call, along with status codes and timing breakdowns.",
                  },
                  {
                    label: "Stats",
                    text: "Aggregated usage analytics over 24h, 7d, or 30d windows with hourly tokens and requests charts plus per-model and per-computer breakdowns.",
                  },
                  {
                    label: "Live",
                    text: "A real-time event stream (SSE) showing model loads and unloads, task progress updates, engine instance state changes, and mesh peer events as they happen.",
                  },
                  {
                    label: "System log",
                    text: "Live tail of the llbox daemon log with log-level filtering (All / Info / Warn / Error), search, auto-refresh, and one-click copy.",
                  },
                ]}
              />
            </Section>

            <Section
              title="Understanding Request History metrics"
              description="Plain-English definitions for the numbers shown on every inference call."
            >
              <GlossaryGrid
                items={[
                  {
                    term: "TTFT (Time to First Token)",
                    meaning:
                      "How long you waited from sending the request until the very first response token arrived. This includes any model load wait plus prompt processing time.",
                  },
                  {
                    term: "tok/s (Generation speed)",
                    meaning:
                      "How many output tokens per second the model produced after the first token appeared. Higher means faster streaming replies.",
                  },
                  {
                    term: "Prompt tokens (tokens in)",
                    meaning:
                      "How many tokens were in your input — system instructions, conversation history, tool definitions, and your latest message.",
                  },
                  {
                    term: "Completion tokens (tokens out)",
                    meaning:
                      "How many tokens the model generated in its reply (including reasoning/thinking tokens and tool calls).",
                  },
                ]}
              />

              <Callout tone="info" title="Privacy-first request metadata (no prompt bodies stored)">
                llbox records request metadata, timings, status codes, paths, target model/computer, and token counts — never your prompts or model reply bodies. To debug engine behavior or failed model loads, check the live engine logs on the engine&apos;s page or the daemon log under{" "}
                <Link to="/activity" className="text-accent hover:underline">Activity → System log</Link>.
              </Callout>
            </Section>
          </>
        ),
      },
    ],
  },
  {
    id: "access",
    title: "Access & API Keys",
    summary: "Accounts, built-in and custom roles, sessions, API key creation, grant pattern syntax, CIDR allowlists, limits, and shared links.",
    icon: <KeyRound />,
    appRoute: { to: "/access", label: "Open Access" },
    keywords: [
      "access",
      "accounts",
      "users",
      "roles",
      "capabilities",
      "sessions",
      "permissions",
      "api key",
      "keys",
      "prefix",
      "grants",
      "regex",
      "glob",
      "cidr",
      "limits",
      "spend",
      "rate limit",
      "share",
    ],
    subdocs: [
      {
        id: "accounts-and-roles",
        title: "Accounts & roles",
        summary: "Manage user accounts, built-in vs. custom capability roles, and active browser or CLI sessions.",
        keywords: [
          "accounts",
          "roles",
          "capabilities",
          "models.read",
          "models.load",
          "models.edit",
          "installs.read",
          "installs.manage",
          "actions.run",
          "files.read",
          "files.manage",
          "mounts.use",
          "shares.create",
          "keys.manage",
          "keys.admin",
          "accounts.manage",
          "history.read",
          "settings.manage",
          "mesh.manage",
          "system.read",
          "sessions",
          "revoke",
        ],
        render: () => (
          <>
            <Section
              title="Accounts, roles & sessions"
              description="Control who can sign into the web UI and which actions they are allowed to take."
            >
              <BulletList
                items={[
                  {
                    label: "Accounts",
                    text: "Create and manage user accounts, reset passwords, or disable access for teammates or household members without sharing an owner login.",
                  },
                  {
                    label: "Built-in vs. custom roles",
                    text: "Start with built-in roles (Owner, Operator, or Viewer) or create custom roles tailored to specific teammates by combining granular capabilities.",
                  },
                  {
                    label: "Active sessions",
                    text: "Inspect signed-in browser and CLI sessions and revoke individual sessions immediately if a device is lost or no longer trusted.",
                  },
                ]}
              />
            </Section>

            <Section
              title="Role capability reference"
              description="Capabilities you can assign to custom roles or scoped management/MCP API keys."
            >
              <Table>
                <thead>
                  <tr>
                    <th>Capability</th>
                    <th>What it allows</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td><code>system.read</code></td>
                    <td className="text-muted">View node status, hardware telemetry, daemon logs, and linked computers.</td>
                  </tr>
                  <tr>
                    <td><code>models.read</code></td>
                    <td className="text-muted">View configured models, presets, and active status.</td>
                  </tr>
                  <tr>
                    <td><code>models.load</code></td>
                    <td className="text-muted">Load, unload, and test models in the Playground or via management/MCP tools.</td>
                  </tr>
                  <tr>
                    <td><code>models.edit</code></td>
                    <td className="text-muted">Create, modify, or delete model entries, presets, and parameter layers.</td>
                  </tr>
                  <tr>
                    <td><code>installs.read</code></td>
                    <td className="text-muted">View installed engines, services, catalogs, and background tasks.</td>
                  </tr>
                  <tr>
                    <td><code>installs.manage</code></td>
                    <td className="text-muted">Install, update, start, stop, or remove runner engines and services from Catalog.</td>
                  </tr>
                  <tr>
                    <td><code>actions.run</code></td>
                    <td className="text-muted">Run recipe actions and configure panel settings on engines.</td>
                  </tr>
                  <tr>
                    <td><code>files.read</code></td>
                    <td className="text-muted">Browse local model directories and inspect files on disk.</td>
                  </tr>
                  <tr>
                    <td><code>files.manage</code></td>
                    <td className="text-muted">Download Hugging Face weights, upload files, pull from peers, and delete local model files.</td>
                  </tr>
                  <tr>
                    <td><code>mounts.use</code></td>
                    <td className="text-muted">Open and use installed service web apps mounted on the gateway.</td>
                  </tr>
                  <tr>
                    <td><code>shares.create</code></td>
                    <td className="text-muted">Create and revoke temporary read-only share links for recipes and model presets.</td>
                  </tr>
                  <tr>
                    <td><code>keys.manage</code></td>
                    <td className="text-muted">Create, edit, rotate, and revoke your own API keys.</td>
                  </tr>
                  <tr>
                    <td><code>keys.admin</code></td>
                    <td className="text-muted">Manage every account&apos;s API keys, rate limits, and spend quotas.</td>
                  </tr>
                  <tr>
                    <td><code>accounts.manage</code></td>
                    <td className="text-muted">Create, update, disable, or delete user accounts and custom roles.</td>
                  </tr>
                  <tr>
                    <td><code>history.read</code></td>
                    <td className="text-muted">Inspect request history timings and token metrics.</td>
                  </tr>
                  <tr>
                    <td><code>settings.manage</code></td>
                    <td className="text-muted">Edit scheduling policy, pricing, node exposure, memory cache, and trigger binary hotswaps.</td>
                  </tr>
                  <tr>
                    <td><code>mesh.manage</code></td>
                    <td className="text-muted">Invite, replace, configure prefixes/encryption, and remove linked computers on the mesh.</td>
                  </tr>
                </tbody>
              </Table>
            </Section>
          </>
        ),
      },
      {
        id: "api-keys-and-grants",
        title: "API keys, grants & syntax",
        summary: "Create scoped API keys with wildcard, glob, regex, and node-pinned model grants, custom prefixes, CIDR rules, and limits.",
        keywords: ["api key", "llb_", "prefix", "grant", "wildcard", "glob", "re:", "regex", "d:", "s:", "choose_computer", "cidr", "expiry", "rate limit", "spend", "shared links"],
        render: () => (
          <>
            <Section
              title="Creating an API key"
              description="Issue a dedicated secret for any AI app, script, or coding assistant."
              badge="4 steps"
            >
              <StepList
                steps={[
                  {
                    title: "Open Access → API keys",
                    body: (
                      <>
                        Go to <Link to="/access" className="text-accent hover:underline">Access</Link> and select{" "}
                        <strong>Create key</strong>.
                      </>
                    ),
                  },
                  {
                    title: "Name the key & pick allowed clients / capabilities",
                    body: (
                      <>
                        Give it a clear label (like <em>Cursor laptop</em> or <em>Claude Code</em>). Under{" "}
                        <strong>Which kinds of clients</strong>, check <strong>OpenAI-style apps</strong> (<code>/v1/*</code>) and/or{" "}
                        <strong>Anthropic-style apps</strong> (<code>/anthropic/v1/*</code>), or leave both unchecked to allow any inference
                        protocol. If the key also needs <strong>MCP</strong> (<code>/mcp</code>) or management API access, turn on{" "}
                        <strong>Let it manage llbox itself</strong> and check the capabilities it needs (such as <code>system.read</code>,{" "}
                        <code>models.read</code>, and <code>models.load</code>).
                      </>
                    ),
                  },
                  {
                    title: "Optionally scope models, nodes, or limits",
                    body: "Grant all models with * or restrict the key to specific model patterns, linked computers, IP/CIDR subnets, expiry dates, or rate/spend caps. Use the live key preview tester to verify access.",
                  },
                  {
                    title: "Copy the secret once",
                    body: "llbox hashes API keys immediately after creation and never displays the full secret again. Store it in your app config or password manager.",
                  },
                ]}
              />
            </Section>

            <Section
              title="Concrete grant syntax reference"
              description="Pattern matching rules for model grants, node pinning, and custom key prefixes."
            >
              <Table>
                <thead>
                  <tr>
                    <th>Pattern / Rule</th>
                    <th>Example</th>
                    <th>Behavior</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td>Wildcard all models</td>
                    <td><code>*</code></td>
                    <td className="text-muted">Allows every model on permitted computers.</td>
                  </tr>
                  <tr>
                    <td>Prefix / glob match</td>
                    <td><code>qwen*</code>, <code>*-8b</code></td>
                    <td className="text-muted">Matches model IDs using standard shell-style <code>*</code> and <code>?</code> globs.</td>
                  </tr>
                  <tr>
                    <td>Regex match</td>
                    <td><code>re:^qwen3-(8|14)b$</code></td>
                    <td className="text-muted">Matches using a Go regular expression prefixed with <code>re:</code>.</td>
                  </tr>
                  <tr>
                    <td>Node-pinned glob</td>
                    <td><code>d:qwen*</code>, <code>s:*</code></td>
                    <td className="text-muted">Restricts the pattern to a specific computer prefix (such as <code>d:</code> or <code>s:</code>).</td>
                  </tr>
                  <tr>
                    <td>Custom key prefix</td>
                    <td><code>acme_</code>, <code>lab-</code></td>
                    <td className="text-muted">
                      2–16 ASCII characters starting with a letter/digit and ending in <code>_</code> or <code>-</code> (set via{" "}
                      <strong>Key prefix</strong> in <Link to="/access" className="text-accent hover:underline">Access → API keys</Link>). Existing{" "}
                      <code>llb_</code> keys continue to work alongside custom prefixes.
                    </td>
                  </tr>
                </tbody>
              </Table>

              <CodeBlock title="Example API key grant & CIDR allowlist structure" code={API_KEY_GRANTS_JSON} />

              <BulletList
                items={[
                  {
                    label: "IP/CIDR allowlists",
                    text: (
                      <>
                        Pin a key to trusted networks such as <code>192.168.1.0/24</code> (LAN), <code>100.64.0.0/10</code> (Tailscale/CGNAT), or{" "}
                        <code>127.0.0.1/32</code> (localhost only).
                      </>
                    ),
                  },
                  {
                    label: "Expiry dates & rate/token/spend limits",
                    text: "Set an automatic expiration timestamp and enforce requests-per-minute (RPM), concurrency, or daily/monthly token and spend caps per key.",
                  },
                  {
                    label: "Shared links",
                    text: "Share selected model configs or presets via read-only links without exposing API keys, account logins, or Hugging Face tokens.",
                  },
                ]}
              />
            </Section>
          </>
        ),
      },
    ],
  },
  {
    id: "network",
    title: "Network & Mesh",
    summary: "Linking multiple computers, own computer vs. worker isolation, encrypted config backups, machine replacement, and 0-downtime hotswap.",
    icon: <Network />,
    appRoute: { to: "/network", label: "Open Network" },
    keywords: [
      "network",
      "mesh",
      "link",
      "join",
      "invite",
      "peer",
      "worker",
      "prefix",
      "backup",
      "restore",
      "replace",
      "hotswap",
      "zero downtime",
    ],
    subdocs: [
      {
        id: "linking-computers",
        title: "Linking computers & workers",
        summary: "Connect desktops, laptops, and dedicated GPU workers into a unified mesh with short node prefixes.",
        keywords: ["llbox link invite", "llbox join", "llbox status", "prefix", "d:", "s:", "m:", "own computer", "worker"],
        render: () => (
          <>
            <Section
              title="Linking multiple computers step-by-step"
              description="Combine desktops, laptops, and GPU servers into one unified gateway."
              badge="4 steps"
            >
              <StepList
                steps={[
                  {
                    title: "Generate an invite",
                    body: (
                      <>
                        Open <Link to="/network" className="text-accent hover:underline">Network → Link a computer</Link> or run{" "}
                        <code>llbox link invite</code> in a terminal on an existing node.
                      </>
                    ),
                  },
                  {
                    title: "Run the join command on the second computer",
                    body: (
                      <>
                        Paste and run <code>llbox join &lt;code&gt;</code> on the new machine. Peers connect automatically over LAN, VPN, or encrypted NAT relay.
                      </>
                    ),
                  },
                  {
                    title: "Pick its short prefix",
                    body: (
                      <>
                        Assign a memorable short prefix such as <code>d:</code> (desktop), <code>s:</code> (server), or <code>m:</code> (Mac) so you can target that machine explicitly in model strings like{" "}
                        <code>d:qwen3:8b</code>.
                      </>
                    ),
                  },
                  {
                    title: "Verify it appears online",
                    body: (
                      <>
                        Run <code>llbox status</code> over SSH or confirm the peer shows Online in{" "}
                        <Link to="/network" className="text-accent hover:underline">Network</Link> and the top-bar computer switcher.
                      </>
                    ),
                  },
                ]}
              />
            </Section>

            <Section
              title="Own computer vs. Worker"
              description="Choose the right trust level when linking another machine."
            >
              <GlossaryGrid
                items={[
                  {
                    term: "Own computer (full peer)",
                    meaning:
                      "Your personal machines. Syncs accounts, API keys, presets, UI preferences, and encrypted config backups so every machine shares your setup.",
                  },
                  {
                    term: "Worker (isolated compute)",
                    meaning:
                      "Borrowed or dedicated GPU boxes. Only runs the engines and models you send to it — never receives your accounts, API keys, Hugging Face tokens, or config backups.",
                  },
                  {
                    term: "What syncs across own computers",
                    meaning:
                      "Accounts, roles, API key hashes/grants, shared .ini presets, scheduling policies, and encrypted configuration snapshots.",
                  },
                  {
                    term: "What always stays local & private",
                    meaning:
                      "Downloaded model weight files, local directory paths, Hugging Face tokens, and runtime GPU state stay on each individual machine.",
                  },
                ]}
              />
            </Section>
          </>
        ),
      },
      {
        id: "backups-and-hotswap",
        title: "Backups & 0-downtime hotswap",
        summary: "Automatic encrypted peer backups, replacing failed hardware via CLI, and zero-downtime binary upgrades.",
        keywords: ["backup", "encrypted", "replace", "llbox link replace", "hotswap", "zero downtime", "8470", "curl"],
        render: () => (
          <>
            <Section
              title="Automatic config backups & replacing a machine"
              description="Recover your setup if hardware fails without rebuilding configs from scratch."
            >
              <BulletList
                items={[
                  {
                    label: "Encrypted peer snapshots",
                    text: "Own computers automatically exchange encrypted configuration backups (model definitions, presets, recipes, and scheduling rules — never weights or raw secrets).",
                  },
                  {
                    label: "Replacing a dead computer",
                    text: (
                      <>
                        Install llbox on the replacement hardware and run <code>llbox link replace &lt;computer&gt;</code> to restore that
                        node&apos;s identity, short prefix, and configuration snapshot onto the new machine (add{" "}
                        <code>--without-restore</code> to take over only the name and prefix).
                      </>
                    ),
                  },
                ]}
              />
            </Section>

            <Section
              title="0-downtime hotswap"
              description="Upgrade the llbox binary while keeping loaded models alive."
              badge="Zero downtime"
            >
              <p className="text-muted">
                When llbox runs under a service manager (such as <code>systemd</code> or <code>launchd</code>), place the upgraded{" "}
                <code>llbox</code> binary on disk and either click <strong>Hotswap / Restart</strong> under{" "}
                <Link to="/settings" className="text-accent hover:underline">Settings → System</Link> or call{" "}
                <code>POST /api/v2/system/hotswap</code>. llbox saves running engine state and restarts cleanly while keeping loaded model
                runners alive in GPU memory so they are re-adopted instead of reloaded from scratch.
              </p>
              <CodeBlock title="Trigger a 0-downtime binary hotswap (management port 8470)" code={CURL_HOTSWAP} />
            </Section>
          </>
        ),
      },
    ],
  },
  {
    id: "settings",
    title: "Settings & Scheduling",
    summary: "Beginner's guide to the Visual Scheduling Editor, scheduling YAML syntax, memory caching, Simple vs. Advanced features, pricing, and appearance.",
    icon: <Settings />,
    appRoute: { to: "/settings", label: "Open Settings" },
    keywords: [
      "settings",
      "scheduling",
      "scheduler",
      "visual editor",
      "groups",
      "coexistence",
      "matrix",
      "eviction",
      "vram",
      "priority",
      "idle",
      "yaml",
      "features",
      "memory cache",
      "pricing",
      "costs",
      "theme",
      "accent",
      "llbox ui",
    ],
    subdocs: [
      {
        id: "visual-scheduling",
        title: "Visual Scheduling Editor",
        summary: "Configure VRAM eviction, Named Groups, the Coexistence Matrix, idle timeouts, model priority, and underlying scheduling YAML.",
        keywords: ["scheduling", "vram", "eviction", "groups", "chat", "embeddings", "image-gen", "coexistence", "matrix", "idle", "priority", "reserve", "yaml"],
        render: () => (
          <>
            <Section
              title="Visual Scheduling Editor (Beginner's Guide)"
              description="Control which models share GPU memory and which ones step aside automatically."
              badge="Visual editor"
            >
              <BulletList
                items={[
                  {
                    label: "Why VRAM eviction matters",
                    text: "GPUs have limited VRAM. When a request asks for a model that isn't loaded yet, the scheduler checks available VRAM (respecting your OS/desktop reserve headroom), decides what can stay loaded alongside it, and evicts lower-priority or least-recently-used models first.",
                  },
                  {
                    label: "Named Groups (Board view)",
                    text: (
                      <>
                        Under <strong>Settings → Scheduling → Visual → Board</strong>, group related models together — for example,{" "}
                        <code>chat</code>, <code>embeddings</code>, and <code>image-gen</code> — and assign a mode (<code>swap</code>,{" "}
                        <code>exclusive</code>, <code>persistent</code>, or <code>shared</code>) instead of configuring every model individually.
                      </>
                    ),
                  },
                  {
                    label: "Coexistence Matrix (Matrix view)",
                    text: (
                      <>
                        Switch to <strong>Matrix</strong> to see pairwise compatibility between every loaded model or service (cells show{" "}
                        <code>OK</code>, <code>Swap</code>, <code>Evict</code>, or <code>Pin</code>). Click any cell to inspect why two targets
                        conflict, swap them, pin a running target, or add an explicit eviction rule.
                      </>
                    ),
                  },
                  {
                    label: "Rules, Reserve & Priority",
                    text: "Set idle timeouts (unload after N minutes of inactivity via free or stop), set per-model/pattern priority numbers so important or frequently reused models resist eviction, add conditional eviction rules, or cap max_loaded. Every change syncs live with the underlying YAML policy.",
                  },
                ]}
              />
            </Section>

            <Section
              title="Scheduling YAML syntax"
              description="The visual editor reads and writes this exact YAML format — copy or edit it directly under Settings → Scheduling → YAML."
            >
              <CodeBlock title="Realistic scheduling policy YAML (groups, coexistence modes, priority, reserve & rules)" code={SCHEDULING_YAML_EXAMPLE} />
              <Callout tone="tip" title="Dry-run before applying">
                Use <strong>Try it first</strong> in{" "}
                <Link to="/settings" className="text-accent hover:underline">Settings → Scheduling</Link> to simulate loading any model and inspect which models would stay loaded or be evicted without touching GPU memory.
              </Callout>
            </Section>
          </>
        ),
      },
      {
        id: "features-and-memory",
        title: "Features, memory cache & appearance",
        summary: "Measured model memory caching, Simple vs. Advanced feature toggles, electricity pricing for :cheap routing, themes, and Web UI binding.",
        keywords: ["memory cache", "vram", "ram", "your features", "simple", "advanced", "ops", "raw_flags", "pricing", ":cheap", "theme", "accent", "llbox ui"],
        render: () => (
          <>
            <Section
              title="Model memory caching"
              description="Real measured VRAM + RAM footprints instead of guesswork."
            >
              <p className="text-muted">
                Rather than guessing memory usage from file size alone, llbox measures the actual VRAM and system RAM a model consumes once loaded (including KV cache and context settings) and caches that footprint for future scheduling plans. You can toggle <strong>Cache measured model memory</strong> on or off — or click <strong>Clear</strong> to reset stored measurements — under{" "}
                <Link to="/settings" className="text-accent hover:underline">Settings → System</Link>.
              </p>
            </Section>

            <Section
              title="Your features, Pricing & Appearance"
              description="Tailor UI complexity, cost-aware routing, theme, and Web UI exposure per account or node."
            >
              <BulletList
                items={[
                  {
                    label: "Your features (Simple vs. Advanced)",
                    text: (
                      <>
                        Start in <em>Just the basics</em> or toggle individual capabilities per account under <strong>Settings → Your features</strong>:{" "}
                        <code>ops</code>, <code>raw_flags</code>, <code>costs</code>, <code>limits</code>, <code>macros</code>, <code>linking</code>,{" "}
                        <code>workers</code>, and <code>customize</code>. Turning on <code>ops</code> reveals operations tools such as scheduling
                        dry-run plans, shared links, key prefixes, and advanced key permissions; <code>raw_flags</code> unlocks raw engine flags,{" "}
                        <code>.ini</code> presets/layers, and recipe forking. Hiding UI panels never disables the underlying APIs.
                      </>
                    ),
                  },
                  {
                    label: "Hourly & electricity pricing (:cheap routing)",
                    text: "Configure an hourly machine rate or power draw (watts × kWh) per computer to estimate cost per million tokens and unlock automatic :cheap model routing across linked nodes.",
                  },
                  {
                    label: "Appearance (Light / Dark / Match my device & accent color)",
                    text: "Switch between Light, Dark, and Match my device themes and pick an accent color under Settings → Appearance.",
                  },
                  {
                    label: "Web UI exposure (llbox ui)",
                    text: (
                      <>
                        Control where the management dashboard listens from the CLI with <code>llbox ui on</code> (LAN/network),{" "}
                        <code>llbox ui local</code> (localhost only), or <code>llbox ui off</code> (headless gateway-only server).
                      </>
                    ),
                  },
                ]}
              />
            </Section>
          </>
        ),
      },
    ],
  },
  {
    id: "api",
    title: "Gateway & API",
    summary: "Default ports (8471 gateway & 8470 management/MCP), OpenAI / Anthropic / MCP endpoints, copyable curl and Claude Code configs, MCP setup, and troubleshooting.",
    icon: <Terminal />,
    keywords: [
      "api",
      "gateway",
      "openai",
      "anthropic",
      "claude code",
      "curl",
      "mcp",
      "claude desktop",
      "cursor",
      "windsurf",
      "multipart",
      "audio",
      "whisper",
      "images",
      "troubleshoot",
      "401",
      "403",
      "404",
      "503",
      "8471",
      "8470",
    ],
    subdocs: [
      {
        id: "openai-and-anthropic",
        title: "OpenAI & Anthropic APIs",
        summary: "Gateway port 8471 vs. management/MCP port 8470, protocol routes, multipart uploads, curl examples, and Claude Code env vars.",
        keywords: ["8471", "8470", "openai", "anthropic", "/v1/", "/anthropic/v1/", "multipart/form-data", "audio", "transcriptions", "images", "curl", "claude code"],
        render: () => (
          <>
            <Section
              title="Ports & HTTP inference endpoints"
              description="Connect any OpenAI-compatible, Anthropic-compatible, or MCP client with your API key."
            >
              <Callout tone="info" title="Ports at a glance">
                The default <strong>Gateway API port is <code>8471</code></strong> (use this for AI apps, OpenAI/Anthropic SDKs, Claude Code, and mounted service web apps). The default <strong>Web UI, Management API &amp; HTTP MCP port is <code>8470</code></strong>.
              </Callout>

              <Table>
                <thead>
                  <tr>
                    <th>Protocol</th>
                    <th>Base URL / Paths</th>
                    <th>Notes</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td>
                      <Badge tone="accent">OpenAI</Badge>
                    </td>
                    <td>
                      <code>:8471/v1/*</code> (e.g. <code>/v1/chat/completions</code>, <code>/v1/completions</code>,{" "}
                      <code>/v1/embeddings</code>, <code>/v1/models</code>, <code>/v1/audio/transcriptions</code>,{" "}
                      <code>/v1/images/edits</code>)
                    </td>
                    <td className="text-muted">
                      Gateway port <code>8471</code>. Send <code>Authorization: Bearer &lt;key&gt;</code>. Supports JSON streaming, tool calling, vision, and{" "}
                      <code>multipart/form-data</code> routes (such as audio transcriptions and image edits).
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <Badge tone="accent">Anthropic</Badge>
                    </td>
                    <td>
                      <code>:8471/anthropic/v1/*</code> (<code>/anthropic/v1/messages</code>, <code>/anthropic/v1/models</code>)
                    </td>
                    <td className="text-muted">
                      Gateway port <code>8471</code>. Built for Claude Code and Anthropic SDKs using <code>ANTHROPIC_BASE_URL</code> and{" "}
                      <code>x-api-key</code>.
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <Badge tone="accent">MCP</Badge>
                    </td>
                    <td>
                      <code>:8470/mcp</code> (HTTP) or <code>llbox mcp</code> (stdio)
                    </td>
                    <td className="text-muted">
                      Management port <code>8470</code>. Streamable HTTP and stdio Model Context Protocol endpoints; offered tools match the API key&apos;s management capabilities (enabled under <strong>Let it manage llbox itself</strong>).
                    </td>
                  </tr>
                </tbody>
              </Table>
            </Section>

            <Section
              title="Copyable client & curl examples"
              description="Test inference endpoints on http://localhost:8471 or configure Claude Code in seconds."
            >
              <CodeBlock title="OpenAI Chat Completions (curl)" code={CURL_OPENAI} />
              <CodeBlock title="OpenAI multipart audio transcription (curl)" code={CURL_OPENAI_TRANSCRIPTION} />
              <CodeBlock title="Anthropic Messages API (curl)" code={CURL_ANTHROPIC} />
              <CodeBlock title="Claude Code environment variables" code={CLAUDE_CODE_ENV} />
            </Section>
          </>
        ),
      },
      {
        id: "mcp-and-troubleshooting",
        title: "MCP & troubleshooting",
        summary: "Configure stdio or Streamable HTTP MCP for Claude Desktop, Cursor, and Windsurf, and diagnose 401/403/404/503 errors.",
        keywords: ["mcp", "stdio", "streamable http", "claude desktop", "cursor", "windsurf", "LLBOX_URL", "LLBOX_API_KEY", "presets", "scheduling", "telemetry", "401", "403", "404", "503", "vram full", "troubleshooting"],
        render: () => (
          <>
            <Section
              title="MCP for Claude Desktop, Cursor & Windsurf"
              description="Give AI editors tools to inspect telemetry, manage models and presets, edit scheduling, and run prompts."
              badge="MCP"
            >
              <p className="text-muted">
                Create a key using the 1-click <strong>MCP</strong> template in{" "}
                <Link to="/access" className="text-accent hover:underline">Access → API keys</Link> (which pre-selects model access plus
                management capabilities and displays ready-to-copy Streamable HTTP and stdio JSON snippets immediately after creation). Use{" "}
                <code>llbox mcp</code> over stdio for local desktop apps — pass <code>--url http://&lt;host&gt;:8470</code> or set the{" "}
                <code>LLBOX_URL</code> environment variable when targeting a remote node — or connect Streamable HTTP clients directly to{" "}
                <code>http://localhost:8470/mcp</code>. Available MCP tools follow the key&apos;s capabilities and include live GPU/RAM telemetry,
                model load/unload and prompting, <code>.ini</code> preset inspection and activation, and scheduling policy dry-run/editing.
              </p>
              <CodeBlock title="Claude Desktop / Cursor / Windsurf — stdio config (llbox mcp)" code={MCP_STDIO_JSON} />
              <CodeBlock title="Streamable HTTP MCP client config (http://localhost:8470/mcp)" code={MCP_HTTP_JSON} />
            </Section>

            <Section
              title="Common troubleshooting"
              description="Quick fixes for the most common gateway HTTP error codes."
            >
              <Table>
                <thead>
                  <tr>
                    <th>Status</th>
                    <th>Likely cause</th>
                    <th>How to fix</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td><code>401 Unauthorized</code></td>
                    <td className="text-muted">Missing, malformed, expired, or revoked API key, or request outside the key&apos;s CIDR allowlist.</td>
                    <td className="text-muted">
                      Check that you are sending <code>Authorization: Bearer &lt;key&gt;</code> (or <code>x-api-key</code> for Anthropic), confirm the key is active, and check its CIDR allowlist in{" "}
                      <Link to="/access" className="text-accent hover:underline">Access</Link>.
                    </td>
                  </tr>
                  <tr>
                    <td><code>403 Forbidden</code></td>
                    <td className="text-muted">Missing management capability (on <code>/api/v2/*</code> or <code>/mcp</code>) or mounted app access denied.</td>
                    <td className="text-muted">
                      Open the key in <Link to="/access" className="text-accent hover:underline">Access</Link> and check its capabilities under <strong>Let it manage llbox itself</strong> or <strong>Apps it can open</strong>.
                    </td>
                  </tr>
                  <tr>
                    <td><code>404 Model not found</code></td>
                    <td className="text-muted">Model ID typo, inactive preset, key lacks model/protocol/computer permission, or offline node.</td>
                    <td className="text-muted">
                      Verify the model name in <Link to="/models" className="text-accent hover:underline">Models</Link> (or <code>GET /v1/models</code>), check protocol checkboxes and model grants (using the live preview tester) in{" "}
                      <Link to="/access" className="text-accent hover:underline">Access</Link>, and check node status in{" "}
                      <Link to="/network" className="text-accent hover:underline">Network</Link>.
                    </td>
                  </tr>
                  <tr>
                    <td><code>503</code> / VRAM full</td>
                    <td className="text-muted">Not enough free VRAM and existing loaded models could not be evicted.</td>
                    <td className="text-muted">
                      Click the <strong>Loaded</strong> pill in the top bar to unload idle models, or adjust group coexistence and eviction rules in{" "}
                      <Link to="/settings" className="text-accent hover:underline">Settings → Scheduling</Link>.
                    </td>
                  </tr>
                </tbody>
              </Table>
            </Section>
          </>
        ),
      },
    ],
  },
];
