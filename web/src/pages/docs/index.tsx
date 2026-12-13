import type { ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import {
  Activity, ArrowLeft, ArrowRight, BookOpen, Boxes, Cpu, ExternalLink, FolderOpen, Home, Info, KeyRound, Lightbulb,
  Network, Settings, Sparkles, Terminal, TriangleAlert,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { buttonClass } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Code, Kbd, PageHeader, Table } from "@/components/ui/misc";
import { CopyButton } from "../shared/copy";

export type DocTopic =
  | "overview"
  | "models"
  | "engines"
  | "files"
  | "activity"
  | "access"
  | "network"
  | "settings"
  | "api";

type TopicDef = {
  id: DocTopic;
  title: string;
  summary: string;
  icon: ReactNode;
  appRoute?: { to: string; label: string };
  render: () => ReactNode;
};

function Section({ title, description, badge, children }: { title: string; description?: string; badge?: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader
        title={
          <span className="inline-flex flex-wrap items-center gap-2">
            <span>{title}</span>
            {badge ? <Badge tone="accent">{badge}</Badge> : null}
          </span>
        }
        description={description}
      />
      <CardBody className="space-y-3.5 text-[13.5px] leading-relaxed text-fg/90">{children}</CardBody>
    </Card>
  );
}

function BulletList({ items }: { items: { label: string; text: ReactNode }[] }) {
  return (
    <ul className="space-y-2">
      {items.map((it) => (
        <li key={it.label} className="flex gap-2.5">
          <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-accent" />
          <div>
            <span className="font-medium text-fg">{it.label}:</span> <span className="text-muted">{it.text}</span>
          </div>
        </li>
      ))}
    </ul>
  );
}

function Callout({
  tone = "info",
  title,
  children,
}: {
  tone?: "info" | "tip" | "warn";
  title: string;
  children: ReactNode;
}) {
  const styles = {
    info: "border-accent/25 bg-accent-soft/60",
    tip: "border-ok/25 bg-ok-soft/60",
    warn: "border-warn/30 bg-warn-soft/70",
  }[tone];
  const icon = {
    info: <Info className="mt-0.5 size-4 shrink-0 text-accent" />,
    tip: <Lightbulb className="mt-0.5 size-4 shrink-0 text-ok" />,
    warn: <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warn" />,
  }[tone];
  return (
    <div className={cn("flex items-start gap-2.5 rounded-[3px] border px-3.5 py-2.5 text-[13px]", styles)}>
      {icon}
      <div className="min-w-0 space-y-0.5">
        <div className="font-medium text-fg">{title}</div>
        <div className="leading-relaxed text-muted">{children}</div>
      </div>
    </div>
  );
}

function CodeBlock({ title, code }: { title?: string; code: string }) {
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        {title ? <span className="text-xs font-medium text-muted">{title}</span> : <span />}
        <CopyButton text={code} />
      </div>
      <Code>{code}</Code>
    </div>
  );
}

function Shortcut({ keys, label }: { keys: ReactNode; label: string }) {
  return (
    <div className="flex items-center justify-between gap-3 rounded-[3px] border border-line bg-raised/50 px-3 py-2">
      <span className="text-[13px] text-muted">{label}</span>
      <span className="inline-flex items-center gap-1">{keys}</span>
    </div>
  );
}

const CURL_OPENAI = `curl http://localhost:8080/v1/chat/completions \\
  -H "Authorization: Bearer llb_..." \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "qwen3:8b",
    "messages": [{"role": "user", "content": "Summarize how VRAM eviction works."}]
  }'`;

const CURL_ANTHROPIC = `curl http://localhost:8080/anthropic/v1/messages \\
  -H "x-api-key: llb_..." \\
  -H "anthropic-version: 2023-06-01" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "qwen3:8b",
    "max_tokens": 512,
    "messages": [{"role": "user", "content": "Write a Go table-driven test."}]
  }'`;

const CLAUDE_CODE_ENV = `export ANTHROPIC_BASE_URL="http://localhost:8080/anthropic"
export ANTHROPIC_API_KEY="llb_..."`;

