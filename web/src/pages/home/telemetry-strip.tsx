import { useEffect, useState } from "react";
import { ChevronDown, ChevronUp, Flame, Zap } from "lucide-react";
import { getTarget } from "@/lib/api";
import type { Hardware, ProcSample, Telemetry } from "@/lib/types";
import { cn, formatBytes } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Progress } from "@/components/ui/misc";

const MAX_POINTS = 60; // ~3 minutes at 3s sampling
const historyStore = new Map<string, number[]>();

function pushSeries(key: string, value: number | null): number[] {
  const prev = historyStore.get(key) ?? [];
  if (value === null || Number.isNaN(value)) return prev;
  const clamped = Math.max(0, Math.min(100, value));
  const next = [...prev, clamped].slice(-MAX_POINTS);
  historyStore.set(key, next);
  return next;
}

const toneFor = (frac: number) => (frac >= 0.92 ? "bad" : frac >= 0.75 ? "warn" : "accent");

/** Crisp 1.5px vector sparkline with subtle area wash for telemetry tiles. */
function Sparkline({ points, tone = "accent" }: { points: number[]; tone?: "accent" | "warn" | "bad" }) {
  if (points.length < 2) return null;
  const w = 120;
  const h = 22;
  const step = w / Math.max(1, MAX_POINTS - 1);
  const startX = w - (points.length - 1) * step;
  const coords = points.map((v, i) => {
    const x = startX + i * step;
    const y = h - 2 - (v / 100) * (h - 4);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  const line = coords.join(" ");
  const area = `${startX.toFixed(1)},${h} ${line} ${w.toFixed(1)},${h}`;
  const strokeClass = tone === "bad" ? "text-bad" : tone === "warn" ? "text-warn" : "text-accent";
  return (
    <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" aria-hidden="true" className={cn("h-5 w-full overflow-visible", strokeClass)}>
      <polygon points={area} fill="currentColor" fillOpacity="0.1" />
      <polyline points={line} fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

/**
 * Live hardware telemetry console strip: real-time GPU VRAM/compute/temp/power,
 * CPU usage & load average, system RAM, rolling sparklines, and expandable top processes.
 */
export function TelemetryStrip({ tel, hw }: { tel: Telemetry; hw?: Hardware }) {
  const [showProcs, setShowProcs] = useState(false);
  const [, bump] = useState(0);
  const nodeKey = getTarget() || "local";

  useEffect(() => {
    for (const g of tel.gpus) {
      const vramPct = g.vram_total_bytes > 0 ? (g.vram_used_bytes / g.vram_total_bytes) * 100 : 0;
      pushSeries(`${nodeKey}:gpu:${g.index}`, g.util_percent ?? vramPct);
    }
    if (tel.cpu.percent != null) {
      pushSeries(`${nodeKey}:cpu`, tel.cpu.percent);
    } else if (tel.cpu.load_1 != null && tel.cpu.cores > 0) {
      pushSeries(`${nodeKey}:cpu`, Math.min(100, (tel.cpu.load_1 / tel.cpu.cores) * 100));
    }
    if (tel.memory.total_bytes > 0) {
      pushSeries(`${nodeKey}:ram`, tel.memory.percent);
    }
    bump((n) => n + 1);
  }, [tel.sampled_at, nodeKey, tel.gpus, tel.cpu.percent, tel.cpu.load_1, tel.cpu.cores, tel.memory.total_bytes, tel.memory.percent]);

  const hasProcs = tel.top_gpu.length > 0 || tel.top_cpu.length > 0 || tel.top_memory.length > 0;
  const memFrac = tel.memory.total_bytes > 0 ? tel.memory.used_bytes / tel.memory.total_bytes : 0;
  const cpuPct = tel.cpu.percent;
  const cpuFrac = cpuPct != null ? cpuPct / 100 : tel.cpu.load_1 != null && tel.cpu.cores > 0 ? Math.min(1, tel.cpu.load_1 / tel.cpu.cores) : 0;

  const cellPad =
    tel.gpus.length >= 2
      ? "py-3 first:pt-0 last:pb-0 md:py-0 md:px-5 md:first:pl-0 md:last:pr-0"
      : "py-3 first:pt-0 last:pb-0 sm:py-0 sm:px-5 sm:first:pl-0 sm:last:pr-0";

  return (
    <section aria-label="Live machine telemetry" className="border-y border-line py-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2.5 text-[12.5px] font-medium text-muted">
          <span className="text-fg">Telemetry</span>
          {tel.cpu.load_1 != null ? (
            <span className="hidden font-mono text-[11.5px] text-muted tabular sm:inline">
              load {tel.cpu.load_1.toFixed(2)}
            </span>
          ) : null}
        </div>
        <div className="flex items-center gap-3">
          {hw?.disk_free ? (
            <span className="font-mono text-[11.5px] text-muted tabular">{formatBytes(hw.disk_free)} disk free</span>
          ) : null}
          {hasProcs ? (
            <button
              type="button"
              onClick={() => setShowProcs((v) => !v)}
              aria-expanded={showProcs}
              className="inline-flex items-center gap-1 rounded-[3px] px-1.5 py-0.5 text-[12px] font-medium text-muted transition-colors hover:bg-raised hover:text-fg"
            >
              Top processes
              {showProcs ? <ChevronUp className="size-3.5" /> : <ChevronDown className="size-3.5" />}
            </button>
          ) : null}
        </div>
      </div>

      <div
        className={cn(
          "grid divide-y divide-line",
          tel.gpus.length >= 2
            ? "md:grid-cols-4 md:divide-x md:divide-y-0"
            : tel.gpus.length === 1
              ? "sm:grid-cols-3 sm:divide-x sm:divide-y-0"
              : "sm:grid-cols-2 sm:divide-x sm:divide-y-0",
        )}
      >
        {tel.gpus.map((g) => {
          const vramFrac = g.vram_total_bytes > 0 ? g.vram_used_bytes / g.vram_total_bytes : 0;
          const pts = historyStore.get(`${nodeKey}:gpu:${g.index}`) ?? [];
          const tone = toneFor(vramFrac);
          return (
            <div key={g.index} className={cn("space-y-2", cellPad)}>
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="truncate text-[13px] font-semibold" title={g.name}>
                    {g.name}
                  </div>
                  <div className="mt-0.5 text-[11.5px] text-muted tabular">
                    VRAM {formatBytes(g.vram_used_bytes)} / {formatBytes(g.vram_total_bytes)}
                  </div>
                </div>
                <div className="shrink-0 text-right">
                  <div className="font-mono text-[18px] leading-none font-semibold tabular">
                    {g.util_percent != null ? `${Math.round(g.util_percent)}%` : `${Math.round(vramFrac * 100)}%`}
                  </div>
                  <div className="mt-1 text-[11px] text-faint">
                    {g.util_percent != null ? "GPU load" : "VRAM"}
                  </div>
                </div>
              </div>
              <Progress value={vramFrac} tone={tone} label={`${g.name} VRAM`} className="h-2" />
              <Sparkline points={pts} tone={tone} />
              {g.temp_c != null || g.power_w != null ? (
                <div className="flex items-center gap-3 font-mono text-[11.5px] text-muted tabular">
                  {g.temp_c != null ? (
                    <span className="inline-flex items-center gap-1">
                      <Flame className="size-3 text-faint" />
                      {Math.round(g.temp_c)}°C
                    </span>
                  ) : null}
                  {g.power_w != null ? (
                    <span className="inline-flex items-center gap-1">
                      <Zap className="size-3 text-faint" />
                      {Math.round(g.power_w)}W
                    </span>
                  ) : null}
                </div>
              ) : null}
            </div>
          );
        })}

        {/* CPU */}
        <div className={cn("space-y-2", cellPad)}>
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="truncate text-[13px] font-semibold">Processor</div>
              <div className="mt-0.5 truncate text-[11.5px] text-muted">
                {hw?.cpu.model ? hw.cpu.model : `${tel.cpu.cores} logical cores`}
              </div>
            </div>
            <div className="shrink-0 text-right">
              <div className="font-mono text-[18px] leading-none font-semibold tabular">
                {cpuPct != null ? `${Math.round(cpuPct)}%` : tel.cpu.load_1 != null ? tel.cpu.load_1.toFixed(2) : "—"}
              </div>
              <div className="mt-1 text-[11px] text-faint">{cpuPct != null ? "CPU load" : "1m load"}</div>
            </div>
          </div>
          <Progress value={cpuFrac} tone={toneFor(cpuFrac)} label="CPU utilization" className="h-2" />
          <Sparkline points={historyStore.get(`${nodeKey}:cpu`) ?? []} tone={toneFor(cpuFrac)} />
          <div className="flex items-center justify-between gap-2 font-mono text-[11.5px] text-muted tabular">
            <span>{hw?.cpu.threads ?? tel.cpu.cores} threads</span>
            <span className="flex items-center gap-2">
              {tel.cpu.max_core_percent != null ? (
                <span className="text-faint" title="Peak single-core CPU usage">
                  peak {Math.round(tel.cpu.max_core_percent)}%
                </span>
              ) : null}
              {tel.cpu.load_1 != null ? <span>1m avg {tel.cpu.load_1.toFixed(2)}</span> : null}
            </span>
          </div>
        </div>

        {/* System RAM */}
        <div className={cn("space-y-2", cellPad)}>
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="text-[13px] font-semibold">System memory</div>
              <div className="mt-0.5 text-[11.5px] text-muted tabular">
                {tel.memory.total_bytes > 0
                  ? `${formatBytes(tel.memory.used_bytes)} / ${formatBytes(tel.memory.total_bytes)}`
                  : hw?.ram
                    ? formatBytes(hw.ram)
                    : "Unavailable"}
              </div>
            </div>
            <div className="shrink-0 text-right">
              <div className="font-mono text-[18px] leading-none font-semibold tabular">
                {tel.memory.total_bytes > 0 ? `${Math.round(tel.memory.percent)}%` : "—"}
              </div>
              <div className="mt-1 text-[11px] text-faint">RAM used</div>
            </div>
          </div>
          <Progress value={memFrac} tone={toneFor(memFrac)} label="System memory" className="h-2" />
          <Sparkline points={historyStore.get(`${nodeKey}:ram`) ?? []} tone={toneFor(memFrac)} />
          {tel.memory.total_bytes > 0 ? (
            <div className="font-mono text-[11.5px] text-muted tabular">
              {formatBytes(Math.max(0, tel.memory.total_bytes - tel.memory.used_bytes))} available
            </div>
          ) : null}
        </div>
      </div>

      {showProcs && hasProcs ? (
        <div className="mt-4 grid divide-y divide-line border-t border-line pt-4 md:grid-cols-3 md:divide-x md:divide-y-0">
          <ProcList title="GPU memory" items={tel.top_gpu} format={(p) => formatBytes(p.bytes ?? 0)} empty="No active GPU compute processes." />
          <ProcList title="Processor" items={tel.top_cpu} format={(p) => `${(p.percent ?? 0).toFixed(1)}%`} empty="No active CPU processes." />
          <ProcList title="Memory" items={tel.top_memory} format={(p) => formatBytes(p.bytes ?? 0)} empty="No memory readings." />
        </div>
      ) : null}
    </section>
  );
}

function ProcList({ title, items, format, empty }: { title: string; items: ProcSample[]; format: (p: ProcSample) => string; empty: string }) {
  return (
    <div className="space-y-1.5 py-3 first:pt-0 last:pb-0 md:py-0 md:px-5 md:first:pl-0 md:last:pr-0">
      <div className="text-[12px] font-medium text-muted">{title}</div>
      {items.length === 0 ? (
        <p className="text-xs text-faint">{empty}</p>
      ) : (
        <ul className="space-y-1">
          {items.slice(0, 4).map((p) => (
            <li key={`${title}-${p.pid}-${p.gpu_id ?? ""}`} className="flex items-center justify-between gap-2 text-[12.5px]">
              <span className="flex min-w-0 items-center gap-1.5 font-mono text-fg">
                <span className="truncate">
                  {p.name} <span className="text-faint">#{p.pid}</span>
                </span>
                {typeof p.gpu_id === "number" && p.gpu_id >= 0 ? (
                  <Badge className="h-4 shrink-0 px-1 font-mono text-[10.5px]">GPU {p.gpu_id}</Badge>
                ) : null}
              </span>
              <span className="shrink-0 font-mono text-xs text-muted tabular">{format(p)}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
