import { Link } from "@tanstack/react-router";
import { ArrowRight, Boxes, Cpu, FolderOpen, Home } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Kbd, Table } from "@/components/ui/misc";
import { BulletList, Callout, CodeBlock, GlossaryGrid, Section, Shortcut, StepList, type TopicDef } from "./shared";

const PRESET_PRECEDENCE_EXAMPLE = `# 1. Global defaults — applies to EVERY model in this preset
[*]
ctx-size = 8192
flash-attn = true

# 2. Family layer — applies to models with family = qwen
[family.qwen]
jinja = true
cache-type-k = q8_0

# 3. Tag layer — applies to models tagged with "coding"
[tag.coding]
temp = 0.2

# 4. Model section — specific settings for this model alone
[Qwen-27B]
model = Qwen3-27B-Q4_K_M.gguf
family = qwen
tags = coding
ctx-size = 32768`;

const PRESET_EFFECTIVE_RESULT = `# Effective settings when Qwen-27B loads (later layers win):
flash-attn   = true   # from [*]
jinja        = true   # from [family.qwen]
cache-type-k = q8_0   # from [family.qwen]
temp         = 0.2    # from [tag.coding]
ctx-size     = 32768  # from [Qwen-27B] (overrides [*] value 8192)`;

export const CORE_TOPICS: TopicDef[] = [
  {
    id: "overview",
    title: "Overview",
    summary: "Plain-English introduction, core AI glossary, 5-step setup, simple vs. advanced mode, and dashboard shortcuts.",
    icon: <Home />,
    appRoute: { to: "/", label: "Open Overview" },
    keywords: ["start", "quick start", "beginner", "glossary", "simple", "advanced", "shortcuts", "telemetry", "gpu", "vram"],
    render: () => (
      <>
        <Section
          title="What is llbox?"
          description="Run private AI models on your own hardware without juggling terminals, flags, or out-of-memory crashes."
          badge="Start here"
        >
          <p className="text-muted">
            If you are new to local AI, think of <strong className="text-fg">llbox</strong> as the control center for your AI hardware.
            Instead of manually compiling inference software, hunting down files, and restarting servers every time you want to try a
            different model, llbox handles the entire lifecycle for you:
          </p>
          <BulletList
            items={[
              {
                label: "Installs AI engines",
                text: "One-click installation and updates for popular AI backends (runners) and self-hosted AI web apps (services).",
              },
              {
                label: "Downloads model files",
                text: "Search Hugging Face, pick the right file size for your GPU, and download models directly onto your machine.",
              },
              {
                label: "Manages GPU memory automatically",
                text: "Loads models when an app asks for them and unloads idle models automatically so you don't run out of VRAM.",
              },
              {
                label: "Standard API for all your apps",
                text: "Exposes OpenAI-compatible, Anthropic-compatible, and MCP endpoints protected by API keys so chat UIs, coding editors, and scripts work out of the box.",
              },
            ]}
          />
        </Section>

        <Section title="Core concepts glossary" description="Plain-English definitions for the terms you will see throughout llbox.">
          <GlossaryGrid
            items={[
              {
                term: "Engine / Runner",
                meaning:
                  "The software engine (such as llama.cpp, vLLM, SGLang, or MLX) that actually reads model files and runs AI math on your GPU or CPU.",
              },
              {
                term: "Model",
                meaning:
                  "A configured AI entry in llbox—combining a model name, its weight files on disk, and the settings (like context size) used to run it.",
              },
              {
                term: "Model File (Weights)",
                meaning:
                  "The large downloaded file(s) (like .gguf or .safetensors) containing the trained neural network knowledge.",
              },
              {
                term: "Preset",
                meaning:
                  "A saved .ini collection of models and shared rules tied to a runner engine, letting you switch entire setups (e.g. coding vs. vision) in one click.",
              },
              {
                term: "Layer (Global / Family / Tag)",
                meaning:
                  "A reusable block of settings inherited by multiple models at once—either globally [*], by architecture [family.*], or by label [tag.*].",
              },
              {
                term: "VRAM vs. RAM",
                meaning:
                  "VRAM is ultra-fast memory on your graphics card (GPU); RAM is slower system memory. Keeping models inside VRAM gives the fastest replies.",
              },
              {
                term: "Gateway & API Key",
                meaning:
                  "llbox's single web address that apps talk to, guarded by llb_... API keys created in Access to control permissions and track usage.",
              },
              {
                term: "Linked Computers (Mesh)",
                meaning:
                  "Connect multiple PCs or servers running llbox so you can manage them from one dashboard, share presets, and route requests to whichever machine has space.",
              },
            ]}
          />
        </Section>

        <Section title="First-time setup step-by-step" description="Go from a fresh machine to chatting with local AI in five steps.">
          <StepList
            steps={[
              {
                title: "Install a runner engine from Catalog",
                body: (
                  <>
                    Open <Link to="/catalog" className="text-accent hover:underline">Catalog</Link> and install a runner suited to your hardware
                    (for most NVIDIA, AMD, or CPU setups, start with <strong className="text-fg">llama.cpp</strong>).
                  </>
                ),
              },
              {
                title: "Download model weights in Files",
                body: (
                  <>
                    Go to <Link to="/files" className="text-accent hover:underline">Files</Link>, open the Download tab, search Hugging Face
                    for a model that fits your GPU memory, and download its <code className="text-fg">.gguf</code> file.
                  </>
                ),
              },
              {
                title: "Add or activate a Preset on Models",
                body: (
                  <>
                    Visit <Link to="/models" className="text-accent hover:underline">Models</Link> to add your downloaded file as a model—or
                    activate a saved preset from your library so your engine knows which models to serve.
                  </>
                ),
              },
              {
                title: "Try a prompt in Playground or Quick Tester",
                body: (
                  <>
                    Open <Link to="/playground" className="text-accent hover:underline">Playground</Link> (or click Test on any model card) and
                    send a message. llbox loads the model automatically and streams the reply.
                  </>
                ),
              },
              {
                title: "Create an API key in Access and connect your favorite app",
                body: (
                  <>
                    Open <Link to="/access" className="text-accent hover:underline">Access</Link> to create an API key, then point your coding
                    editor, chat UI, or script at llbox&apos;s gateway URL.
                  </>
                ),
              },
            ]}
          />
        </Section>

        <Section title="Simple mode vs. Advanced features" description="Start clean and reveal power-user tools only when you need them.">
          <Callout tone="tip" title="Just the basics">
            New accounts can stay in <strong className="text-fg">Just the basics</strong> mode to keep the sidebar focused on models,
            engines, files, and API keys. Everything works cleanly without clutter.
          </Callout>
          <BulletList
            items={[
              {
                label: "Turn on advanced features anytime",
                text: (
                  <>
                    Open <Link to="/settings" className="text-accent hover:underline">Settings → Your features</Link> to toggle costs &amp;
                    pricing, rate/spend limits, parameter macros, linked computers, workers, UI customization, or raw engine flags per account.
                  </>
                ),
              },
              {
                label: "Per-user visibility",
                text: "Feature toggles only simplify your interface—the underlying API and saved configurations keep working regardless of which view a user picks.",
              },
            ]}
          />
        </Section>

        <Section title="Dashboard & keyboard shortcuts" description="Monitor hardware health at a glance and navigate faster.">
          <BulletList
            items={[
              {
                label: "Loaded pill",
                text: "Always visible in the top bar. Shows currently loaded models and lets you unload or free VRAM in one click.",
              },
              {
                label: "Computer switcher",
                text: "When computers are linked, switch which machine you are managing from the header without leaving your current page.",
              },
              {
                label: "Live CPU, RAM & multi-GPU telemetry",
                text: "Tracks CPU utilization, 1m load average, system RAM, per-GPU VRAM usage, temperature, power draw, and active GPU processes.",
              },
              {
                label: "CLI status check",
                text: (
                  <>
                    Run <code className="text-fg">llbox status</code> (or <code className="text-fg">llbox status --json</code>) over SSH for
                    the same node summary, peers, and active background tasks.
                  </>
                ),
              },
            ]}
          />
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
      </>
    ),
  },
  {
    id: "models",
    title: "Models, Presets & Layers",
    summary: "How presets work, global/family/tag/profile layers, exact precedence order, effective settings, env.* vars, and mesh routing.",
    icon: <Boxes />,
    appRoute: { to: "/models", label: "Open Models" },
    keywords: [
      "models",
      "preset",
      "presets",
      "ini",
      "layers",
      "family",
      "families",
      "tag",
      "tags",
      "profile",
      "params",
      "parameters",
      "env",
      "routing",
      "prefix",
      "cheap",
      "fast",
      "activate",
      "switch",
      "deactivate",
    ],
    render: () => (
      <>
        <Section
          title="How Presets work (from scratch)"
          description="Swap whole collections of models and tuning settings together instead of editing models one by one."
          badge="1-click swap"
        >
          <p className="text-muted">
            A <strong className="text-fg">Preset</strong> is a saved <code className="text-fg">.ini</code> collection of model definitions and
            shared parameter layers tied to a specific runner engine (such as <code className="text-fg">llama-server</code> or{" "}
            <code className="text-fg">vllm</code>). Think of a preset as a named profile for your server—for example, a{" "}
            <em>Coding</em> preset, a <em>Vision</em> preset, or a <em>Low-VRAM</em> preset.
          </p>
          <BulletList
            items={[
              {
                label: "Activate, Switch & Deactivate per engine",
                text: "Click Activate to load a preset onto an idle engine, Switch to swap an engine from its current preset to another one, or Deactivate to clear the active preset on that engine.",
              },
              {
                label: "Sort by engine & shared library sync",
                text: "Saved presets can be sorted by engine, name, or last updated. Because presets live in your shared library, every linked personal computer keeps the same presets in sync automatically.",
              },
            ]}
          />
          <div className="grid gap-2.5 sm:grid-cols-3">
            <div className="rounded-[3px] border border-line bg-raised/35 p-3">
              <div className="text-[13px] font-semibold text-fg">Models view</div>
              <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
                Click any model in the list to open its focused parameter editor, plus the <strong className="text-fg">Raw parameters</strong>{" "}
                textbox at the bottom for editing just that model&apos;s <code className="text-fg">key = value</code> lines without touching the
                rest of the file.
              </p>
            </div>
            <div className="rounded-[3px] border border-line bg-raised/35 p-3">
              <div className="text-[13px] font-semibold text-fg">Layers view</div>
              <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
                Click <code className="text-fg">[*]</code>, <code className="text-fg">[family.*]</code>, or{" "}
                <code className="text-fg">[tag.*]</code> sections to manage shared rules inherited by matching models.
              </p>
            </div>
            <div className="rounded-[3px] border border-line bg-raised/35 p-3">
              <div className="text-[13px] font-semibold text-fg">Raw .ini view</div>
              <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
                Full-file editor when you want to paste, copy, import, or bulk-edit the entire preset <code className="text-fg">.ini</code>{" "}
                file in one place.
              </p>
            </div>
          </div>
        </Section>

        <Section
          title="How Families, Tags & Layers work"
          description="Set shared flags once instead of repeating the same parameters across dozens of models."
        >
          <p className="text-muted">
            Instead of copying <code className="text-fg">flash-attn = true</code> or <code className="text-fg">jinja = true</code> into every
            model, llbox lets you organize shared settings into layers:
          </p>
          <BulletList
            items={[
              {
                label: "Global defaults ([*])",
                text: (
                  <>
                    Settings placed in <code className="text-fg">[*]</code> apply to <em>every</em> model in the preset (for example,{" "}
                    <code className="text-fg">flash-attn = true</code> and <code className="text-fg">ctx-size = 8192</code>).
                  </>
                ),
              },
              {
                label: "Families ([family.<name>])",
                text: (
                  <>
                    A model family represents models built on the same architecture—such as <code className="text-fg">qwen</code>,{" "}
                    <code className="text-fg">llama</code>, <code className="text-fg">gemma</code>, <code className="text-fg">deepseek</code>,
                    or <code className="text-fg">mistral</code>—which often share chat-template or KV-cache quirks. Every model with that
                    family automatically inherits its <code className="text-fg">[family.&lt;name&gt;]</code> layer.
                  </>
                ),
              },
              {
                label: "Tags ([tag.<name>])",
                text: (
                  <>
                    Reusable labels you can attach to any model across different families, such as <code className="text-fg">vision</code>,{" "}
                    <code className="text-fg">reasoning</code>, <code className="text-fg">coding</code>, or{" "}
                    <code className="text-fg">large</code>. A model can carry multiple tags (for example <code className="text-fg">vision</code>{" "}
                    + <code className="text-fg">coding</code>), and each matching <code className="text-fg">[tag.&lt;name&gt;]</code> layer
                    is applied automatically.
                  </>
                ),
              },
              {
                label: "Profiles (optional)",
                text: (
                  <>
                    Named tuning overlays (like <code className="text-fg">long-context</code> or <code className="text-fg">low-vram</code>)
                    you can switch on for an engine without duplicating any model entries.
                  </>
                ),
              },
            ]}
          />

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2 rounded-[3px] border border-line bg-raised/25 p-3">
              <div className="text-[13px] font-semibold text-fg">Apply a Family layer</div>
              <StepList
                steps={[
                  {
                    title: "Set the model's family",
                    body: (
                      <>
                        Open the model&apos;s <strong className="text-fg">Details</strong> tab (or add <code className="text-fg">family = qwen</code>{" "}
                        in the preset) and save.
                      </>
                    ),
                  },
                  {
                    title: "Create [family.qwen] in Layers",
                    body: (
                      <>
                        Switch to <strong className="text-fg">Layers</strong>, add <code className="text-fg">family.qwen</code>, and set flags
                        like <code className="text-fg">jinja = true</code> and <code className="text-fg">cache-type-k = q8_0</code>. Every
                        Qwen model now inherits them.
                      </>
                    ),
                  },
                ]}
              />
            </div>

            <div className="space-y-2 rounded-[3px] border border-line bg-raised/25 p-3">
              <div className="text-[13px] font-semibold text-fg">Apply a Tag layer</div>
              <StepList
                steps={[
                  {
                    title: "Attach tags to the model",
                    body: (
                      <>
                        In <strong className="text-fg">Details</strong> (or <code className="text-fg">tags = coding, vision</code> in the
                        preset), list comma-separated tags for what the model is good at.
                      </>
                    ),
                  },
                  {
                    title: "Create [tag.coding] or [tag.vision]",
                    body: (
                      <>
                        In <strong className="text-fg">Layers</strong>, add <code className="text-fg">tag.coding</code> (e.g.{" "}
                        <code className="text-fg">temp = 0.2</code>). Every model tagged <code className="text-fg">coding</code> inherits it
                        regardless of family.
                      </>
                    ),
                  },
                ]}
              />
            </div>
          </div>
        </Section>

        <Section
          title="Exact precedence order & worked example"
          description="When two layers set the same parameter, later layers always win."
        >
          <div className="flex flex-wrap items-center gap-1.5 rounded-[3px] border border-line bg-raised/50 px-3.5 py-2.5 text-[12.5px]">
            <Badge>1. Engine / Global [*]</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge>2. Family [family.*]</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge>3. Tags [tag.*]</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge>4. Profile</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge tone="accent">5. Model [name]</Badge>
            <ArrowRight className="size-3.5 text-faint" />
            <Badge tone="ok">6. Request overrides</Badge>
            <span className="ml-auto text-xs font-medium text-muted">Later layers win</span>
          </div>

          <div className="grid gap-3 lg:grid-cols-2">
            <CodeBlock title="Example preset layers" code={PRESET_PRECEDENCE_EXAMPLE} />
            <CodeBlock title="Resulting effective flags for Qwen-27B" code={PRESET_EFFECTIVE_RESULT} />
          </div>

          <BulletList
            items={[
              {
                label: "Effective view",
                text: "Open any model's Settings tab to inspect each parameter's final effective value and see a badge showing which layer (Global, Family, Tag, Profile, or this model) set or overrode it.",
              },
              {
                label: "Per-model env.* variables",
                text: (
                  <>
                    Add keys prefixed with <code className="text-fg">env.</code> (such as{" "}
                    <code className="text-fg">env.CUDA_VISIBLE_DEVICES=0,1</code> for multi-GPU pinning or{" "}
                    <code className="text-fg">env.GGML_CUDA_ENABLE_UNIFIED_MEMORY=1</code>) to pass environment variables to that model&apos;s
                    process only.
                  </>
                ),
              },
            ]}
          />
        </Section>

        <Section
          title="Mesh routing prefixes & suffixes"
          description="Target a specific linked computer or tell llbox to optimize for lowest cost or fastest speed."
        >
          <Table>
            <thead>
              <tr>
                <th>Model string</th>
                <th>Behavior</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td>
                  <code>qwen3:8b</code>
                </td>
                <td className="text-muted">
                  Auto-routes to an online node that already has the model loaded, or otherwise the least busy node (your own computers before
                  external workers).
                </td>
              </tr>
              <tr>
                <td>
                  <code>d:qwen3:8b</code> / <code>m:</code> / <code>s:</code>
                </td>
                <td className="text-muted">
                  Pins the request to the linked computer with that short prefix (no fallback if that machine is offline). Standard model tags
                  like <code>qwen3:8b</code> work normally when not matching a node prefix.
                </td>
              </tr>
              <tr>
                <td>
                  <code>qwen3:8b:cheap</code>
                </td>
                <td className="text-muted">
                  Routes to the allowed computer with the lowest configured hourly/electricity cost per million tokens.
                </td>
              </tr>
              <tr>
                <td>
                  <code>qwen3:8b:fast</code>
                </td>
                <td className="text-muted">
                  Routes to the allowed computer with the highest measured or benchmarked generation speed adjusted for current load.
                </td>
              </tr>
            </tbody>
          </Table>
          <Callout tone="info" title="Cost & speed routing">
            The <code>:cheap</code> and <code>:fast</code> suffixes become active when <strong className="text-fg">Costs &amp; pricing</strong>{" "}
            is enabled in <Link to="/settings" className="text-accent hover:underline">Settings</Link>.
          </Callout>
        </Section>
      </>
    ),
  },
  {
    id: "engines",
    title: "Engines & Services",
    summary: "Runners vs. services, catalog installs, Start/Restart/Stop/Free VRAM, custom parameters, configs, embedded WebUIs, and actions.",
    icon: <Cpu />,
    appRoute: { to: "/engines", label: "Open Engines" },
    keywords: [
      "engines",
      "runners",
      "services",
      "catalog",
      "llama.cpp",
      "vllm",
      "sglang",
      "mlx",
      "open webui",
      "comfyui",
      "vram",
      "free vram",
      "config",
      "actions",
      "sudo",
      "logs",
      "custom params",
    ],
    render: () => (
      <>
        <Section title="Runners vs. Services" description="Understand the two kinds of software you can install from the Catalog.">
          <GlossaryGrid
            items={[
              {
                term: "Runner (Model Backend)",
                meaning:
                  "An inference engine such as llama.cpp, vLLM, SGLang, or MLX. Runners stay idle until a model is requested, then load and unload models on demand via the scheduler.",
              },
              {
                term: "Service (AI Web App)",
                meaning:
                  "A standalone AI application such as Open WebUI or ComfyUI that runs alongside your models with its own gateway route and Start/Stop controls.",
              },
            ]}
          />
        </Section>

        <Section title="Installing & updating from Catalog" description="Add new engines with hardware-aware recipes and live task progress.">
          <StepList
            steps={[
              {
                title: "Pick a recipe in Catalog",
                body: (
                  <>
                    Open <Link to="/catalog" className="text-accent hover:underline">Catalog</Link> and choose a runner or service recipe.
                  </>
                ),
              },
              {
                title: "Inspect hardware compatibility",
                body: "Check GPU vendor, CUDA/ROCm/Metal support, and any recipe install options before clicking Install.",
              },
              {
                title: "Watch live build and download progress",
                body: (
                  <>
                    Track every step in <Link to="/activity" className="text-accent hover:underline">Activity → Tasks</Link> or on the
                    engine&apos;s Install tab. When a newer recipe version appears later, update directly from the engine&apos;s page.
                  </>
                ),
              },
            ]}
          />
        </Section>

        <Section title="Lifecycle controls" description="Start, stop, and reclaim GPU memory cleanly without leaving stray processes behind.">
          <BulletList
            items={[
              {
                label: "Start / Restart / Stop",
                text: "Launch services on demand, restart cleanly after changing config files or parameters, or stop an active process.",
              },
              {
                label: "Free VRAM",
                text: "Unloads model weights from GPU memory while keeping the runner ready to reload quickly—or let llbox's scheduler free VRAM automatically during eviction.",
              },
              {
                label: "lifecycle.cleanup hooks",
                text: "Recipes can define cleanup commands that run automatically after stop or removal to remove temporary sockets, lock files, or scratch caches.",
              },
            ]}
          />
        </Section>

        <Section
          title="Configs, Custom parameters, Embedded WebUIs & Actions"
          description="Tune engine flags, edit config files in place, use integrated web UIs, and run recipe tools safely."
        >
          <BulletList
            items={[
              {
                label: "Configs tab (config_files)",
                text: "When a recipe declares configuration files, a Configs tab appears with a built-in editor, unsaved-changes warning, and one-click save.",
              },
              {
                label: "Custom parameters (Parameters tab)",
                text: "For runner engines, customize which engine parameters appear in Basic vs. Advanced view, adjust labels/groups, or register custom flags not listed in the default schema.",
              },
              {
                label: "Embedded WebUIs",
                text: "Services with an embed panel render directly inside their Overview card—expand to full height (80vh), minimize, or pop out into a dedicated browser tab.",
              },
              {
                label: "Actions & administrator guard",
                text: "Recipe actions support buttons, toggles, input forms, confirmation prompts, and semantic color tones. Actions requiring sudo stay blocked until explicitly allowed on the Actions tab.",
              },
              {
                label: "Live Logs tab",
                text: "Stream stdout and stderr output in real time with search filtering and auto-follow for troubleshooting builds or model startup.",
              },
            ]}
          />
        </Section>
      </>
    ),
  },
  {
    id: "files",
    title: "Files & Downloads",
    summary: "Plain-English guide to GGUF, quantization, safetensors, and mmproj files, plus Hugging Face downloads, uploads, and peer pulls.",
    icon: <FolderOpen />,
    appRoute: { to: "/files", label: "Open Files" },
    keywords: [
      "files",
      "downloads",
      "hugging face",
      "hf",
      "gguf",
      "safetensors",
      "quant",
      "quantization",
      "q4_k_m",
      "mmproj",
      "vision",
      "shards",
      "upload",
      "pull",
      "token",
      "gated",
    ],
    render: () => (
      <>
        <Section
          title="Understanding AI model files"
          description="A zero-jargon guide to picking the right files when downloading a model."
        >
          <GlossaryGrid
            items={[
              {
                term: "GGUF",
                meaning:
                  "Single-file (or multi-part sharded) format used by llama.cpp. It is the easiest format to download, move, and run when getting started.",
              },
              {
                term: "Quantization (Q4_K_M, Q6_K, Q8_0)",
                meaning:
                  "Compression level for model weights. Lower numbers (Q4) use less VRAM and run faster; higher numbers (Q8) keep more precision. Q4_K_M is the standard starting point.",
              },
              {
                term: "Safetensors",
                meaning:
                  "Multi-file folder format (often Full, FP8, or AWQ) used by high-throughput engines like vLLM, SGLang, and MLX.",
              },
              {
                term: "mmproj file",
                meaning:
                  "A companion vision projector file needed alongside a vision-capable model so it can understand images you attach.",
              },
            ]}
          />
        </Section>

        <Section title="Downloading from Hugging Face step-by-step" description="Fetch weights directly onto your node without leaving the browser.">
          <StepList
            steps={[
              {
                title: "Search in Files → Download",
                body: (
                  <>
                    Open <Link to="/files" className="text-accent hover:underline">Files</Link>, switch to the <strong className="text-fg">Download</strong>{" "}
                    tab, and search by model name or paste a Hugging Face URL / repo ID.
                  </>
                ),
              },
              {
                title: "Inspect the repository file tree",
                body: "Click a repository to browse its folders, file sizes, and quick-pick quantization chips.",
              },
              {
                title: "Check the files you need",
                body: (
                  <>
                    Select the <code className="text-fg">.gguf</code> quantization you want (for split models, select all numbered shards) and
                    include the <code className="text-fg">mmproj</code> file if it is a vision model.
                  </>
                ),
              },
              {
                title: "Start the background download",
                body: (
                  <>
                    Queue the download and monitor speed and completion in{" "}
                    <Link to="/activity" className="text-accent hover:underline">Activity → Tasks</Link>—it continues even if you close the tab.
                  </>
                ),
              },
            ]}
          />
        </Section>

        <Section title="Managing local files, uploads & peer pulls" description="Organize storage on disk and avoid downloading the same weights twice.">
          <BulletList
            items={[
              {
                label: "Directory browser",
                text: "Browse folders inside your node's models directory, inspect file sizes, create folders, rename files, or remove weights you no longer use.",
              },
              {
                label: "Model reference badges",
                text: "Files used by configured models display reference badges so you don't accidentally delete active weights. Models missing files on disk show a download prompt when an hf:// source is set.",
              },
              {
                label: "Direct browser upload",
                text: "Drag and drop weights or click Upload in Files to transfer model files directly from your computer with live upload progress.",
              },
              {
                label: "Pull from peer",
                text: "When computers are linked on your mesh, use Pull from peer to copy a model file over your local network from another node instead of downloading it from the internet twice.",
              },
              {
                label: "Hugging Face token for gated models",
                text: (
                  <>
                    Models that require license approval (such as Llama or Gemma) need a Hugging Face access token configured in{" "}
                    <Link to="/settings" className="text-accent hover:underline">Settings</Link>. Tokens stay local to each node and are
                    excluded from mesh backups.
                  </>
                ),
              },
            ]}
          />
        </Section>
      </>
    ),
  },
];