const MCP_STDIO_JSON = `{
  "mcpServers": {
    "llbox": {
      "command": "llbox",
      "args": ["mcp"],
      "env": {
        "LLBOX_URL": "http://localhost:8080",
        "LLBOX_API_KEY": "llb_..."
      }
    }
  }
}`;

const MCP_HTTP_JSON = `{
  "mcpServers": {
    "llbox": {
      "type": "http",
      "url": "http://localhost:8080/mcp",
      "headers": {
        "Authorization": "Bearer llb_..."
      }
    }
  }
}`;

const CURL_HOTSWAP = `curl -X POST http://localhost:8080/api/v2/system/hotswap \\
  -H "Authorization: Bearer llb_..." \\
  -H "Content-Type: application/json" \\
  -d '{"binary": "/usr/local/bin/llbox-new"}'`;

const TOPICS: TopicDef[] = [
  {
    id: "overview",
    title: "Overview",
    summary: "Quick start, simple vs. advanced mode, keyboard shortcuts, and live host telemetry.",
    icon: <Home />,
    appRoute: { to: "/", label: "Open Overview" },
    render: () => (
      <>
        <Section title="Quick start" description="Go from a fresh machine to serving local AI in three steps." badge="Start here">
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="rounded-[3px] border border-line bg-raised/40 p-3.5">
              <div className="flex items-center gap-2 text-[13px] font-semibold">
                <Badge tone="accent">1</Badge> Install an engine
              </div>
              <p className="mt-1.5 text-[12.5px] leading-relaxed text-muted">
                Open <Link to="/catalog" className="text-accent hover:underline">Catalog</Link> or{" "}
                <Link to="/engines" className="text-accent hover:underline">Engines</Link> to install a runner (llama.cpp, vLLM, SGLang, MLX) or a service (Open WebUI, ComfyUI).
              </p>
            </div>
            <div className="rounded-[3px] border border-line bg-raised/40 p-3.5">
              <div className="flex items-center gap-2 text-[13px] font-semibold">
                <Badge tone="accent">2</Badge> Fetch weights
              </div>
              <p className="mt-1.5 text-[12.5px] leading-relaxed text-muted">
                Use <Link to="/files" className="text-accent hover:underline">Files</Link> to search Hugging Face and pull GGUF or safetensors weights directly onto the node.
              </p>
            </div>
            <div className="rounded-[3px] border border-line bg-raised/40 p-3.5">
              <div className="flex items-center gap-2 text-[13px] font-semibold">
                <Badge tone="accent">3</Badge> Load &amp; connect
              </div>
              <p className="mt-1.5 text-[12.5px] leading-relaxed text-muted">
                Test prompts on <Link to="/models" className="text-accent hover:underline">Models</Link>, then mint an API key in{" "}
                <Link to="/access" className="text-accent hover:underline">Access</Link> for OpenAI, Anthropic, or MCP clients.
              </p>
            </div>
          </div>

          <Callout tone="tip" title="Simple mode vs. Advanced features">
            New accounts can start with <strong>Just the basics</strong> to keep the sidebar focused on models, engines, files, and keys.
            Whenever you want multi-GPU tuning, costs, limits, macros, linked computers, workers, or raw engine flags, turn them on under{" "}
            <Link to="/settings" className="text-accent hover:underline">Settings → Your features</Link> (each user chooses their own view; the API works either way).
          </Callout>

          <div className="grid gap-2 sm:grid-cols-3">
            <Shortcut
              keys={
                <>
                  <Kbd>⌘</Kbd>/<Kbd>Ctrl</Kbd>
                  <Kbd>K</Kbd>
                </>
              }
              label="Command palette (jump, open, load)"
            />
            <Shortcut keys={<Kbd>/</Kbd>} label="Focus filter on Models" />
            <Shortcut
              keys={
                <>
                  <Kbd>⌘</Kbd>/<Kbd>Ctrl</Kbd>
                  <Kbd>Enter</Kbd>
                </>
              }
              label="Send prompt in tester"
            />
          </div>
        </Section>

        <Section title="Home dashboard & live telemetry" description="At-a-glance health for the node you are managing.">
          <BulletList
            items={[
              { label: "Loaded pill", text: "Always visible in the top bar. Shows active instances and lets you unload or free VRAM in one click." },
              { label: "Computer switcher", text: "When nodes are linked, switch which computer you manage (?on=<id>) from the header without leaving your page." },
              { label: "CPU, RAM & multi-GPU", text: "Tracks CPU %, 1m load average, RAM, per-GPU VRAM/utilization/temperature/power, and top GPU processes." },
              { label: "CLI quick check", text: <>Run <code>llbox status</code> (or <code>llbox status --json</code>) over SSH for the same node summary, peers, and active tasks.</> },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "models",
    title: "Models",
    summary: "Active presets, layered install → family → model parameters, env.* overrides, and routing.",
    icon: <Boxes />,
    appRoute: { to: "/models", label: "Open Models" },
    render: () => (
      <>
        <Section title="Active Presets & .ini swapping" description="Swap entire sets of models and tuning profiles in one click." badge="1-click swap">
          <p className="text-muted">
            Presets let you switch workloads (for example, <em>coding</em> vs. <em>reasoning</em> vs. <em>vision</em>) without editing models one by one.
          </p>
          <BulletList
            items={[
              { label: "1-click preset swap", text: "Pick an active preset on an engine or model group to swap model configs and launch flags together." },
              { label: "Import / export models.ini", text: "Paste or import llama-swap / llama.cpp router-style .ini files where each [section] becomes a model with its settings and hf:// references." },
              { label: "Shared library", text: "Save .ini presets in your shared library so every linked personal computer keeps the same presets in sync." },
            ]}
          />
        </Section>

        <Section title="Layered parameters & per-model env.*" description="Predictable precedence from engine defaults down to individual models.">
          <div className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-raised/50 px-3.5 py-2.5 text-[13px]">
            <Badge>1. Install</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge>2. Family / Preset</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge tone="accent">3. Model</Badge>
            <span className="ml-auto text-xs text-muted">Highest precedence wins</span>
          </div>
          <BulletList
            items={[
              { label: "install → family → model", text: "Shared defaults live on the install, family/preset layers group similar models (e.g. Qwen3, Llama), and model overrides win for one model." },
              { label: "Effective view", text: "Inspect the final resolved flags on any model detail page to see the exact value and which layer set it." },
              { label: "Per-model env.* overrides", text: <>Add keys prefixed with <code>env.</code> (such as <code>env.CUDA_VISIBLE_DEVICES=0,1</code> or <code>env.GGML_CUDA_ENABLE_UNIFIED_MEMORY=1</code>) to inject environment variables for that model&apos;s process only.</> },
              { label: "Quick prompt tester", text: <>Run chat, completion, or vision tests directly from a model&apos;s page (<Kbd>⌘</Kbd>/<Kbd>Ctrl</Kbd> + <Kbd>Enter</Kbd>) to check TTFT and generation tok/s.</> },
            ]}
          />
        </Section>

        <Section title="Mesh routing prefixes & suffixes" description="Target a specific computer or optimize for cost and speed in API requests.">
          <Table>
            <thead>
              <tr>
                <th>Model string</th>
                <th>Behavior</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td><code>qwen3:8b</code></td>
                <td className="text-muted">Auto-routes to an online node that already has it loaded, otherwise the least busy node (own computers before workers).</td>
              </tr>
              <tr>
                <td><code>d:qwen3:8b</code> / <code>m:</code> / <code>s:</code></td>
                <td className="text-muted">Pins to the linked computer with that short prefix (no fallback if offline). Standard tags like <code>qwen3:8b</code> work normally when not a node prefix.</td>
              </tr>
              <tr>
                <td><code>qwen3:8b:cheap</code></td>
                <td className="text-muted">Routes to the allowed computer with the lowest configured hourly/electricity cost per million tokens.</td>
              </tr>
              <tr>
                <td><code>qwen3:8b:fast</code></td>
                <td className="text-muted">Routes to the allowed computer with the highest measured/benchmarked generation speed adjusted for current load.</td>
              </tr>
            </tbody>
          </Table>
          <Callout tone="info" title="Cost & speed routing">
            The <code>:cheap</code> and <code>:fast</code> suffixes activate when <strong>Costs &amp; pricing</strong> is enabled in{" "}
            <Link to="/settings" className="text-accent hover:underline">Settings</Link>.
          </Callout>
        </Section>
      </>
    ),
  },
  {
    id: "engines",
    title: "Engines & Services",
    summary: "Start/Restart/Stop/Free VRAM, lifecycle.cleanup hooks, config_files editor, action tones, and embedded WebUIs.",
    icon: <Cpu />,
    appRoute: { to: "/engines", label: "Open Engines" },
    render: () => (
      <>
        <Section title="Runners, services & embedded WebUIs" description="Manage model backends and self-hosted AI web apps side by side.">
          <BulletList
            items={[
              { label: "Runner engines", text: "Backends like llama.cpp, vLLM, SGLang, or MLX that load and evict models on demand via the scheduler." },
              { label: "Services", text: "Standalone web apps (such as Open WebUI or ComfyUI) managed with gateway mounts and persistent or on-demand lifecycles." },
              { label: "Embedded WebUIs", text: "Services with an embed panel and mount URL render directly inside their Overview card — expand to 80vh, minimize, or pop out to a new tab." },
            ]}
          />
        </Section>

        <Section title="Lifecycle controls & cleanup hooks" description="Operate running processes cleanly without orphaned GPU memory or temp files.">
          <BulletList
            items={[
              { label: "Start / Restart / Stop", text: "Launch services on demand, restart cleanly after editing settings or config files, or stop an active process." },
              { label: "Free VRAM", text: "Release GPU memory while keeping the instance warm for faster reload, or let the scheduler free it automatically during eviction." },
              { label: "lifecycle.cleanup hooks", text: "Recipes can define lifecycle.cleanup commands that run after stop or removal to tidy temp sockets, lock files, or scratch caches." },
            ]}
          />
        </Section>

        <Section title="Config files, custom action tones & logs" description="Edit service configs in place and run recipe-defined tools.">
          <BulletList
            items={[
              { label: "Per-service config_files", text: "When a recipe declares config_files, a Configs tab appears on the engine's page with a built-in editor, unsaved indicator, and one-click save." },
              { label: "Custom action tones", text: "Recipe actions support buttons, toggles, input forms, confirmation prompts, and semantic tones (accent, ok, warn, bad) for safe visual hierarchy." },
              { label: "Administrator guard & logs", text: "Sudo-elevated actions stay blocked until explicitly allowed on the Actions tab; stdout/stderr logs stream live with search and follow." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "files",
    title: "Files & Downloads",
    summary: "Browsing the model directory, file references, and Hugging Face downloads.",
    icon: <FolderOpen />,
    appRoute: { to: "/files", label: "Open Files" },
    render: () => (
      <>
        <Section title="Model files & storage" description="Inspect weights, mmproj vision projectors, and draft models on disk.">
          <BulletList
            items={[
              { label: "Directory browser", text: "Browse folders inside the node's models directory, check file sizes, and see which configured models reference each file." },
              { label: "Missing file detection", text: <>Models with missing files show a prompt to download them automatically when a source (such as <code>hf://org/repo/file</code>) is configured.</> },
            ]}
          />
        </Section>
        <Section title="Hugging Face downloads" description="Pull GGUF, safetensors, and multi-part files directly onto the node.">
          <BulletList
            items={[
              { label: "Search & pick files", text: "Search Hugging Face repositories, inspect quantizations/shards, and queue background downloads tracked in Activity → Tasks." },
              { label: "Private & gated repos", text: "Configure a Hugging Face token under Settings when downloading gated models; tokens stay local to the node and are excluded from mesh backups." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "activity",
    title: "Activity",
    summary: "Live event stream, request history, background tasks, and system logs.",
    icon: <Activity />,
    appRoute: { to: "/activity", label: "Open Activity" },
    render: () => (
      <>
        <Section title="Observability tabs" description="Four views into what the node is doing right now and what ran earlier.">
          <BulletList
            items={[
              { label: "Live events", text: "Real-time SSE stream of model loads/unloads, task updates, instance state changes, and mesh events." },
              { label: "Request history", text: "Per-request log of model, API key, target node, tokens in/out, TTFT, latency, generation speed, and status." },
              { label: "Tasks", text: "Progress and step details for engine builds, recipe updates, and Hugging Face downloads, with cancellation for active jobs." },
              { label: "System log", text: "Live tail of llbox's own daemon log with one-click copy for troubleshooting startup, scheduler decisions, or mesh links." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "access",
    title: "Access",
    summary: "Accounts, roles, API keys, custom key prefixes, grants, and spend/rate limits.",
    icon: <KeyRound />,
    appRoute: { to: "/access", label: "Open Access" },
    render: () => (
      <>
        <Section title="Accounts & roles" description="Control who can sign in to the web UI and manage nodes.">
          <BulletList
            items={[
              { label: "Accounts", text: "Manage user accounts, reset passwords, disable access, and inspect active login sessions." },
              { label: "Roles & capabilities", text: <>Assign built-in or custom roles scoped to capabilities like <code>models.read</code>, <code>models.load</code>, <code>models.edit</code>, <code>installs.manage</code>, <code>files.write</code>, or <code>keys.manage</code>.</> },
            ]}
          />
        </Section>
        <Section title="API keys, custom prefix & grants" description="Issue scoped keys for apps, scripts, and MCP clients.">
          <BulletList
            items={[
              { label: "Custom key prefix", text: <>Keys default to <code>llb_</code>, or owners can configure a custom 2–16 character prefix ending in <code>_</code> or <code>-</code> (existing <code>llb_</code> keys keep working).</> },
              { label: "Model, protocol & node grants", text: <>Restrict a key with globs or regexes (e.g. <code>qwen*</code>, <code>re:^qwen3-(8|14)b$</code>, <code>d:qwen*</code>), allowed protocols (OpenAI, Anthropic, MCP), allowed nodes, and <code>choose_computer</code>.</> },
              { label: "CIDRs, expiry & limits", text: "Bind keys to IP/CIDR ranges, set expiration dates, and enforce request/token rate limits or spend caps." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "network",
    title: "Network",
    summary: "Mesh linking, computer prefixes, workers, backups, and 0-downtime hotswap.",
    icon: <Network />,
    appRoute: { to: "/network", label: "Open Network" },
    render: () => (
      <>
        <Section title="Mesh linking & workers" description="Connect your own computers or isolated GPU workers.">
          <BulletList
            items={[
              { label: "Invite & join", text: <>Generate a one-line <code>llbox join &lt;code&gt;</code> command from Network → Link a computer (or <code>llbox link invite</code>). Works across LAN, VPNs, or NAT relay.</> },
              { label: "Own computer vs. Worker", text: "Own computers replicate accounts, keys, preferences, and shares. Workers only run engines/models you send them and never receive your keys, accounts, or backups." },
              { label: "Prefixes & encryption", text: <>Each computer gets a short prefix (<code>d:</code>, <code>m:</code>, <code>s:</code>…) for explicit routing, with encrypted internet transport using per-node keys.</> },
            ]}
          />
        </Section>

        <Section title="Backups & 0-downtime hotswap" description="Upgrade binaries or recover hardware without interrupting active clients." badge="Zero downtime">
          <BulletList
            items={[
              { label: "Automatic config backups", text: <>Peers exchange backups of model configs, presets, recipes, and rules (never secrets, passwords, or weights). Replace a dead node with <code>llbox link replace &lt;name&gt;</code>.</> },
              { label: "0-downtime hotswap", text: <>Trigger <code>POST /api/v2/system/hotswap</code> to gracefully hand off listeners and replace the running llbox binary without dropping in-flight gateway requests.</> },
            ]}
          />
          <CodeBlock title="Trigger a 0-downtime binary hotswap" code={CURL_HOTSWAP} />
        </Section>
      </>
    ),
  },
  {
    id: "settings",
    title: "Settings",
    summary: "Feature toggles (simple vs. advanced), scheduler & eviction, pricing, and web access.",
    icon: <Settings />,
    appRoute: { to: "/settings", label: "Open Settings" },
    render: () => (
      <>
        <Section title="Scheduling & eviction" description="How llbox decides what stays in VRAM/RAM when capacity fills up.">
          <BulletList
            items={[
              { label: "Capacity & reserves", text: "Inspect detected VRAM and system memory capacity and configure reserve headroom so the OS and desktop stay responsive." },
              { label: "Eviction policies", text: "Choose when idle models are freed or stopped and how loading plans evict lower-priority or least-recently-used instances." },
            ]}
          />
        </Section>
        <Section title="Features, pricing & web access" description="Tailor the interface to your workflow.">
          <BulletList
            items={[
              { label: "Your features (simple vs. advanced)", text: <>Toggle <code>costs</code>, <code>limits</code>, <code>macros</code>, <code>linking</code>, <code>workers</code>, <code>customize</code>, and <code>raw_flags</code> per account.</> },
              { label: "Hourly cost & electricity", text: <>Set rented hourly rates or watts × kWh per computer so llbox tracks cost per million tokens and powers <code>:cheap</code> routing.</> },
              { label: "Web UI & appearance", text: <>Control web UI exposure (<code>on</code>, <code>local</code>, <code>off</code> via <code>llbox ui</code>) and choose Light/Dark/System mode plus your accent color in the sidebar.</> },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "api",
    title: "Gateway & API",
    summary: "Copyable OpenAI /v1, Anthropic /anthropic/v1, and MCP configs for Claude Desktop, Cursor & Windsurf.",
    icon: <Terminal />,
    render: () => (
      <>
        <Section title="HTTP inference endpoints" description="Authenticate with your API key as Bearer token or x-api-key.">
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
                <td><Badge tone="accent">OpenAI</Badge></td>
                <td><code>/v1</code> (<code>/v1/chat/completions</code>, <code>/v1/completions</code>, <code>/v1/embeddings</code>, <code>/v1/models</code>)</td>
                <td className="text-muted">Pass <code>Authorization: Bearer &lt;key&gt;</code>. Supports streaming, tools, vision, and routing prefixes/suffixes.</td>
              </tr>
              <tr>
                <td><Badge tone="accent">Anthropic</Badge></td>
                <td><code>/anthropic/v1</code> (<code>/anthropic/v1/messages</code>, <code>/anthropic/v1/models</code>)</td>
                <td className="text-muted">Works with Claude Code and Anthropic SDKs using <code>ANTHROPIC_BASE_URL</code> and <code>x-api-key</code>.</td>
              </tr>
              <tr>
                <td><Badge tone="accent">MCP (HTTP)</Badge></td>
                <td><code>/mcp</code></td>
                <td className="text-muted">Streamable HTTP MCP endpoint gated by the key&apos;s MCP protocol grant.</td>
              </tr>
            </tbody>
          </Table>

          <CodeBlock title="OpenAI Chat Completions (curl)" code={CURL_OPENAI} />
          <CodeBlock title="Anthropic Messages API (curl)" code={CURL_ANTHROPIC} />
          <CodeBlock title="Claude Code environment variables" code={CLAUDE_CODE_ENV} />
        </Section>

        <Section title="MCP for Claude Desktop, Cursor & Windsurf" description="Expose node status, model catalog, prompt inference, and install tools to AI editors." badge="MCP">
          <p className="text-muted">
            Use <code>llbox mcp</code> over stdio for local desktop clients, or point remote MCP-capable clients directly at the HTTP <code>/mcp</code> endpoint.
          </p>
          <CodeBlock title="Claude Desktop / Cursor / Windsurf — stdio config (mcpServers)" code={MCP_STDIO_JSON} />
          <CodeBlock title="Remote HTTP MCP client config" code={MCP_HTTP_JSON} />
          <Callout tone="info" title="Key permissions for MCP">
            Make sure the API key you configure has the <strong>MCP</strong> protocol grant enabled in{" "}
            <Link to="/access" className="text-accent hover:underline">Access → API keys</Link>.
          </Callout>
        </Section>
      </>
    ),
  },
];

const TOPIC_MAP = new Map<string, TopicDef>(TOPICS.map((t) => [t.id, t]));

export function DocsPage({ topic }: { topic?: string }) {
  const activeId: DocTopic = topic && TOPIC_MAP.has(topic) ? (topic as DocTopic) : "overview";
  const unknownTopic = Boolean(topic && !TOPIC_MAP.has(topic));
  const currentIndex = TOPICS.findIndex((t) => t.id === activeId);
  const current = TOPICS[currentIndex];
  const prev = currentIndex > 0 ? TOPICS[currentIndex - 1] : null;
  const next = currentIndex < TOPICS.length - 1 ? TOPICS[currentIndex + 1] : null;

  return (
    <div>
      <PageHeader
        title={
          <span className="inline-flex items-center gap-2.5">
            <BookOpen className="size-5 text-accent" />
            Documentation
          </span>
        }
        description="Practical reference for first-time setups, presets, services, multi-GPU mesh routing, and APIs."
        actions={
          current.appRoute ? (
            <Link to={current.appRoute.to} className={buttonClass("outline", "sm")}>
              {current.appRoute.label}
              <ExternalLink className="size-3.5" />
            </Link>
          ) : (
            <Link to="/access" className={buttonClass("outline", "sm")}>
              <Sparkles className="size-3.5" />
              Create API key
            </Link>
          )
        }
      />

      {/* Mobile topic strip */}
      <div className="mb-4 flex gap-1.5 overflow-x-auto pb-1 lg:hidden" role="navigation" aria-label="Documentation topics">
        {TOPICS.map((t) => {
          const on = t.id === activeId;
          return (
            <Link
              key={t.id}
              to="/docs/$topic"
              params={{ topic: t.id }}
              className={cn(
                "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-[3px] border px-2.5 text-[13px] font-medium transition-colors [&_svg]:size-3.5",
                on ? "border-accent bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:text-fg",
              )}
            >
              {t.icon}
              {t.title}
            </Link>
          );
        })}
      </div>

      <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)]">
        {/* Desktop topic sidebar */}
        <nav aria-label="Documentation topics" className="hidden lg:block">
          <div className="sticky top-20 flex flex-col gap-0.5 rounded-(--radius-card) border border-line bg-surface p-2">
            {TOPICS.map((t) => {
              const on = t.id === activeId;
              return (
                <Link
                  key={t.id}
                  to="/docs/$topic"
                  params={{ topic: t.id }}
                  aria-current={on ? "page" : undefined}
                  className={cn(
                    "flex h-8.5 items-center gap-2.5 rounded-r-[3px] rounded-l-none border-l-2 px-2.5 text-[13.5px] font-medium transition-colors [&_svg]:size-4",
                    on ? "border-accent bg-raised/70 text-fg" : "border-transparent text-muted hover:bg-raised/50 hover:text-fg",
                  )}
                >
                  <span className={on ? "text-accent" : "text-muted"}>{t.icon}</span>
                  <span className="truncate">{t.title}</span>
                </Link>
              );
            })}
          </div>
        </nav>

        {/* Main doc content */}
        <div className="min-w-0 space-y-4">
          {unknownTopic ? (
            <div className="rounded-[3px] border border-warn/40 bg-warn-soft px-4 py-2.5 text-[13px] text-fg">
              Unknown topic <code className="font-mono">{topic}</code> — showing <strong>Overview</strong> instead.
            </div>
          ) : null}

          <div className="flex flex-wrap items-baseline justify-between gap-2 border-b border-line pb-3">
            <div>
              <h2 className="text-lg font-semibold tracking-[-0.02em]">{current.title}</h2>
              <p className="mt-0.5 text-[13px] text-muted">{current.summary}</p>
            </div>
            <Badge tone="neutral" className="font-mono">
              /docs/{current.id}
            </Badge>
          </div>

          <div className="space-y-4">{current.render()}</div>

          <div className="flex items-center justify-between gap-3 border-t border-line pt-4">
            {prev ? (
              <Link to="/docs/$topic" params={{ topic: prev.id }} className={buttonClass("ghost", "sm")}>
                <ArrowLeft />
                {prev.title}
              </Link>
            ) : (
              <span />
            )}
            {next ? (
              <Link to="/docs/$topic" params={{ topic: next.id }} className={buttonClass("ghost", "sm")}>
                {next.title}
                <ArrowRight />
              </Link>
            ) : null}
          </div>
        </div>
      </div>
    </div>
  );
}

export function DocsTopicPage({ id }: { id: string }) {
  return <DocsPage topic={id} />;
}
