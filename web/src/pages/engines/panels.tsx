import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, ExternalLink, Maximize2, Minimize2, Play, Puzzle, Search, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, getTarget, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useHardware, useInstances, useModels, useScheduler, useTelemetry, isLive } from "@/lib/queries";
import type { Stat } from "@/lib/types";
import { cn, formatBytes, formatDuration, formatNumber } from "@/lib/utils";
import { PromptTester } from "@/components/prompt-tester";
import { LineChart } from "@/components/chart";
import { Badge } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Progress, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { ActionControl, InputFields, missingRequired, RunOutcome, useActions, useRunAction, type RunOut } from "./actions";
import { DataTable, findNumber, Markdown, ResultView, safeHref } from "./render";
import { instancePath, instanceTone, mountUrl, stripAnsi, useGateway, useRoutes } from "./shared";

export type PanelDef = { id: string; widget: string; title: string; size: "normal" | "wide" | "full"; config: Record<string, unknown> };

const widgetTitles: Record<string, string> = {
  tps: "Speed",
  "prompt-tester": "Try it out",
  models: "Models",
  logs: "Logs",
  gpu: "Memory",
  queue: "Queue",
  "action-panel": "Actions",
  link: "Link",
  embed: "Open",
  markdown: "Notes",
  form: "Tool",
  value: "Status",
  custom: "Custom widget",
};

export const panelTitle = (p: Pick<PanelDef, "widget" | "title">) => p.title || widgetTitles[p.widget] || p.widget;

/** Responsive column span for a panel size in a 2-column grid. */
export const sizeClass = (s: PanelDef["size"]) => (s === "normal" ? "" : "lg:col-span-2");

/**
 * A panel's content (no surrounding card), so any page can frame it. Use
 * PanelCard for the standard framed version.
 */
export function PanelView({ install, panel, instance }: { install: string; panel: PanelDef; instance?: string }) {
  const cfg = panel.config ?? {};
  switch (panel.widget) {
    case "tps":
      return <TpsWidget install={install} />;
    case "prompt-tester":
      return <TesterWidget install={install} />;
    case "models":
      return <ModelsWidget install={install} />;
    case "logs":
      return <LogsWidget install={install} instance={instance} compact />;
    case "gpu":
      return <GpuWidget />;
    case "action-panel":
      return <ActionPanelWidget install={install} instance={instance} names={strList(cfg.actions)} />;
    case "value":
      return <ValueWidget install={install} panel={panel} instance={instance} />;
    case "form":
      return <FormWidget install={install} instance={instance} action={str(cfg.action)} render={str(cfg.render) || "text"} />;
    case "markdown":
      return <Markdown text={str(cfg.text)} />;
    case "link":
      return <LinkWidget url={str(cfg.url)} />;
    case "embed":
      return <EmbedWidget install={install} instance={instance} url={str(cfg.url)} title={panelTitle(panel)} />;
    default:
      return (
        <div className="flex items-center gap-3 text-[13px] text-muted">
          <Puzzle className="size-5 shrink-0" />
          <span>
            {panel.widget === "custom" ? "Custom widgets arrive with recipe bundles." : `This panel type (${panel.widget}) isn't supported by this version.`}
          </span>
        </div>
      );
  }
}

/** A panel framed as a card with its title. */
export function PanelCard({ install, panel, instance, actions }: { install: string; panel: PanelDef; instance?: string; actions?: ReactNode }) {
  if (panel.widget === "embed") {
    return <EmbedPanelCard install={install} panel={panel} instance={instance} actions={actions} />;
  }
  return (
    <Card className="min-w-0">
      <CardHeader title={panelTitle(panel)} actions={actions} />
      <CardBody>
        <PanelView install={install} panel={panel} instance={instance} />
      </CardBody>
    </Card>
  );
}

const str = (v: unknown) => (typeof v === "string" ? v : "");
const strList = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);

