import { Link } from "@tanstack/react-router";
import { ArrowRight, Boxes, Cpu, FolderOpen, Home } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Kbd, Table } from "@/components/ui/misc";
import { BulletList, Callout, CodeBlock, GlossaryGrid, Section, Shortcut, StepList, type TopicDef } from "./shared";

const MINIMAL_PRESET_INI = `# Global defaults — apply to every model in this preset
[*]
ctx-size = 8192
flash-attn = true

# Tag layers — apply to models carrying those tags (in listed order)
[tag.qwen]
jinja = true
cache-type-k = q8_0

[tag.vision]
image-min-tokens = 1024

[tag.coding]
temp = 0.2

# Model section — defines Qwen-27B and overrides ctx-size
[Qwen-27B]
model = Qwen3-27B-Q4_K_M.gguf
mmproj = mmproj-Qwen3-27B-F16.gguf
llbox-tags = qwen, vision, coding
ctx-size = 32768`;

const LAYER_GLOBAL_SYNTAX = `[*]
ctx-size = 8192
flash-attn = true`;

const LAYER_TAG_SYNTAX = `# Tag definitions
[tag.qwen]
jinja = true
cache-type-k = q8_0

[tag.vision]
temp = 0.4
image-min-tokens = 1024

[tag.coding]
temp = 0.2

# Attach one or multiple tags in order (later tags win on conflicts):
[Qwen-27B]
model = Qwen3-27B-Q4_K_M.gguf
llbox-tags = qwen, vision, coding`;

const WORKED_PRECEDENCE_INI = `[*]
ctx-size = 8192
flash-attn = true
temp = 0.7

[tag.qwen]
jinja = true
cache-type-k = q8_0

[tag.vision]
temp = 0.4
image-min-tokens = 1024

[tag.coding]
temp = 0.2

[Qwen-27B]
model = Qwen/Qwen3-27B-Q4_K_M.gguf
mmproj = Qwen/mmproj-Qwen3-27B-F16.gguf
model-draft = Qwen/Qwen3-0.6B-Q8_0.gguf
llbox-tags = qwen, vision, coding
ctx-size = 32768
env.CUDA_VISIBLE_DEVICES = 0,1`;

const HF_PORTABLE_EXAMPLE = `# Portable Hugging Face weight reference — downloads automatically if missing
[Qwen3-8B]
model = hf://bartowski/Qwen_Qwen3-8B-GGUF/Qwen_Qwen3-8B-Q4_K_M.gguf`;

