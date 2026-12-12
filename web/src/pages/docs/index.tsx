import type { ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import {
  Activity, ArrowLeft, ArrowRight, BookOpen, Boxes, Cpu, ExternalLink, FolderOpen, Home, KeyRound, Network, Settings,
  Terminal,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { buttonClass } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Code, PageHeader, Table } from "@/components/ui/misc";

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

function Section({ title, description, children }: { title: string; description?: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} />
      <CardBody className="space-y-3 text-[13.5px] leading-relaxed text-fg/90">{children}</CardBody>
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

const TOPICS: TopicDef[] = [
  {
    id: "overview",
    title: "Overview",
    summary: "Home dashboard, live host telemetry, loaded instances, and quick status.",
    icon: <Home />,
    appRoute: { to: "/", label: "Open Overview" },
    render: () => (
      <>
        <Section title="Home & quick status" description="At-a-glance health for the node you are managing.">
          <p className="text-muted">
            The Overview screen surfaces live CPU, memory, and GPU telemetry, currently loaded models and services,
            active background tasks, recent request throughput, and any pinned engine panels.
          </p>
          <BulletList
            items={[
              { label: "Loaded pill", text: "Always visible in the top bar. Shows how many models or services are loaded and lets you unload any instance immediately." },
              { label: "Computer switcher", text: "When nodes are linked, switch which computer you are managing (?on=<id>) from the header without leaving your current screen." },
              { label: "Command palette", text: "Press ⌘K (or Ctrl+K) anywhere to jump to a page, open a model or engine, or load a model." },
            ]}
          />
        </Section>
        <Section title="Telemetry & resource bars" description="Live host metrics sampled with short-TTL caching.">
          <BulletList
            items={[
              { label: "CPU & RAM", text: "Shows aggregate CPU utilization, 1-minute load average, peak per-core activity when available, and system memory usage." },
              { label: "GPU & VRAM", text: "Tracks per-GPU utilization, temperature, power draw, VRAM allocation, and top GPU processes." },
              { label: "CLI quick check", text: "Run llbox status (or llbox status --json) over SSH for the same node summary, linked peers, and active tasks." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "models",
    title: "Models",
    summary: "Model configurations, .ini presets, layered parameters, env.*, prompt tester, and routing.",
    icon: <Boxes />,
    appRoute: { to: "/models", label: "Open Models" },
    render: () => (
      <>
        <Section title="Layered parameters & .ini presets" description="How effective settings are resolved before an engine starts.">
          <p className="text-muted">
            Each model runs on an installed runner engine. Settings merge in layers from lowest to highest precedence,
            so you can share defaults across many models and override only what differs.
          </p>
          <BulletList
            items={[
              { label: "Engine defaults & .ini presets", text: "Import llama-swap / llama.cpp style .ini presets or define named profiles (e.g. fast, quality) applied across models on an engine." },
              { label: "Per-model overrides", text: "Edit basic or advanced parameters on the model detail page. The Effective view shows the exact final value and which layer set it." },
              { label: "Per-model env.*", text: "Add keys prefixed with env. (such as env.CUDA_VISIBLE_DEVICES or env.GGML_CUDA_ENABLE_UNIFIED_MEMORY) to inject environment variables for that model's process only." },
              { label: "Quick prompt tester", text: "Test chat, completion, or vision prompts directly from a model's page and measure time-to-first-token (TTFT) and generation tok/s." },
            ]}
          />
        </Section>
        <Section title="Routing prefixes & suffixes" description="Direct requests to a specific computer or optimize for cost/speed.">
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
                <td className="text-muted">Plain name. Routes to an online node that already has it loaded, otherwise the least busy node (own computers before workers).</td>
              </tr>
              <tr>
                <td><code>d:qwen3:8b</code> / <code>m:</code> / <code>s:</code></td>
                <td className="text-muted">Pins to the linked computer with that short prefix (no fallback if offline). Standard model tags like <code>qwen3:8b</code> keep working when not a node prefix.</td>
              </tr>
              <tr>
                <td><code>qwen3:8b:cheap</code></td>
                <td className="text-muted">With Costs enabled, routes to the allowed computer with the lowest price or estimated cost per million tokens.</td>
              </tr>
              <tr>
                <td><code>qwen3:8b:fast</code></td>
                <td className="text-muted">With Costs enabled, routes to the allowed computer with the highest measured/benchmarked generation speed adjusted for current load.</td>
              </tr>
            </tbody>
          </Table>
        </Section>
      </>
    ),
  },
  {
    id: "engines",
    title: "Engines & Services",
    summary: "Installing recipes, lifecycle controls (Start, Restart, Stop, Free VRAM), custom actions, and logs.",
    icon: <Cpu />,
    appRoute: { to: "/engines", label: "Open Engines" },
    render: () => (
      <>
        <Section title="Runners vs. services" description="Recipes package how llbox builds, configures, and supervises local software.">
          <BulletList
            items={[
              { label: "Runner engines", text: "Backends like llama.cpp or vLLM that load and serve models on demand according to scheduler capacity." },
              { label: "Services", text: "Standalone web apps or tools (such as Open WebUI or ComfyUI) managed as persistent or on-demand instances with optional gateway mounts." },
              { label: "Catalog & custom recipes", text: "Install from curated catalogs, paste a shared recipe code/YAML, or check for updates against your recipe library." },
            ]}
          />
        </Section>
        <Section title="Lifecycle, custom actions & logs" description="Operate running instances cleanly.">
          <BulletList
            items={[
              { label: "Start / Restart / Stop", text: "Launch services manually, restart after editing inputs or environment variables, or stop an active process." },
              { label: "Free VRAM", text: "When supported by the recipe, release GPU memory while keeping the instance warm for faster reload, or let the scheduler free it during eviction." },
              { label: "Custom actions & logs", text: "Recipes can expose custom buttons, toggles, and input forms (e.g. rebuild, health probe, cache clear) alongside live stdout/stderr log tailing." },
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
              { label: "Missing file detection", text: "Models with missing files show a prompt to download them automatically when a source (such as hf://org/repo/file) is configured." },
            ]}
          />
        </Section>
        <Section title="Hugging Face downloads" description="Pull GGUF, safetensors, and multi-part files directly onto the node.">
          <BulletList
            items={[
              { label: "Search & pick files", text: "Search Hugging Face repositories, inspect quantizations/shards, and queue background downloads tracked in Tasks." },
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
              { label: "System log", text: "Live tail of llbox's own daemon log for troubleshooting startup, scheduler decisions, or mesh links." },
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
              { label: "Roles & capabilities", text: "Assign built-in or custom roles scoped to capabilities like models.read, models.load, models.edit, installs.edit, files.write, or keys.manage." },
            ]}
          />
        </Section>
        <Section title="API keys, custom prefix & grants" description="Issue scoped keys for apps, scripts, and MCP clients.">
          <BulletList
            items={[
              { label: "Custom key prefix", text: "Keys default to llb_ but owners can configure a custom 2–16 character prefix ending in _ or - (existing llb_ keys continue working)." },
              { label: "Model, protocol & node grants", text: "Restrict a key with globs or regexes (e.g. qwen*, re:^qwen3-(8|14)b$, d:qwen*), allowed protocols (OpenAI, Anthropic, MCP), allowed nodes, and choose_computer." },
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
    summary: "Mesh linking, invite/join codes, workers, automatic backups, and public addresses.",
    icon: <Network />,
    appRoute: { to: "/network", label: "Open Network" },
    render: () => (
      <>
        <Section title="Mesh linking & workers" description="Connect your own computers or isolated GPU workers.">
          <BulletList
            items={[
              { label: "Invite & join", text: "Generate a one-line llbox join <code> command from Network → Link a computer (or llbox link invite). Works across LAN, VPNs, or NAT relay through a mutually reachable peer." },
              { label: "Own computer vs. Worker", text: "Your own computers replicate accounts, keys, preferences, and shares. Workers only run engines/models you send them and never receive your keys, accounts, or backups." },
              { label: "Node prefixes & encryption", text: "Each computer gets a short prefix (d, m, s…) for explicit routing. Internet links are encrypted automatically with per-node keys." },
            ]}
          />
        </Section>
        <Section title="Backups & public address" description="Recover fast from hardware loss and share links cleanly.">
          <BulletList
            items={[
              { label: "Automatic config backups", text: "Peers exchange encrypted-channel backups of model configs, profiles, recipes, and rules (never secrets, passwords, or weights). Replace a dead node with llbox link replace <name>." },
              { label: "Public address", text: "Set the cluster-wide public URL used when generating share links, or pin custom reachability addresses per node." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "settings",
    title: "Settings",
    summary: "Node identity, scheduler & eviction policies, pricing, optional features, and web access.",
    icon: <Settings />,
    appRoute: { to: "/settings", label: "Open Settings" },
    render: () => (
      <>
        <Section title="Scheduling & eviction" description="How llbox decides what stays in VRAM/RAM when capacity fills up.">
          <BulletList
            items={[
              { label: "Capacity & reserves", text: "Inspect detected VRAM and system memory capacity and configure reserve headroom so the OS stays responsive." },
              { label: "Eviction policies", text: "Choose when idle models are freed or stopped and how loading plans evict lower-priority or least-recently-used instances." },
            ]}
          />
        </Section>
        <Section title="Pricing, features & web access" description="Personalize your workspace and node exposure.">
          <BulletList
            items={[
              { label: "Optional features", text: "Toggle Costs & pricing, limits, macros, linking, workers, and raw flags per account." },
              { label: "Hourly cost & electricity", text: "Set rented hourly rates or watts × kWh per computer so llbox computes cost per million tokens and powers :cheap routing." },
              { label: "Web UI & appearance", text: "Control web UI exposure (on, local, off via llbox ui) and choose Light/Dark/System mode plus your preferred accent color in the sidebar." },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "api",
    title: "Gateway & API",
    summary: "OpenAI-compatible /v1, Anthropic-compatible /anthropic/v1, and MCP (/mcp & llbox mcp).",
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
                <td className="text-muted">Pass <code>Authorization: Bearer &lt;key&gt;</code>. Supports streaming, tools, and vision.</td>
              </tr>
              <tr>
                <td><Badge tone="accent">Anthropic</Badge></td>
                <td><code>/anthropic/v1</code> (<code>/anthropic/v1/messages</code>, <code>/anthropic/v1/models</code>)</td>
                <td className="text-muted">Works with Claude Code and Anthropic SDKs using <code>ANTHROPIC_BASE_URL=http://host:port/anthropic</code> and <code>x-api-key</code>.</td>
              </tr>
              <tr>
                <td><Badge tone="accent">MCP (HTTP)</Badge></td>
                <td><code>/mcp</code></td>
                <td className="text-muted">Streamable HTTP MCP endpoint gated by the key&apos;s MCP protocol grant.</td>
              </tr>
            </tbody>
          </Table>
          <Code>{`curl http://localhost:8080/v1/chat/completions \\
  -H "Authorization: Bearer llb_..." \\
  -H "Content-Type: application/json" \\
  -d '{"model":"qwen3:8b","messages":[{"role":"user","content":"Hello"}]}'`}</Code>
        </Section>
        <Section title="Desktop MCP via stdio (llbox mcp)" description="Bridge Claude Desktop, Cursor, or other local MCP clients.">
          <p className="text-muted">
            Run <code>llbox mcp</code> as a local stdio MCP server. It authenticates with <code>LLBOX_API_KEY</code> and
            exposes node status, model catalog, prompt/inference tools, and resource inspection to desktop AI clients.
          </p>
          <Code>{`{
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
}`}</Code>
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
        description="Practical reference for llbox models, engines, mesh networking, access control, and APIs."
        actions={
          current.appRoute ? (
            <Link to={current.appRoute.to} className={buttonClass("outline", "sm")}>
              {current.appRoute.label}
              <ExternalLink className="size-3.5" />
            </Link>
          ) : null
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
                "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border px-2.5 text-[13px] font-medium transition-colors [&_svg]:size-3.5",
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
                    "flex h-8.5 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium transition-colors [&_svg]:size-4",
                    on ? "bg-accent-soft text-accent" : "text-muted hover:bg-raised hover:text-fg",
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
            <div className="rounded-xl border border-warn/40 bg-warn-soft px-4 py-2.5 text-[13px] text-fg">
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
