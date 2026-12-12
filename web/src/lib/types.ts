// Wire types for the llbox API. Pages may declare narrower local types for
// endpoints only they use; shared shapes live here.

export type Me = {
  kind: "account" | "key";
  account?: Account;
  key?: { id: string; name: string; owner: string };
  capabilities: string[];
  csrf?: string;
};

export type Account = {
  id: string;
  username: string;
  role: string;
  disabled: boolean;
  created_at: string;
  updated_at: string;
  last_login_at?: string;
};

export type Grants = {
  models: string[];
  protocols: string[];
  mounts: string[];
  nodes: string[];
  /** May apps ask for a particular computer ("d:model")? Absent means yes. */
  choose_computer?: boolean;
  capabilities: string[];
};

export type ApiKey = {
  id: string;
  name: string;
  owner_id: string;
  prefix: string;
  grants: Grants;
  allow_cidrs: string[];
  expires_at?: string;
  created_at: string;
  last_used_at?: string;
  last_used_ip?: string;
  revoked_at?: string;
};

export type SystemInfo = {
  node: string;
  version: string;
  started: string;
  uptime_seconds: number;
  os: string;
  arch: string;
  listen: { llbox: string; gateway: string };
  base_domain?: string;
};

export type GPU = { index: number; vendor: string; name: string; vram: number; unified: boolean; cuda_arch?: string; driver?: string };
export type Hardware = {
  os: string;
  arch: string;
  cpu: { model: string; cores: number; threads: number; flags: string[] };
  ram: number;
  gpus: GPU[];
  sdk: Record<string, unknown>;
  tools: Record<string, string>;
  disk_free: number;
  warnings?: string[];
};

export type GPUTelemetry = {
  index: number;
  vendor: string;
  name: string;
  util_percent?: number;
  vram_used_bytes: number;
  vram_total_bytes: number;
  temp_c?: number;
  power_w?: number;
};

export type ProcSample = {
  pid: number;
  name: string;
  percent?: number;
  bytes?: number;
  gpu_id?: number;
};

export type TelemetryGPUProc = ProcSample;

export type TelemetryCPU = {
  percent?: number;
  load_1?: number;
  max_core_percent?: number;
  cores: number;
};

export type TelemetryPoint = {
  sampled_at: string;
  cpu?: number;
  ram: number;
  gpus?: Record<number, number>;
};

export type Telemetry = {
  sampled_at: string;
  cpu: TelemetryCPU;
  memory: { used_bytes: number; total_bytes: number; percent: number };
  gpus: GPUTelemetry[];
  top_cpu: ProcSample[];
  top_memory: ProcSample[];
  top_gpu: ProcSample[];
  history?: TelemetryPoint[];
};

export type Task = {
  id: string;
  kind: string;
  title: string;
  target: string;
  status: "running" | "done" | "failed" | "canceled" | "interrupted";
  progress?: number;
  step?: string;
  error?: string;
  started: string;
  ended?: string;
};

export type Install = {
  id: string;
  recipe_id: string;
  recipe_version: string;
  recipe_source: "builtin" | "import" | "catalog" | "library";
  name: string;
  kind: "runner" | "service";
  inputs: Record<string, unknown>;
  status: "installing" | "ready" | "failed" | "updating" | string;
  error?: string;
  dir: string;
  task_id?: string;
  update_available?: boolean;
  latest_version?: string;
  /** "library": the newer recipe is an edit in the shared library. */
  update_from?: string;
  created_at: string;
  updated_at: string;
};

export type Instance = {
  id: string;
  install_id: string;
  kind: "runner" | "service";
  model?: { id: string; path?: string };
  port: number;
  pid: number;
  state: "starting" | "ready" | "stopping" | "stopped" | "failed";
  error?: string;
  /** Last output lines when it failed to start. */
  output?: string;
  started: string;
  ready?: string;
  freed?: boolean;
};

export type ModelFile = {
  path: string;
  role: "model" | "mmproj" | "draft" | "other";
  /** hf://org/repo/file — where it downloads from when missing. */
  source?: string;
};

export type Problem = { level: "error" | "warning" | "info"; setting?: string; file?: string; message: string };
export type ModelCheck = {
  problems: Problem[];
  files: (ModelFile & { present: boolean; size?: number })[];
  /** Files are missing that can be downloaded. */
  download: boolean;
};
export type Model = {
  id: string;
  install_id: string;
  name: string;
  family: string;
  files: ModelFile[];
  params: Record<string, string>;
  tags: string[];
  notes: string;
  created_at: string;
  updated_at: string;
  /** Listings only: files still have to be downloaded. */
  needs_download?: boolean;
  /** Last measured GPU VRAM footprint in bytes, when observed. */
  measured_vram_bytes?: number;
  /** Last measured system RAM (RSS) footprint in bytes, when observed. */
  measured_rss_bytes?: number;
  /** Context size active when memory was measured. */
  measured_ctx_size?: string;
};

export type Effective = { key: string; value: string; source: string; overridden?: string[] };

export type Param = {
  key: string;
  aliases?: string[];
  label: string;
  help?: string;
  type: "int" | "float" | "bool" | "string" | "path" | "choice";
  default?: unknown;
  min?: number;
  max?: number;
  step?: number;
  unit?: string;
  options?: { value: string; label?: string }[];
  basic?: boolean;
  group?: string;
  discovered?: boolean;
};
export type ParamCatalog = { engine: string; params: Param[] };

export type Eviction = { id: string; via: "free" | "stop"; reason: string };
export type Plan = {
  target: { id: string; install_id: string; model_id?: string; kind: string; claims: Record<string, number> | null };
  already_loaded: boolean;
  evict: Eviction[];
  fits: boolean;
  capacity: Record<string, number> | null;
  used_after: Record<string, number> | null;
  notes: string[];
  summary: string;
};

export type Loaded = {
  id: string;
  install_id: string;
  model_id?: string;
  kind: string;
  claims: Record<string, number> | null;
  freed: boolean;
  can_free: boolean;
  prefer: string;
  last_used: string;
  starting?: boolean;
};
export type SchedulerState = {
  capacity: Record<string, number>;
  used: Record<string, number>;
  reserve: Record<string, number>;
  loaded: Loaded[];
};

export type FileEntry = { name: string; path: string; dir: boolean; size: number; modified: string; refs?: string[] };

export type Stat = {
  target: string;
  requests: number;
  errors: number;
  tokens_in: number;
  tokens_out: number;
  latency_ms: number;
  ttft_ms?: number;
  prompt_per_sec?: number;
  gen_per_sec?: number;
  last: string;
};

export type Recipe = {
  id: string;
  name: string;
  version: string;
  kind: "runner" | "service";
  description: string;
  homepage?: string;
  /** "builtin", "library" (your shared recipes) or the name of the catalog it comes from. */
  source: string;
  catalog_url?: string;
  recipe_url?: string;
  sha256?: string;
  tags?: string[];
};

export type ActionInput = {
  name: string;
  type: string;
  label: string;
  help?: string;
  default?: unknown;
  min?: number;
  max?: number;
  step?: number;
  options: { value: string; label: string }[];
  required: boolean;
};

export type ActionDef = {
  name: string;
  label: string;
  help?: string;
  type: "button" | "toggle" | string;
  confirm?: string;
  output: string;
  hidden?: boolean;
  tone?: "ok" | "bad" | "warn" | "accent" | "neutral";
  inputs: ActionInput[];
  state?: boolean;
  state_error?: string;
};