export const CORE_TOPICS: TopicDef[] = [
  {
    id: "overview",
    title: "Overview",
    summary: "Plain-English introduction, core AI glossary, 5-step setup, simple vs. advanced mode, and dashboard shortcuts.",
    icon: <Home />,
    appRoute: { to: "/", label: "Open Overview" },
    keywords: ["start", "quick start", "beginner", "glossary", "simple", "advanced", "shortcuts", "telemetry", "gpu", "vram"],
    subdocs: [
      {
        id: "quick-start",
        title: "Quick start",
        summary: "Plain-English overview of llbox and a 5-step guide from fresh install to first prompt.",
        keywords: ["start", "quick start", "beginner", "setup", "install", "first time"],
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
          </>
        ),
      },
      {
        id: "concepts",
        title: "Core concepts glossary",
        summary: "Plain-English definitions for runners, models, presets, layers, VRAM, API keys, and linked computers.",
        keywords: ["glossary", "terms", "runner", "engine", "preset", "layer", "vram", "ram", "gateway", "mesh"],
        render: () => (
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
                    "A configured AI entry in llbox—combining a model ID, its weight files on disk, and the settings (like context size) used to run it.",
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
                  term: "Layer ([*], [tag.*])",
                  meaning:
                    "A reusable block of settings inherited by multiple models at once—[*] global defaults and [tag.*] tag layers.",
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
        ),
      },
      {
        id: "interface",
        title: "Interface & shortcuts",
        summary: "Simple vs. advanced features, live GPU telemetry, loaded pill, computer switcher, CLI status, and shortcuts.",
        keywords: ["simple", "advanced", "features", "telemetry", "loaded pill", "computer switcher", "llbox status", "shortcuts"],
        render: () => (
          <>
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
    ],
  },
  {
    id: "models",
    title: "Models & Presets",
    summary: "Presets & .ini swapping, tags & layers, exact precedence order, env.* variables, and mesh routing.",
    icon: <Boxes />,
    appRoute: { to: "/models", label: "Open Models" },
    keywords: [
      "models",
      "preset",
      "presets",
      "ini",
      "layers",
      "tag",
      "tags",
      "llbox-tags",
      "by tag",
      "profile",
      "precedence",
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
    subdocs: [
      {
        id: "presets",
        title: "Presets & .ini swapping",
        summary: "Save .ini model collections per engine, swap setups in one click, and edit via Models, Layers, or Raw .ini views.",
        keywords: ["preset", "presets", "ini", "activate", "switch", "deactivate", "library", "raw parameters"],
        render: () => (
          <>
            <Section
              title="How Presets work"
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
            </Section>

            <Section title="Three preset editor views" description="Inspect individual models, shared layers, or the full .ini file.">
              <div className="grid gap-2.5 sm:grid-cols-3">
                <div className="rounded-[3px] border border-line bg-raised/35 p-3">
                  <div className="text-[13px] font-semibold text-fg">Models view</div>
                  <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
                    Click any model in the list to open its focused parameter editor, plus the{" "}
                    <strong className="text-fg">Raw parameters</strong> textbox at the bottom for editing just that model&apos;s{" "}
                    <code className="text-fg">key = value</code> lines without touching the rest of the file.
                  </p>
                </div>
                <div className="rounded-[3px] border border-line bg-raised/35 p-3">
                  <div className="text-[13px] font-semibold text-fg">Layers view</div>
                  <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
                    Click any <code className="text-fg">[*]</code> or <code className="text-fg">[tag.*]</code> section to manage shared
                    rules inherited by matching models.
                  </p>
                </div>
                <div className="rounded-[3px] border border-line bg-raised/35 p-3">
                  <div className="text-[13px] font-semibold text-fg">Raw .ini view</div>
                  <p className="mt-1 text-[12.5px] leading-relaxed text-muted">
                    Whole-file editor when you want to paste, copy, import, or bulk-edit the entire preset{" "}
                    <code className="text-fg">.ini</code> file in one place.
                  </p>
                </div>
              </div>
              <CodeBlock title="Complete minimal preset (.ini)" code={MINIMAL_PRESET_INI} />
            </Section>
          </>
        ),
      },
      {
        id: "tags-and-layers",
        title: "Tags & layers",
        summary: "Define [*] global defaults and [tag.*] layers, attach ordered llbox-tags, group models by tag, and use profiles.",
        keywords: ["tag", "tags", "llbox-tags", "by tag", "layers", "global", "profile", "long-context", "low-vram"],
        render: () => (
          <>
            <Section
              title="Global defaults ([*])"
              description="Apply baseline settings to every model belonging to an engine or preset."
            >
              <p className="text-muted">
                Any <code className="text-fg">key = value</code> line under <code className="text-fg">[*]</code> applies to <em>every</em>{" "}
                model on that runner unless a more specific layer overrides it.
              </p>
              <CodeBlock title="Global layer syntax" code={LAYER_GLOBAL_SYNTAX} />
            </Section>

            <Section
              title="Tags ([tag.<name>]) & multiple tags"
              description="Share architecture or capability settings with reusable tags—and control precedence by tag order."
            >
              <BulletList
                items={[
                  {
                    label: "Set tags in .ini / Raw parameters box",
                    text: (
                      <>
                        Use a comma-separated list: <code className="text-fg">llbox-tags = qwen, vision, coding</code>.
                      </>
                    ),
                  },
                  {
                    label: "Set tags in the Model Detail UI",
                    text: (
                      <>
                        Open <strong className="text-fg">Models → click model → Details tab → Tags</strong> and enter comma-separated tags (e.g.{" "}
                        <code className="text-fg">qwen, vision, coding</code>).
                      </>
                    ),
                  },
                  {
                    label: "Left-to-right precedence when tags overlap",
                    text: (
                      <>
                        Tags are applied left-to-right in the exact order listed. If multiple tags set the same key, later tags win over earlier
                        tags (below, <code className="text-fg">[tag.coding]</code> overrides <code className="text-fg">temp</code> from{" "}
                        <code className="text-fg">[tag.vision]</code>).
                      </>
                    ),
                  },
                  {
                    label: "Group models on the Models list (By tag)",
                    text: (
                      <>
                        Switch the Models list grouping to <strong className="text-fg">By tag</strong> to organize models by their unique tag
                        combination (for example, grouping all <code className="text-fg">qwen, vision, coding</code> models together).
                      </>
                    ),
                  },
                ]}
              />
              <CodeBlock title="Tag layers & multi-tag syntax" code={LAYER_TAG_SYNTAX} />
            </Section>

            <Section
              title="Profiles"
              description="Temporarily shift an engine's behavior without duplicating model definitions."
            >
              <p className="text-muted">
                Named profiles (such as <code className="text-fg">long-context</code> or <code className="text-fg">low-vram</code>) let you
                apply temporary tuning overrides across an engine&apos;s models without duplicating any model entries. Create a profile under{" "}
                <strong className="text-fg">Models → Layers → Profiles → Add profile</strong>, then select it from the{" "}
                <strong className="text-fg">Profile</strong> dropdown in any model&apos;s <strong className="text-fg">Settings</strong> tab to
                activate it for that engine.
              </p>
            </Section>
          </>
        ),
      },
      {
        id: "precedence-and-syntax",
        title: "Precedence, files & env.*",
        summary: "Exact 5-layer resolution order, worked INI example with resolved values, and special keys reference.",
        keywords: ["precedence", "resolve", "effective", "model", "mmproj", "model-draft", "hf://", "env.", "boolean"],
        render: () => (
          <>
            <Section
              title="Exact precedence order"
              description="When multiple layers set the same parameter, later layers always win."
            >
              <div className="flex flex-wrap items-center gap-1.5 rounded-[3px] border border-line bg-raised/50 px-3.5 py-2.5 text-[12.5px]">
                <Badge>1. Engine default [*]</Badge>
                <ArrowRight className="size-3.5 text-faint" />
                <Badge>2. Tags [tag.*] (in listed order)</Badge>
                <ArrowRight className="size-3.5 text-faint" />
                <Badge tone="accent">3. Model [name]</Badge>
                <ArrowRight className="size-3.5 text-faint" />
                <Badge>4. Profile</Badge>
                <ArrowRight className="size-3.5 text-faint" />
                <Badge tone="ok">5. Request overrides</Badge>
                <span className="ml-auto text-xs font-medium text-muted">Later layers win</span>
              </div>
              <p className="text-muted">
                Open any model&apos;s <strong className="text-fg">Settings</strong> tab to inspect each parameter&apos;s final effective value and
                see which layer supplied or overrode it.
              </p>
            </Section>

            <Section
              title="Worked example & resolved values"
              description="Trace how each parameter resolves for [Qwen-27B] across global, ordered tags, and model settings."
            >
              <CodeBlock title="Preset .ini snippet" code={WORKED_PRECEDENCE_INI} />
              <Table>
                <thead>
                  <tr>
                    <th>Parameter</th>
                    <th>Final value</th>
                    <th>Winning layer</th>
                    <th>Why</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td>
                      <code>flash-attn</code>
                    </td>
                    <td>
                      <code>true</code>
                    </td>
                    <td>
                      <Badge>1. Engine default [*]</Badge>
                    </td>
                    <td className="text-muted">Set in <code>[*]</code> and not overridden by later layers.</td>
                  </tr>
                  <tr>
                    <td>
                      <code>jinja</code>
                    </td>
                    <td>
                      <code>true</code>
                    </td>
                    <td>
                      <Badge>2. Tag [tag.qwen]</Badge>
                    </td>
                    <td className="text-muted">Applied from the first tag in <code>llbox-tags</code>.</td>
                  </tr>
                  <tr>
                    <td>
                      <code>cache-type-k</code>
                    </td>
                    <td>
                      <code>q8_0</code>
                    </td>
                    <td>
                      <Badge>2. Tag [tag.qwen]</Badge>
                    </td>
                    <td className="text-muted">Inherited from <code>[tag.qwen]</code>.</td>
                  </tr>
                  <tr>
                    <td>
                      <code>image-min-tokens</code>
                    </td>
                    <td>
                      <code>1024</code>
                    </td>
                    <td>
                      <Badge>2. Tag [tag.vision]</Badge>
                    </td>
                    <td className="text-muted">Applied from <code>vision</code> in <code>llbox-tags</code>.</td>
                  </tr>
                  <tr>
                    <td>
                      <code>temp</code>
                    </td>
                    <td>
                      <code>0.2</code>
                    </td>
                    <td>
                      <Badge>2. Tag [tag.coding]</Badge>
                    </td>
                    <td className="text-muted">
                      Overrides <code>0.7</code> (<code>[*]</code>) and <code>0.4</code> (<code>[tag.vision]</code>) because <code>coding</code> is listed after <code>vision</code>.
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>ctx-size</code>
                    </td>
                    <td>
                      <code>32768</code>
                    </td>
                    <td>
                      <Badge tone="accent">3. Model [Qwen-27B]</Badge>
                    </td>
                    <td className="text-muted">
                      Overrides <code>8192</code> from <code>[*]</code> (would be overridden further if an active Profile or Request override sets <code>ctx-size</code>).
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>env.CUDA_VISIBLE_DEVICES</code>
                    </td>
                    <td>
                      <code>0,1</code>
                    </td>
                    <td>
                      <Badge tone="accent">3. Model [Qwen-27B]</Badge>
                    </td>
                    <td className="text-muted">Passed only to this model&apos;s spawned process environment.</td>
                  </tr>
                </tbody>
              </Table>
            </Section>

            <Section title="Special INI keys reference" description="Built-in file, metadata, environment, and flag keys understood by llbox.">
              <Table>
                <thead>
                  <tr>
                    <th>Key / Syntax</th>
                    <th>Purpose</th>
                    <th>Example</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td>
                      <code>model</code>
                    </td>
                    <td className="text-muted">Primary model weight file (relative to the models folder, or an <code>hf://</code> source).</td>
                    <td>
                      <code>model = Qwen3-27B-Q4_K_M.gguf</code>
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>mmproj</code>
                    </td>
                    <td className="text-muted">Companion vision projector file for image/multimodal inputs.</td>
                    <td>
                      <code>mmproj = mmproj-Qwen3-27B-F16.gguf</code>
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>model-draft</code> (or <code>md</code>)
                    </td>
                    <td className="text-muted">Smaller draft model file used for speculative decoding.</td>
                    <td>
                      <code>model-draft = Qwen3-0.6B-Q8_0.gguf</code>
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>hf://org/repo/file.gguf</code>
                    </td>
                    <td className="text-muted">Portable auto-download path; fetches missing weights from Hugging Face on demand.</td>
                    <td>
                      <code>model = hf://bartowski/Qwen_Qwen3-8B-GGUF/Qwen_Qwen3-8B-Q4_K_M.gguf</code>
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>llbox-tags</code>
                    </td>
                    <td className="text-muted">Comma-separated list of <code>[tag.*]</code> layers applied left-to-right.</td>
                    <td>
                      <code>llbox-tags = qwen, vision, coding</code>
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>env.&lt;VAR&gt;</code>
                    </td>
                    <td className="text-muted">Sets an environment variable for that model&apos;s runner process only.</td>
                    <td>
                      <code>env.CUDA_VISIBLE_DEVICES = 0,1</code>
                    </td>
                  </tr>
                  <tr>
                    <td>
                      <code>flag</code> / <code>flag = true</code>
                    </td>
                    <td className="text-muted">Boolean or key-only engine flag (write bare key with no <code>=</code>, or <code>= true</code>).</td>
                    <td>
                      <code>kv-unified</code> or <code>flash-attn = true</code>
                    </td>
                  </tr>
                </tbody>
              </Table>
            </Section>
          </>
        ),
      },
      {
        id: "routing",
        title: "Mesh routing prefixes & suffixes",
        summary: "Pin requests to a linked computer or optimize automatically for lowest cost (:cheap) or highest speed (:fast).",
        keywords: ["mesh", "routing", "prefix", "suffix", "cheap", "fast", "pin", "node"],
        render: () => (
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
                    <code>d:qwen3:8b</code>
                  </td>
                  <td className="text-muted">
                    Pins the request to the linked computer whose short prefix is <code>d</code> (no fallback if that machine is offline).
                  </td>
                </tr>
                <tr>
                  <td>
                    <code>s:qwen3:8b</code>
                  </td>
                  <td className="text-muted">
                    Pins the request to the linked computer with prefix <code>s</code> (standard colons like <code>qwen3:8b</code> work normally when the prefix doesn&apos;t match a node).
                  </td>
                </tr>
                <tr>
                  <td>
                    <code>m:qwen3:8b</code>
                  </td>
                  <td className="text-muted">
                    Pins the request to the linked computer with prefix <code>m</code>.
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
            <Callout tone="info" title="Prefixes, costs & speed routing">
              Assign short prefixes (1–8 characters using lowercase letters and digits, e.g. <code>d</code>, <code>s</code>, or <code>m</code>)
              on the <Link to="/network" className="text-accent hover:underline">Network</Link> page. The <code>:cheap</code> and{" "}
              <code>:fast</code> suffixes become active when <strong className="text-fg">Costs &amp; pricing</strong> is enabled in{" "}
              <Link to="/settings" className="text-accent hover:underline">Settings → Your features</Link> (using rates configured under{" "}
              <strong className="text-fg">Settings → Pricing</strong>).
            </Callout>
          </Section>
        ),
      },
    ],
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
    subdocs: [
      {
        id: "runners-vs-services",
        title: "Runners vs. services",
        summary: "Understand model backends vs. standalone AI web apps and how to install or update recipes from Catalog.",
        keywords: ["runners", "services", "catalog", "install", "update", "llama.cpp", "vllm", "open webui", "comfyui"],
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
          </>
        ),
      },
      {
        id: "lifecycle-and-configs",
        title: "Lifecycle, configs & custom params",
        summary: "Start/Stop/Free VRAM, lifecycle cleanup hooks, Configs tab, custom engine flags, embedded WebUIs, actions, and Logs.",
        keywords: ["lifecycle", "free vram", "cleanup", "configs", "custom parameters", "parameters tab", "embed", "actions", "sudo", "logs"],
        render: () => (
          <>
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
              title="In-process model switching (no restart)"
              badge="lifecycle.mode: shared"
              description="Keep a runner process alive and switch models in-process—either natively via the request's model field or via explicit load/unload actions."
            >
              <BulletList
                items={[
                  {
                    label: "Native shared servers (mode: shared)",
                    text: (
                      <>
                        For engines that load or route models natively from the incoming <code className="text-fg">model</code> field (such as{" "}
                        <strong className="text-fg">oMLX</strong> or <strong className="text-fg">Speaches</strong>), set{" "}
                        <code className="text-fg">lifecycle.mode: shared</code> (and optionally <code className="text-fg">multi_model: true</code>).
                        llbox launches the process once and routes every model on that install through the same running server with zero restarts.
                      </>
                    ),
                  },
                  {
                    label: "Explicit load / unload actions (lifecycle.load & unload)",
                    text: (
                      <>
                        For servers that swap models via an API or CLI command (such as <strong className="text-fg">TabbyAPI</strong>), define{" "}
                        <code className="text-fg">lifecycle.load</code> and <code className="text-fg">lifecycle.unload</code> using{" "}
                        <code className="text-fg">http</code> or <code className="text-fg">exec</code> actions. Templates can interpolate{" "}
                        <code className="text-fg">{"${{ port }}"}</code>, <code className="text-fg">{"${{ model.id }}"}</code>,{" "}
                        <code className="text-fg">{"${{ model.path }}"}</code>, and <code className="text-fg">{"${{ params.<key> }}"}</code>.
                      </>
                    ),
                  },
                ]}
              />
              <CodeBlock
                title="Shared server with explicit load/unload (recipe.yaml)"
                code={`lifecycle:\n  mode: shared\n  prefer: free\n  load:\n    http:\n      method: POST\n      url: http://127.0.0.1:\${{ port }}/v1/model/load\n      json:\n        model_name: "\${{ model.id }}"\n  unload:\n    http:\n      method: POST\n      url: http://127.0.0.1:\${{ port }}/v1/model/unload`}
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
                    text: (
                      <>
                        Customize which flags appear in Basic vs. Advanced view, adjust labels/groups, or click{" "}
                        <strong className="text-fg">Add custom parameter</strong> to register engine flags not in the default schema (with Flag key,
                        Label, Type, Group, Default, and Basic visibility). For example, add <code className="text-fg">cache-type-k</code> with{" "}
                        <code className="text-fg">Type = choice</code> and <code className="text-fg">Options = f16, q8_0, q4_0</code>, or add a
                        numeric flag like <code className="text-fg">gpu-memory-utilization</code> with <code className="text-fg">Type = float</code>{" "}
                        and edit its row to set <code className="text-fg">Min</code>, <code className="text-fg">Max</code>, and{" "}
                        <code className="text-fg">Step</code> bounds.
                      </>
                    ),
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
    ],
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
      "hf://",
      "gguf",
      "safetensors",
      "quant",
      "quantization",
      "q4_k_m",
      "mmproj",
      "shards",
      "upload",
      "pull",
      "token",
      "gated",
    ],
    subdocs: [
      {
        id: "model-formats",
        title: "GGUF, quants & safetensors",
        summary: "Zero-jargon definitions of GGUF, Q4_K_M/Q6_K/Q8_0 quants, safetensors, mmproj, and multi-part shards.",
        keywords: ["gguf", "quantization", "q4_k_m", "q6_k", "q8_0", "safetensors", "mmproj", "shards", "vision"],
        render: () => (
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
                {
                  term: "Multi-part shards (-00001-of-00003.gguf)",
                  meaning:
                    "Very large models are split into numbered parts. Keep every shard in the same folder and point llbox at the first shard (-00001-of-...).",
                },
              ]}
            />
          </Section>
        ),
      },
      {
        id: "downloading-and-managing",
        title: "Downloading, uploads & peer pulls",
        summary: "4-step Hugging Face tree download, portable hf:// references, local directory browser, uploads, peer pulls, and HF tokens.",
        keywords: ["download", "hugging face", "hf://", "upload", "pull from peer", "token", "gated", "directory"],
        render: () => (
          <>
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
              <CodeBlock title="Portable hf:// reference syntax" code={HF_PORTABLE_EXAMPLE} />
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
                        Models that require license approval (such as Llama or Gemma) need a read-only Hugging Face access token (
                        <code className="text-fg">hf_…</code>) saved under{" "}
                        <Link to="/files" className="text-accent hover:underline">Files → Download</Link> (<strong>Access token</strong>). Tokens are
                        stored encrypted locally on each node and are excluded from mesh backups.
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
];