/** "10s", "1m30s", "500ms" → milliseconds. */
export function parseInterval(v: unknown, fallback = 10_000): number {
  if (typeof v === "number") return v * 1000;
  if (typeof v !== "string") return fallback;
  let ms = 0;
  let any = false;
  for (const m of v.matchAll(/(\d+(?:\.\d+)?)(ms|s|m|h)/g)) {
    any = true;
    ms += Number(m[1]) * { ms: 1, s: 1000, m: 60_000, h: 3_600_000 }[m[2] as "ms" | "s" | "m" | "h"];
  }
  return any ? Math.max(2000, ms) : fallback;
}

// ---- samples kept in memory so charts survive tab switches ----

const memory = new Map<string, { t: number; v: number[] }[]>();

function useSamples(key: string, stamp: number, sample: number[] | null, max = 90) {
  const scopedKey = `${getTarget() || "local"}:${key}`;
  const [rows, setRows] = useState(() => memory.get(scopedKey) ?? []);
  useEffect(() => {
    setRows(memory.get(scopedKey) ?? []);
  }, [scopedKey]);
  useEffect(() => {
    if (!stamp || !sample) return;
    setRows((r) => {
      const t = Math.floor(stamp / 1000);
      if (r.length && r[r.length - 1].t === t) return r;
      const n = [...r, { t, v: sample }].slice(-max);
      memory.set(scopedKey, n);
      return n;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scopedKey, stamp]);
  return rows;
}

function Note({ children }: { children: ReactNode }) {
  return <p className="text-[13px] leading-relaxed text-muted">{children}</p>;
}

// ---- tps ----

function TpsWidget({ install }: { install: string }) {
  const canModels = useCan("models.read");
  const models = useModels(install, canModels).data ?? [];
  const m = useQuery({
    enabled: canModels,
    queryKey: ["metrics"],
    queryFn: async () => (await api.get<{ targets: Stat[] }>("/metrics")).targets,
    refetchInterval: 5000,
  });
  const ids = new Set(models.flatMap((x) => [x.id, x.name]));
  const mine = (m.data ?? []).filter((s) => ids.has(s.target) || s.target.startsWith(`${install}/`)).sort((a, b) => b.last.localeCompare(a.last));
  const top = mine[0];
  const rows = useSamples(`tps:${install}`, m.dataUpdatedAt, top ? [top.gen_per_sec ?? 0, top.prompt_per_sec ?? 0] : null);
  const x = useMemo(() => rows.map((r) => r.t), [rows]);
  const series = useMemo(
    () => [
      { label: "Generation tok/s", values: rows.map((r) => r.v[0]) },
      { label: "Prompt tok/s", values: rows.map((r) => r.v[1]) },
    ],
    [rows],
  );
  if (!canModels) return <Note>You don&apos;t have permission to view model speed metrics.</Note>;
  if (m.isPending) return <Skeleton className="h-24" />;
  if (!top) return <Note>No speed numbers yet. Send a prompt to one of this engine's models and they will show up here.</Note>;
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-end gap-x-6 gap-y-2">
        <div>
          <div className="text-3xl font-semibold tabular">{formatNumber(top.gen_per_sec, 1)}</div>
          <div className="text-xs text-muted">words per second it writes (tok/s)</div>
        </div>
        <div>
          <div className="text-lg font-semibold tabular">{formatNumber(top.prompt_per_sec, 0)}</div>
          <div className="text-xs text-muted">reading your prompt (tok/s)</div>
        </div>
        <div>
          <div className="text-lg font-semibold tabular">{top.ttft_ms ? formatDuration(top.ttft_ms) : "—"}</div>
          <div className="text-xs text-muted">wait for first word</div>
        </div>
      </div>
      <p className="truncate text-xs text-faint">
        {top.target} · {formatNumber(top.requests, 0)} requests
        {mine.length > 1 ? ` · ${mine.length - 1} more model${mine.length > 2 ? "s" : ""} tracked` : ""}
      </p>
      {rows.length > 2 ? <LineChart x={x} series={series} height={130} /> : null}
    </div>
  );
}

// ---- prompt tester ----

function TesterWidget({ install }: { install: string }) {
  const canModels = useCan("models.read");
  const canLoad = useCan("models.load");
  const models = useModels(install, canModels && canLoad);
  const instances = useInstances(canModels && canLoad);
  if (!canLoad) return <Note>You don&apos;t have permission to test prompts on this engine.</Note>;
  if (!canModels) return <Note>You don&apos;t have permission to view models on this engine.</Note>;
  if (models.isPending) return <Skeleton className="h-28" />;
  const ids = (models.data ?? []).map((m) => m.id);
  // Start on a model that is actually loaded, so "Send" works straight away.
  const loaded = (instances.data ?? []).find((x) => x.install_id === install && isLive(x) && x.model && ids.includes(x.model.id))?.model?.id;
  if (!ids.length)
    return (
      <Note>
        This engine has no models yet. <Link to="/models" className="text-accent underline underline-offset-2">Add a model</Link> to try it out.
      </Note>
    );
  return <PromptTester key={loaded ?? ""} models={ids} defaultModel={loaded} compact />;
}

// ---- models ----

function ModelsWidget({ install }: { install: string }) {
  const canModels = useCan("models.read");
  const canLoad = useCan("models.load");
  const models = useModels(install, canModels);
  const inst = useInstances(canModels);
  const sched = useScheduler(canModels);
  const qc = useQueryClient();
  const load = useMutation({
    mutationFn: (id: string) => api.post(`/models/${seg(id)}/start`),
    onSuccess: () => {
      toast.success("Loading the model…");
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const unload = useMutation({
    mutationFn: ({ id, how }: { id: string; how: "free" | "stop" }) => api.post(`/instances/${instancePath(id)}/${how}`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["instances"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  if (!canModels) return <Note>You don&apos;t have permission to view models on this engine.</Note>;
  if (models.isPending) return <Skeleton className="h-20" />;
  if (!models.data?.length)
    return (
      <Note>
        No models use this engine yet. <Link to="/models" className="text-accent underline underline-offset-2">Go to Models</Link> to add one.
      </Note>
    );
  return (
    <ul className="divide-y divide-line">
      {models.data.map((m) => {
        const x = (inst.data ?? []).find((i) => i.install_id === install && i.model?.id === m.id && isLive(i));
        const loaded = sched.data?.loaded.find((l) => l.id === x?.id);
        const st = x ? instanceTone(x) : null;
        return (
          <li key={m.id} className="flex items-center gap-3 py-2 first:pt-0 last:pb-0">
            <div className="min-w-0 flex-1">
              <Link to="/models/$id" params={{ id: m.id }} className="block truncate text-[13px] font-medium hover:text-accent">
                {m.name}
              </Link>
              <div className="text-xs text-muted">{st ? st.label : "Not loaded"}</div>
            </div>
            {canLoad ? (
              x ? (
                <Button
                  size="sm"
                  variant="outline"
                  loading={unload.isPending && unload.variables?.id === x.id}
                  onClick={() => unload.mutate({ id: x.id, how: loaded?.can_free && loaded.prefer === "free" ? "free" : "stop" })}
                >
                  Unload
                </Button>
              ) : (
                <Button size="sm" variant="outline" loading={load.isPending && load.variables === m.id} onClick={() => load.mutate(m.id)}>
                  Load
                </Button>
              )
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}

// ---- logs ----

export function LogsWidget({ install, instance, compact }: { install: string; instance?: string; compact?: boolean }) {
  const canModels = useCan("models.read");
  const inst = useInstances(canModels);
  const mine = (inst.data ?? []).filter((i) => i.install_id === install);
  const live = mine.filter(isLive);
  const target = instance ?? live[0]?.id ?? mine[0]?.id;
  if (!canModels) return <Note>You don&apos;t have permission to view running instances.</Note>;
  if (inst.isPending) return <Skeleton className="h-24" />;
  if (!target) return <Note>Nothing is running yet, so there are no logs. Start the engine or load a model to see what it says.</Note>;
  return <LogView instanceId={target} running={mine.some((i) => i.id === target && isLive(i))} compact={compact} />;
}

export function useInstanceLogs(instanceId: string, n: number, running: boolean, paused = false) {
  return useQuery({
    queryKey: ["instance-logs", instanceId, n],
    queryFn: async () => (await api.get<{ lines: string[] }>(`/instances/${instancePath(instanceId)}/logs`, { n })).lines,
    refetchInterval: running && !paused ? () => (window.getSelection()?.toString() ? false : 3000) : false,
  });
}

type LogLevel = "all" | "warn" | "error";

const LOG_LEVEL_OPTIONS: { value: LogLevel; label: string }[] = [
  { value: "all", label: "All" },
  { value: "warn", label: "Warn" },
  { value: "error", label: "Error" },
];

const LOG_COUNT_OPTIONS = [
  { value: "200", label: "200 lines" },
  { value: "500", label: "500 lines" },
  { value: "1000", label: "1000 lines" },
];

const WARN_LOG_RE = /\b(warn|warning)\b|\[(warn|warning|w)\]/i;
const ERROR_LOG_RE = /\b(error|err|fatal|panic|critical|exception|traceback)\b|\[(error|err|e)\]/i;

export function LogView({ instanceId, running, compact }: { instanceId: string; running: boolean; compact?: boolean }) {
  const [filter, setFilter] = useState("");
  const [level, setLevel] = useState<LogLevel>("all");
  const [lineCount, setLineCount] = useState("200");
  const [follow, setFollow] = useState(true);
  const [selecting, setSelecting] = useState(false);
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    const onSelect = () => setSelecting(Boolean(window.getSelection()?.toString()));
    document.addEventListener("selectionchange", onSelect);
    return () => document.removeEventListener("selectionchange", onSelect);
  }, []);
  const q = useInstanceLogs(instanceId, compact ? 60 : Number(lineCount), running, selecting);
  const box = useRef<HTMLDivElement>(null);
  const lines = useMemo(() => {
    const f = filter.trim().toLowerCase();
    return (q.data ?? []).map(stripAnsi).filter((l) => {
      if (level === "warn" && !WARN_LOG_RE.test(l)) return false;
      if (level === "error" && !ERROR_LOG_RE.test(l)) return false;
      return !f || l.toLowerCase().includes(f);
    });
  }, [q.data, filter, level]);
  useEffect(() => {
    const el = box.current;
    if (el && follow && !selecting) el.scrollTop = el.scrollHeight;
  }, [lines, follow, selecting]);
  const copyLogs = async () => {
    try {
      await navigator.clipboard.writeText(lines.join("\n"));
      setCopied(true);
      toast.success("Copied log lines");
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Couldn't copy to clipboard");
    }
  };
  const hasActiveFilter = Boolean(filter.trim()) || level !== "all";
  return (
    <div className="space-y-2">
      {compact ? null : (
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-40 flex-1">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
            <Input aria-label="Filter log lines" placeholder="Filter lines…" value={filter} onChange={(e) => setFilter(e.target.value)} className="pr-8 pl-8" />
            {filter ? (
              <button
                type="button"
                aria-label="Clear log filter"
                onClick={() => setFilter("")}
                className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
              >
                <X className="size-3.5" />
              </button>
            ) : null}
          </div>
          <SegmentedControl value={level} onChange={setLevel} options={LOG_LEVEL_OPTIONS} label="Filter by log level" />
          <Select aria-label="Log line count" value={lineCount} onChange={setLineCount} options={LOG_COUNT_OPTIONS} className="w-28" />
          <Button variant="outline" onClick={() => void copyLogs()} disabled={lines.length === 0}>
            {copied ? <Check /> : <Copy />}
            {copied ? "Copied" : "Copy"}
          </Button>
          <Button variant={follow ? "secondary" : "outline"} onClick={() => setFollow(!follow)} aria-pressed={follow}>
            Follow latest
          </Button>
          {running ? <Badge tone="ok">Running</Badge> : <Badge>Stopped</Badge>}
        </div>
      )}
      <div ref={box} className={cn("overflow-auto rounded-[3px] border border-line bg-raised p-3", compact ? "h-44" : "h-[min(60vh,32rem)]")}>
        {q.isPending ? (
          <Skeleton className="h-full" />
        ) : (
          <pre className="font-mono text-[12px] leading-relaxed whitespace-pre-wrap break-all">
            {lines.length ? lines.join("\n") : <span className="text-muted">{hasActiveFilter ? "No lines match." : "No output yet."}</span>}
          </pre>
        )}
      </div>
      {q.isError ? <p className="text-xs text-bad">{errorMessage(q.error)}</p> : null}
    </div>
  );
}

// ---- gpu / memory ----

function GpuWidget() {
  const canSystem = useCan("system.read");
  const canModels = useCan("models.read");
  const hw = useHardware(canSystem);
  const tel = useTelemetry(canSystem, 3_000);
  const sched = useScheduler(canModels);
  const waitingTel = canSystem && tel.isPending;
  const waitingSched = canModels && sched.isPending;
  if ((waitingTel && (waitingSched || !canModels)) || (waitingSched && !canSystem)) return <Skeleton className="h-20" />;
  const gpus = tel.data?.gpus ?? [];
  const mem = tel.data?.memory;
  if (gpus.length > 0 || (mem && mem.total_bytes > 0)) {
    return (
      <div className="space-y-3">
        {gpus.map((g) => {
          const frac = g.vram_total_bytes ? g.vram_used_bytes / g.vram_total_bytes : 0;
          return (
            <div key={g.index} className="space-y-1">
              <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 text-[13px]">
                <span className="min-w-0 truncate font-medium">{g.name}</span>
                <span className="shrink-0 text-xs text-muted tabular">
                  {formatBytes(g.vram_used_bytes)} / {formatBytes(g.vram_total_bytes)}
                  {g.util_percent != null ? ` · ${Math.round(g.util_percent)}%` : ""}
                  {g.temp_c != null ? ` · ${Math.round(g.temp_c)}°C` : ""}
                </span>
              </div>
              <Progress value={frac} tone={frac > 0.9 ? "bad" : frac > 0.75 ? "warn" : "accent"} />
            </div>
          );
        })}
        {mem && mem.total_bytes > 0 ? (
          <div className="space-y-1">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 text-[13px]">
              <span className="min-w-0 truncate font-medium">System memory</span>
              <span className="shrink-0 text-xs text-muted tabular">
                {formatBytes(mem.used_bytes)} / {formatBytes(mem.total_bytes)} ({Math.round(mem.percent)}%)
              </span>
            </div>
            <Progress value={mem.percent / 100} tone={mem.percent > 90 ? "bad" : mem.percent > 75 ? "warn" : "accent"} />
          </div>
        ) : null}
      </div>
    );
  }
  const s = sched.data;
  if (!s) return <Note>Memory use isn't available.</Note>;
  const keys = Object.keys(s.capacity).sort();
  return (
    <div className="space-y-3">
      {keys.map((k) => {
        const cap = s.capacity[k];
        const used = (s.used[k] ?? 0) + (s.reserve[k] ?? 0);
        const frac = cap ? used / cap : 0;
        const gm = /^gpu(\d+)$/.exec(k);
        const name = gm ? (hw.data?.gpus.find((g) => g.index === Number(gm[1]))?.name ?? `GPU ${gm[1]}`) : k === "ram" ? "System memory" : k;
        return (
          <div key={k} className="space-y-1">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 text-[13px]">
              <span className="min-w-0 truncate">{name}</span>
              <span className="shrink-0 text-xs text-muted tabular">
                {formatBytes(used)} of {formatBytes(cap)}
              </span>
            </div>
            <Progress value={frac} tone={frac > 0.9 ? "bad" : frac > 0.75 ? "warn" : "accent"} />
          </div>
        );
      })}
    </div>
  );
}

// ---- actions ----

function ActionPanelWidget({ install, instance, names }: { install: string; instance?: string; names: string[] }) {
  const canRun = useCan("actions.run");
  const q = useActions(install, instance, true);
  if (q.isPending) return <Skeleton className="h-10" />;
  if (q.isError) return <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const list = names.map((n) => q.data?.find((a) => a.name === n)).filter((a) => !!a);
  if (!list.length) return <Note>These actions aren't available right now.</Note>;
  if (!canRun) return <Note>You don't have permission to run actions on this engine.</Note>;
  return (
    <div className="flex flex-wrap gap-2">
      {list.map((a) => (
        <div key={a.name} className={a.type === "toggle" ? "w-full" : ""}>
          <ActionControl install={install} instance={instance} action={a} />
        </div>
      ))}
    </div>
  );
}

// ---- value ----

type ValueOut = { value?: unknown; error?: string; at?: string };

function ValueWidget({ install, panel, instance }: { install: string; panel: PanelDef; instance?: string }) {
  const cfg = panel.config ?? {};
  const render = str(cfg.render) || "stat";
  const unit = str(cfg.unit);
  const min = typeof cfg.min === "number" ? cfg.min : 0;
  const max = typeof cfg.max === "number" ? cfg.max : 100;
  const canModels = useCan("models.read");
  const inst = useInstances(canModels);
  const hasLive = inst.data?.some((x) => (instance ? x.id === instance : x.install_id === install) && isLive(x));
  const q = useQuery({
    queryKey: ["panel-value", install, panel.id, instance ?? "", Boolean(hasLive)],
    queryFn: () => api.post<ValueOut>(`/installs/${seg(install)}/panels/${seg(panel.id)}/value`, undefined, { instance }),
    refetchInterval: parseInterval(cfg.interval),
    retry: false,
  });
  const v = q.data?.value;
  const n = typeof v === "number" ? v : findNumber(v);
  const rows = useSamples(`value:${install}:${panel.id}`, render === "sparkline" || render === "chart" ? q.dataUpdatedAt : 0, n != null ? [n] : null);
  const x = useMemo(() => rows.map((r) => r.t), [rows]);
  const series = useMemo(() => [{ label: panelTitle(panel), values: rows.map((r) => r.v[0]) }], [rows, panel]);
  if (q.isPending) return <Skeleton className="h-12" />;
  const err = q.data?.error ?? (q.isError ? errorMessage(q.error) : "");
  const stopped = (inst.data !== undefined && !hasLive) || /start it first|not running/i.test(err);
  if (err) {
    if (stopped) {
      return (
        <div className="space-y-1">
          <div className="text-3xl font-semibold text-muted tabular">—</div>
          <Note>Start engine to read live stats</Note>
        </div>
      );
    }
    return <p className="text-[13px] break-words text-bad">Couldn't read this value: {err}</p>;
  }
  if (v === undefined || v === null) return <Note>No value yet.</Note>;
  const shown = typeof v === "number" ? formatNumber(v, 2) : typeof v === "object" ? "" : String(v);
  const big = (
    <div className="flex items-baseline gap-1.5">
      <span className="text-3xl font-semibold tabular break-all">{shown}</span>
      {unit ? <span className="text-sm text-muted">{unit}</span> : null}
    </div>
  );
  switch (render) {
    case "gauge": {
      const frac = n != null && max > min ? (n - min) / (max - min) : 0;
      return (
        <div className="space-y-2">
          {big}
          <Progress value={frac} tone={frac > 0.9 ? "bad" : frac > 0.75 ? "warn" : "accent"} />
          <div className="flex justify-between text-xs text-faint tabular">
            <span>{formatNumber(min)}</span>
            <span>{formatNumber(max)}</span>
          </div>
        </div>
      );
    }
    case "badge": {
      const s = String(v);
      const good = /^(ok|ready|running|healthy|true|up|on|idle)$/i.test(s);
      const bad = /^(error|failed|down|false|off|unhealthy)$/i.test(s);
      return <Badge tone={good ? "ok" : bad ? "bad" : "accent"} className="h-6 px-2 text-[13px]">{s}</Badge>;
    }
    case "table":
      return <DataTable data={v} />;
    case "sparkline":
    case "chart":
      return (
        <div className="space-y-2">
          {big}
          {rows.length > 2 ? <LineChart x={x} series={series} height={render === "sparkline" ? 70 : 150} /> : <Note>Collecting samples…</Note>}
        </div>
      );
    default:
      return typeof v === "object" ? <DataTable data={v} /> : big;
  }
}

// ---- form ----

function FormWidget({ install, instance, action, render }: { install: string; instance?: string; action: string; render: string }) {
  const canRun = useCan("actions.run");
  const acts = useActions(install, instance);
  const run = useRunAction(install, instance);
  const a = acts.data?.find((x) => x.name === action);
  const [values, setValues] = useState<Record<string, unknown>>({});
  const [out, setOut] = useState<RunOut | null>(null);
  const seeded = useRef<string>("");
  useEffect(() => {
    if (!a || seeded.current === a.name) return;
    seeded.current = a.name;
    const init: Record<string, unknown> = {};
    for (const inp of a.inputs) {
      if (inp.default !== undefined) init[inp.name] = inp.default;
      else if (inp.type === "bool") init[inp.name] = false;
    }
    setValues(init);
  }, [a]);
  if (acts.isPending) return <Skeleton className="h-24" />;
  if (!a) return <Note>This tool's action ("{action}") isn't available.</Note>;
  if (!canRun) return <Note>You don't have permission to run actions on this engine.</Note>;
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        run.mutate(
          { name: a.name, inputs: a.inputs.length ? values : undefined },
          { onSuccess: setOut, onError: (err) => toast.error(errorMessage(err)) },
        );
      }}
    >
      {a.help ? <Note>{a.help}</Note> : null}
      {a.inputs.length ? <InputFields inputs={a.inputs} values={values} onChange={(k, v) => setValues((s) => ({ ...s, [k]: v }))} idPrefix={`form-${a.name}`} /> : null}
      <Button type="submit" variant="primary" size="sm" loading={run.isPending} disabled={missingRequired(a.inputs, values)}>
        <Play /> {a.label}
      </Button>
      {out ? (
        out.result && !out.error ? (
          <div className="animate-in">
            <ResultView result={out.result} render={render} />
          </div>
        ) : (
          <RunOutcome out={out} />
        )
      ) : null}
    </form>
  );
}

// ---- link / embed ----

const EmbedCardContext = createContext<{ expanded: boolean; inCard: boolean } | null>(null);

function useEmbedTarget(install: string, instance?: string, fallbackUrl?: string) {
  const canModels = useCan("models.read");
  const inst = useInstances(canModels);
  const routes = useRoutes(canModels);
  const gw = useGateway();
  const hasLive = inst.data?.some((x) => (instance ? x.id === instance : x.install_id === install) && isLive(x)) ?? false;
  const serviceMountUrl =
    (routes.data?.mounts ?? [])
      .filter((m) => m.install === install)
      .map((m) => mountUrl(m, gw))
      .find(Boolean) ?? null;
  const href = serviceMountUrl ?? (fallbackUrl ? safeHref(fallbackUrl) : null);
  return {
    instPending: canModels && inst.isPending,
    routesPending: canModels && routes.isPending,
    hasLive,
    href,
  };
}

function EmbedHeaderActions({ href, expanded, onToggle }: { href: string; expanded: boolean; onToggle: () => void }) {
  return (
    <>
      <Button
        size="icon-sm"
        variant="ghost"
        aria-label={expanded ? "Minimize" : "Maximize"}
        title={expanded ? "Minimize" : "Maximize"}
        onClick={onToggle}
      >
        {expanded ? <Minimize2 /> : <Maximize2 />}
      </Button>
      <a
        href={href}
        target="_blank"
        rel="noopener noreferrer"
        aria-label="Open in new tab"
        title="Open in new tab"
        className={buttonClass("ghost", "icon-sm")}
      >
        <ExternalLink />
      </a>
    </>
  );
}

function EmbedPanelCard({ install, panel, instance, actions }: { install: string; panel: PanelDef; instance?: string; actions?: ReactNode }) {
  const [expanded, setExpanded] = useState(false);
  const { hasLive, href } = useEmbedTarget(install, instance, str(panel.config?.url));
  const headerActions =
    actions || (hasLive && href) ? (
      <>
        {actions}
        {hasLive && href ? <EmbedHeaderActions href={href} expanded={expanded} onToggle={() => setExpanded((e) => !e)} /> : null}
      </>
    ) : undefined;

  return (
    <Card className="min-w-0">
      <CardHeader title={panelTitle(panel)} actions={headerActions} />
      <CardBody>
        <EmbedCardContext.Provider value={{ expanded, inCard: true }}>
          <PanelView install={install} panel={panel} instance={instance} />
        </EmbedCardContext.Provider>
      </CardBody>
    </Card>
  );
}

function EmbedWidget({ install, instance, url, title }: { install: string; instance?: string; url: string; title: string }) {
  const cardCtx = useContext(EmbedCardContext);
  const [localExpanded, setLocalExpanded] = useState(false);
  const expanded = cardCtx?.inCard ? cardCtx.expanded : localExpanded;
  const { instPending, routesPending, hasLive, href } = useEmbedTarget(install, instance, url);

  if (instPending) return <Skeleton className="h-48" />;
  if (!hasLive) {
    return (
      <div className="flex h-40 items-center justify-center rounded-[3px] border border-dashed border-line bg-raised/50 px-4 text-center">
        <p className="text-[13px] text-muted">Start this service to load its embedded UI.</p>
      </div>
    );
  }
  if (!href) {
    if (routesPending) return <Skeleton className="h-48" />;
    return <Note>This service doesn&apos;t have an embedded web URL right now.</Note>;
  }

  return (
    <div className="space-y-2">
      {!cardCtx?.inCard ? (
        <div className="flex items-center justify-end gap-1">
          <EmbedHeaderActions href={href} expanded={expanded} onToggle={() => setLocalExpanded((e) => !e)} />
        </div>
      ) : null}
      <iframe
        src={href}
        title={title || "Embedded UI"}
        className={cn(
          "w-full rounded-[3px] border border-line bg-surface transition-[height] duration-200",
          expanded ? "h-[80vh]" : "h-[65vh] sm:h-[520px]",
        )}
        allow="clipboard-read; clipboard-write"
      />
    </div>
  );
}

function LinkWidget({ url }: { url: string }) {
  const href = safeHref(url);
  if (!href) return <Note>This link isn't a web address llbox can open.</Note>;
  return (
    <div className="space-y-2">
      <Note>{url}</Note>
      <a href={href} target="_blank" rel="noopener noreferrer" className={buttonClass("outline", "sm")}>
        <ExternalLink /> Open
      </a>
    </div>
  );
}

