import { Link } from "@tanstack/react-router";
import { Activity, KeyRound, Network, Settings, Terminal } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Table } from "@/components/ui/misc";
import { BulletList, Callout, CodeBlock, GlossaryGrid, Section, StepList, type TopicDef } from "./shared";

const CURL_HOTSWAP = `curl -X POST http://localhost:8470/api/v2/system/hotswap \\
  -H "Authorization: Bearer llb_..." \\
  -H "Content-Type: application/json" \\
  -d '{"binary": "/usr/local/bin/llbox-new"}'`;

const CURL_OPENAI = `curl http://localhost:8474/v1/chat/completions \\
  -H "Authorization: Bearer llb_..." \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "qwen3:8b",
    "messages": [{"role": "user", "content": "Summarize how VRAM eviction works."}]
  }'`;

const CURL_ANTHROPIC = `curl http://localhost:8474/anthropic/v1/messages \\
  -H "x-api-key: llb_..." \\
  -H "anthropic-version: 2023-06-01" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "qwen3:8b",
    "max_tokens": 512,
    "messages": [{"role": "user", "content": "Write a Go table-driven test."}]
  }'`;

const CLAUDE_CODE_ENV = `export ANTHROPIC_BASE_URL="http://localhost:8474/anthropic"
export ANTHROPIC_API_KEY="llb_..."`;

const MCP_STDIO_JSON = `{
  "mcpServers": {
    "llbox": {
      "command": "llbox",
      "args": ["mcp"],
      "env": {
        "LLBOX_URL": "http://localhost:8474",
        "LLBOX_API_KEY": "llb_..."
      }
    }
  }
}`;

const MCP_HTTP_JSON = `{
  "mcpServers": {
    "llbox": {
      "type": "http",
      "url": "http://localhost:8474/mcp",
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
    summary: "Live event stream, request history metrics (TTFT, tok/s), background tasks, daemon logs, and temporary debug logging.",
    icon: <Activity />,
    appRoute: { to: "/activity", label: "Open Activity" },
    keywords: [
      "activity",
      "events",
      "history",
      "requests",
      "ttft",
      "tokens",
      "tok/s",
      "tasks",
      "logs",
      "system log",
      "debug",
    ],
    render: () => (
      <>
        <Section
          title="Four observability tabs"
          description="Everything happening right now on your node — plus what ran earlier."
        >
          <BulletList
            items={[
              {
                label: "Live events",
                text: "A real-time stream (SSE) showing model loads and unloads, task progress updates, engine instance state changes, and mesh peer events as they happen.",
              },
              {
                label: "Request history",
                text: "A searchable, sortable log of recent API and UI requests showing which model, API key, and computer handled each call, along with status codes and timing breakdowns.",
              },
              {
                label: "Tasks",
                text: "Tracks background jobs such as Hugging Face downloads, engine installs/builds, and recipe updates with step-by-step progress and a cancel button for active jobs.",
              },
              {
                label: "System logs",
                text: "Live tail of the llbox daemon log with text filtering, auto-refresh, and one-click copy — ideal when checking startup messages, scheduler decisions, or mesh links.",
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

          <Callout tone="warn" title="Temporary per-key debug prompt/response logging">
            By default, llbox records timing, token counts, and metadata — not your full prompts or model replies. When troubleshooting a broken client payload or tool call, you can turn on temporary per-key debug logging. It is strictly opt-in and automatically expires after a short time window to protect user privacy and keep disk usage bounded.
          </Callout>
        </Section>
      </>
    ),
  },
  {
    id: "access",
    title: "Access & API Keys",
    summary: "Accounts, roles, sessions, API key creation, custom prefixes, model/node grants, limits, and shared links.",
    icon: <KeyRound />,
    appRoute: { to: "/access", label: "Open Access" },
    keywords: [
      "access",
      "accounts",
      "users",
      "roles",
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
                text: (
                  <>
                    Start with built-in roles or create custom roles using granular capabilities such as{" "}
                    <code>models.read</code>, <code>models.load</code>, <code>models.edit</code>,{" "}
                    <code>installs.manage</code>, <code>files.write</code>, and <code>keys.manage</code>.
                  </>
                ),
              },
              {
                label: "Active sessions",
                text: "Inspect signed-in browser/CLI sessions and revoke individual sessions immediately if a device is lost or no longer trusted.",
              },
            ]}
          />
        </Section>

        <Section
          title="Creating your first API key"
          description="Issue a dedicated secret for any AI app, script, or coding assistant."
          badge="Quick guide"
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
                title: "Name the key & pick allowed protocols",
                body: (
                  <>
                    Give it a clear label (like <em>Cursor laptop</em> or <em>Claude Code</em>) and enable only the protocols it needs: <strong>OpenAI</strong> (<code>/v1/*</code>), <strong>Anthropic</strong> (<code>/anthropic/v1/*</code>), and/or <strong>MCP</strong> (<code>/mcp</code>).
                  </>
                ),
              },
              {
                title: "Optionally scope models or computers",
                body: "Leave grants open for full access, or restrict the key to specific model patterns, specific linked computers, IP ranges, or spend/rate caps.",
              },
              {
                title: "Copy the secret once",
                body: "llbox hashes API keys immediately after creation and never displays the full secret again. Store it in your app config or password manager.",
              },
            ]}
          />
        </Section>

        <Section
          title="Grants, prefixes & limits"
          description="Fine-grained guardrails for every API key and shared preset."
        >
          <BulletList
            items={[
              {
                label: "Custom key prefix",
                text: (
                  <>
                    Keys start with <code>llb_</code> by default, or an owner can configure a custom 2–16 character prefix ending in <code>_</code> or <code>-</code> (for example, <code>acme_</code>). Existing <code>llb_</code> keys keep working seamlessly.
                  </>
                ),
              },
              {
                label: "Model grants (globs & regexes) + live preview",
                text: (
                  <>
                    Match models with wildcards (<code>*</code>, <code>qwen*</code>), anchored regular expressions (<code>re:^qwen3-(8|14)b$</code>), or node-scoped patterns (<code>d:qwen*</code>). Use the built-in <strong>live key preview tester</strong> while editing to verify which models and routes the key can reach.
                  </>
                ),
              },
              {
                label: "Node grants & choose_computer",
                text: (
                  <>
                    Restrict which linked computers a key may route to, and toggle <code>choose_computer</code> to decide whether the client is allowed to force a specific machine with prefixes like <code>d:model</code>.
                  </>
                ),
              },
              {
                label: "IP/CIDR allowlists, expiry & limits",
                text: "Pin a key to trusted subnets (e.g. 192.168.1.0/24 or 10.0.0.5/32), set an automatic expiration date, and enforce requests-per-minute (RPM), concurrency, or daily/monthly token and spend caps.",
              },
              {
                label: "Shared links",
                text: "Share selected model configs or presets safely via read-only links without exposing API keys, account logins, or Hugging Face tokens.",
              },
            ]}
          />
        </Section>
      </>
    ),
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
    render: () => (
      <>
        <Section
          title="Linking multiple computers step-by-step"
          description="Combine desktops, laptops, and GPU servers into one unified gateway."
        >
          <StepList
            steps={[
              {
                title: "Generate an invite",
                body: (
                  <>
                    Open <Link to="/network" className="text-accent hover:underline">Network → Link a computer</Link> or run <code>llbox link invite</code> in a terminal on an existing node.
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
                    Assign a memorable short prefix such as <code>d:</code> (desktop), <code>s:</code> (server), or <code>m:</code> (Mac) so you can target that machine explicitly in model strings like <code>d:qwen3:8b</code>.
                  </>
                ),
              },
              {
                title: "Verify it appears online",
                body: "Confirm the new peer shows Online in Network and in the top-bar computer switcher. You can now manage its models, engines, and files from any linked UI.",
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
                    Install llbox on the replacement hardware and run <code>llbox link replace &lt;name&gt;</code> to restore that node&apos;s identity, prefix, and configuration snapshot onto the new machine.
                  </>
                ),
              },
            ]}
          />
        </Section>

        <Section
          title="0-downtime hotswap"
          description="Upgrade the llbox binary while keeping active requests and loaded models alive."
          badge="Zero downtime"
        >
          <p className="text-muted">
            When you upgrade llbox, a hotswap starts the new binary, hands off open listening sockets smoothly, and keeps already-loaded model runners running in GPU memory — so active streaming responses finish without interruption.
          </p>
          <CodeBlock title="Trigger a 0-downtime binary hotswap (management port 8470)" code={CURL_HOTSWAP} />
        </Section>
      </>
    ),
  },
  {
    id: "settings",
    title: "Settings & Scheduling",
    summary: "Beginner's guide to the Visual Scheduling Editor, memory caching, Simple vs. Advanced features, pricing, and appearance.",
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
      "stickiness",
      "idle",
      "yaml",
      "features",
      "memory cache",
      "pricing",
      "costs",
      "theme",
      "accent",
    ],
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
                label: "Why scheduling matters",
                text: "GPUs have limited VRAM. When a request asks for a model that isn't loaded yet, the scheduler checks available VRAM (respecting your desktop/OS reserve headroom), decides what can stay loaded alongside it, and unloads older or conflicting models first.",
              },
              {
                label: "Named Groups",
                text: (
                  <>
                    Group related models together — for example, <code>chat</code>, <code>embeddings</code>, and <code>image-gen</code> — so you can apply clear rules to whole categories instead of configuring every model one by one.
                  </>
                ),
              },
              {
                label: "Coexistence Matrix",
                text: (
                  <>
                    Click cells in the grid to declare which groups may stay loaded in VRAM at the same time. For example, allow <code>embeddings</code> to coexist with <code>chat</code>, while marking <code>image-gen</code> as exclusive so loading it automatically swaps out other heavy models.
                  </>
                ),
              },
              {
                label: "Rules, Overrides & Stickiness",
                text: "Set idle timeouts (automatically unload after N minutes of inactivity), configure stickiness (keep a recently used model warm for a grace window so rapid alternating requests don't cause reload thrashing), and pin high-priority models. Every change updates a Live YAML preview that stays 100% compatible with MCP and manual YAML editing.",
              },
            ]}
          />
        </Section>

        <Section
          title="Model memory caching"
          description="Real measured VRAM + RAM footprints instead of guesswork."
        >
          <p className="text-muted">
            Rather than guessing memory usage from file size alone, llbox measures the actual VRAM and system RAM a model consumes once loaded (including KV cache and context settings) and caches that footprint for future scheduling plans. You can toggle <strong>Cache measured model memory</strong> on or off — or click <strong>Clear</strong> to reset stored measurements — under{" "}
            <Link to="/settings" className="text-accent hover:underline">Settings</Link>.
          </p>
        </Section>

        <Section
          title="Your features, Pricing & Appearance"
          description="Tailor the UI complexity, cost routing, and look & feel per account."
        >
          <BulletList
            items={[
              {
                label: "Your features (Simple vs. Advanced)",
                text: (
                  <>
                    Each user can start with <em>Just the basics</em> or toggle individual capabilities under <strong>Settings → Your features</strong>: <code>costs</code>, <code>limits</code>, <code>macros</code>, <code>linking</code>, <code>workers</code>, <code>customize</code>, and <code>raw_flags</code>. Hiding UI panels never disables the underlying APIs.
                  </>
                ),
              },
              {
                label: "Pricing & :cheap routing",
                text: "Configure an hourly machine rate or power draw (watts × kWh) per computer to track estimated cost per million tokens and unlock automatic :cheap model routing across linked nodes.",
              },
              {
                label: "Appearance & Web UI exposure",
                text: (
                  <>
                    Switch between Light, Dark, and System themes, pick your accent color, and control where the web UI listens (<code>llbox ui on</code>, <code>llbox ui local</code>, or <code>llbox ui off</code> for headless gateway-only servers).
                  </>
                ),
              },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "api",
    title: "Gateway & API",
    summary: "Default ports (8474 & 8470), OpenAI / Anthropic / MCP endpoints, copyable client configs, and error troubleshooting.",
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
      "8474",
      "8470",
    ],
    render: () => (
      <>
        <Section
          title="Ports & HTTP inference endpoints"
          description="Connect any OpenAI-compatible, Anthropic-compatible, or MCP client with your API key."
        >
          <Callout tone="info" title="Ports at a glance">
            The default <strong>Gateway API port is <code>8474</code></strong> (use this for AI apps, OpenAI/Anthropic SDKs, Claude Code, and HTTP MCP). The default <strong>Web UI &amp; Management API port is <code>8470</code></strong>.
          </Callout>

          <Table>
            <thead>
              <tr>
                <th>Protocol</th>
                <th>Base URL / Paths (on <code>:8474</code>)</th>
                <th>Notes</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td>
                  <Badge tone="accent">OpenAI</Badge>
                </td>
                <td>
                  <code>/v1/*</code> (<code>/v1/chat/completions</code>, <code>/v1/completions</code>,{" "}
                  <code>/v1/embeddings</code>, <code>/v1/models</code>, <code>/v1/audio/transcriptions</code>,{" "}
                  <code>/v1/images/edits</code>)
                </td>
                <td className="text-muted">
                  Send <code>Authorization: Bearer &lt;key&gt;</code>. Supports JSON streaming, tool calling, vision,{" "}
                  <code>multipart/form-data</code> routes (Whisper audio, image edits), and custom runner endpoints.
                </td>
              </tr>
              <tr>
                <td>
                  <Badge tone="accent">Anthropic</Badge>
                </td>
                <td>
                  <code>/anthropic/v1/*</code> (<code>/anthropic/v1/messages</code>, <code>/anthropic/v1/models</code>)
                </td>
                <td className="text-muted">
                  Built for Claude Code and Anthropic SDKs using <code>ANTHROPIC_BASE_URL</code> and{" "}
                  <code>x-api-key</code>.
                </td>
              </tr>
              <tr>
                <td>
                  <Badge tone="accent">MCP</Badge>
                </td>
                <td>
                  <code>/mcp</code> (HTTP) or <code>llbox mcp</code> (stdio)
                </td>
                <td className="text-muted">
                  Streamable HTTP and stdio Model Context Protocol endpoints, gated by the key&apos;s MCP protocol grant.
                </td>
              </tr>
            </tbody>
          </Table>

          <CodeBlock title="OpenAI Chat Completions (curl)" code={CURL_OPENAI} />
          <CodeBlock title="Anthropic Messages API (curl)" code={CURL_ANTHROPIC} />
          <CodeBlock title="Claude Code environment variables" code={CLAUDE_CODE_ENV} />
        </Section>

        <Section
          title="MCP for Claude Desktop, Cursor & Windsurf"
          description="Give AI editors tools to inspect nodes, check models, manage scheduling, and run prompts."
          badge="MCP"
        >
          <p className="text-muted">
            Use <code>llbox mcp</code> over stdio for local desktop apps, or connect remote MCP clients directly to{" "}
            <code>http://localhost:8474/mcp</code>. Make sure the API key has the <strong>MCP</strong> protocol grant enabled in{" "}
            <Link to="/access" className="text-accent hover:underline">Access → API keys</Link>.
          </p>
          <CodeBlock title="Claude Desktop / Cursor / Windsurf — stdio config (mcpServers)" code={MCP_STDIO_JSON} />
          <CodeBlock title="Remote HTTP MCP client config" code={MCP_HTTP_JSON} />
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
                <td className="text-muted">Missing, malformed, expired, or revoked API key.</td>
                <td className="text-muted">
                  Check that you are sending <code>Authorization: Bearer &lt;key&gt;</code> (or <code>x-api-key</code> for Anthropic) and confirm the key is active in <Link to="/access" className="text-accent hover:underline">Access</Link>.
                </td>
              </tr>
              <tr>
                <td><code>403 Forbidden</code></td>
                <td className="text-muted">The key lacks permission for the model, protocol, computer, or client IP.</td>
                <td className="text-muted">
                  Open the key in <Link to="/access" className="text-accent hover:underline">Access</Link> and check its protocol checkboxes, model glob/regex grants (using the live preview tester), node grants, and CIDR allowlist.
                </td>
              </tr>
              <tr>
                <td><code>404 Model not found</code></td>
                <td className="text-muted">Model ID typo, inactive preset, or offline node prefix.</td>
                <td className="text-muted">
                  Verify the model name in <Link to="/models" className="text-accent hover:underline">Models</Link> (or <code>GET /v1/models</code>), make sure its preset is activated, and check that any node prefix (like <code>d:</code>) is online in <Link to="/network" className="text-accent hover:underline">Network</Link>.
                </td>
              </tr>
              <tr>
                <td><code>503</code> / VRAM full</td>
                <td className="text-muted">Not enough free VRAM and existing loaded models could not be evicted.</td>
                <td className="text-muted">
                  Click the <strong>Loaded</strong> pill in the top bar to unload idle models, or adjust group coexistence and eviction rules in <Link to="/settings" className="text-accent hover:underline">Settings → Scheduling</Link>.
                </td>
              </tr>
            </tbody>
          </Table>
        </Section>
      </>
    ),
  },
];
