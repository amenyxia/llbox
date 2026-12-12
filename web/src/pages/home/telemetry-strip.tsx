import { useEffect, useState, type MouseEvent } from "react";
import { ChevronDown, ChevronUp, Flame, Zap } from "lucide-react";
import { getTarget } from "@/lib/api";
import type { GPUTelemetry, Hardware, Instance, Loaded, ProcSample, Telemetry, TelemetryPoint } from "@/lib/types";
import { cn, formatBytes } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";

const MAX_POINTS = 300; // ~15 minutes at 3s sampling
const SAMPLE_INTERVAL_S = 3;
const historyStore = new Map<string, number[]>();

const SEG_CLASSES = ["bg-seg-1", "bg-seg-2", "bg-seg-3", "bg-seg-4", "bg-seg-5"] as const;

function clampPct(value: number): number {
  return Math.max(0, Math.min(100, value));
}

function pushSeries(key: string, value: number | null): number[] {
  const prev = historyStore.get(key) ?? [];
  if (value === null || Number.isNaN(value)) return prev;
  const next = [...prev, clampPct(value)].slice(-MAX_POINTS);
  historyStore.set(key, next);
  return next;
}

function extractSeries(history: TelemetryPoint[], pick: (pt: TelemetryPoint) => number | undefined): number[] {
  const out: number[] = [];
  for (const pt of history) {
    const v = pick(pt);
    if (typeof v === "number" && !Number.isNaN(v)) {
      out.push(clampPct(v));
    }
  }
  return out.slice(-MAX_POINTS);
}

function vramBarColor(frac: number): string {
  if (frac >= 0.92) return "bg-bad";
  if (frac >= 0.8) return "bg-warn";
  return "bg-metric-vram";
}

function sampleAgoLabel(pointsLength: number, index: number): string {
  const agoSec = Math.max(0, (pointsLength - 1 - index) * SAMPLE_INTERVAL_S);
  if (agoSec === 0) return "now";
  if (agoSec < 60) return `-${agoSec}s`;
  const m = Math.floor(agoSec / 60);
  const s = agoSec % 60;
  return s === 0 ? `-${m}m` : `-${m}m ${s}s`;
}

type VramSegment = {
  id: string;
  label: string;
  bytes: number;
  colorClass: string;
};

function computeGpuSegments(
  gpu: GPUTelemetry,
  gpuCount: number,
  loaded: Loaded[] | undefined,
  instances: Instance[] | undefined,
  topGpu: ProcSample[],
): { segments: VramSegment[]; otherBytes: number } {
  if (!loaded || loaded.length === 0 || gpu.vram_total_bytes <= 0) {
    return { segments: [], otherBytes: 0 };
  }

  const gpuKey = `gpu${gpu.index}`;
  const raw: { id: string; label: string; bytes: number }[] = [];

  for (const item of loaded) {
    if (item.freed) continue;

    // Prefer live per-process GPU memory when available via top_gpu + instance PID.
    const inst = instances?.find(
      (x) => x.id === item.id || (x.install_id === item.install_id && x.model?.id === item.model_id),
    );
    const proc = inst
      ? topGpu.find(
          (p) =>
            p.pid === inst.pid &&
            (p.gpu_id === gpu.index || (gpuCount === 1 && (p.gpu_id == null || p.gpu_id < 0))),
        )
      : undefined;

    const bytes =
      proc?.bytes && proc.bytes > 0
        ? proc.bytes
        : (item.claims?.[gpuKey] ?? (gpuCount === 1 ? item.claims?.vram : undefined) ?? 0);

    if (bytes > 0) {
      raw.push({
        id: item.id,
        label: item.model_id || item.install_id,
        bytes,
      });
    }
  }

  if (raw.length === 0) return { segments: [], otherBytes: 0 };

  raw.sort((a, b) => b.bytes - a.bytes);
  const segments: VramSegment[] = raw.map((r, i) => ({
    ...r,
    colorClass: SEG_CLASSES[i % SEG_CLASSES.length],
  }));

  const modelsBytes = segments.reduce((sum, s) => sum + s.bytes, 0);
  const otherBytes = Math.max(0, gpu.vram_used_bytes - modelsBytes);

  return { segments, otherBytes };
}

/** Crisp horizontal metric bar (`h-2`, `rounded-[2px]`). */
function MetricBar({ value, barClass, label }: { value: number; barClass: string; label: string }) {
  const clamped = Math.max(0, Math.min(1, value));
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(clamped * 100)}
      className="h-2 w-full overflow-hidden rounded-[2px] bg-raised"
    >
      <div
        className={cn("h-full rounded-[2px] transition-[width] duration-300", barClass)}
        style={{ width: `${clamped * 100}%` }}
      />
    </div>
  );
}

/** Expressive tabular readout in the top-right corner of each telemetry tile. */
function TileReadout({
  value,
  unit,
  label,
}: {
  value: string;
  unit?: string;
  label: string;
}) {
  return (
    <div className="shrink-0 text-right">
      <div className="text-[24px] leading-none font-medium tracking-tight text-fg tabular">
        {value}
        {unit ? <span className="ml-0.5 text-[13px] font-normal text-muted">{unit}</span> : null}
      </div>
      <div className="mt-1.5 text-[11px] font-medium tracking-[0.06em] text-muted uppercase tabular">{label}</div>
    </div>
  );
}

/** Interactive 36px SVG sparkline with 50% dashed reference line and hover crosshair. */
function Sparkline({
  points,
  colorClass,
  hoverIdx,
  onHoverChange,
}: {
  points: number[];
  colorClass: string;
  hoverIdx: number | null;
  onHoverChange: (idx: number | null) => void;
}) {
  const w = 120;
  const h = 36;
  const padY = 3;
  const span = Math.max(1, points.length - 1);
  const step = w / span;
  const startX = points.length <= 1 ? w : 0;

  const coords = points.map((v, i) => {
    const x = startX + i * step;
    const y = h - padY - (v / 100) * (h - padY * 2);
    return { x, y };
  });

  const handleMouseMove = (e: MouseEvent<SVGSVGElement>) => {
    if (points.length === 0) return;
    const rect = e.currentTarget.getBoundingClientRect();
    if (rect.width <= 0) return;
    const svgX = ((e.clientX - rect.left) / rect.width) * w;
    const rawIdx = Math.round((svgX - startX) / step);
    const idx = Math.max(0, Math.min(points.length - 1, rawIdx));
    onHoverChange(idx);
  };

  const line = coords.map((p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(" ");
  const area =
    coords.length >= 2
      ? `${startX.toFixed(1)},${h} ${line} ${coords[coords.length - 1].x.toFixed(1)},${h}`
      : "";
  const hovered = hoverIdx != null && coords[hoverIdx] ? coords[hoverIdx] : null;

  return (
    <svg
      viewBox={`0 0 ${w} ${h}`}
      preserveAspectRatio="none"
      aria-hidden="true"
      onMouseMove={handleMouseMove}
      onMouseLeave={() => onHoverChange(null)}
      className={cn("h-9 w-full cursor-crosshair overflow-visible", colorClass)}
    >
      <line
        x1={0}
        x2={w}
        y1={h / 2}
        y2={h / 2}
        stroke="currentColor"
        strokeOpacity="0.25"
        strokeWidth="1"
        strokeDasharray="2 3"
      />
      {coords.length >= 2 ? (
        <>
          <polygon points={area} fill="currentColor" fillOpacity="0.1" />
          <polyline
            points={line}
            fill="none"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </>
      ) : coords.length === 1 ? (
        <circle cx={coords[0].x} cy={coords[0].y} r="2" fill="currentColor" />
      ) : null}
      {hovered ? (
        <>
          <line
            x1={hovered.x}
            x2={hovered.x}
            y1={0}
            y2={h}
            stroke="currentColor"
            strokeOpacity="0.35"
            strokeWidth="1"
          />
          <circle cx={hovered.x} cy={hovered.y} r="2.5" fill="currentColor" />
        </>
      ) : null}
    </svg>
  );
}

function GpuTile({
  gpu,
  gpuCount,
  points,
  loaded,
  instances,
  topGpu,
  cellPad,
}: {
  gpu: GPUTelemetry;
  gpuCount: number;
  points: number[];
  loaded?: Loaded[];
  instances?: Instance[];
  topGpu: ProcSample[];
  cellPad: string;
}) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const vramFrac = gpu.vram_total_bytes > 0 ? gpu.vram_used_bytes / gpu.vram_total_bytes : 0;
  const { segments, otherBytes } = computeGpuSegments(gpu, gpuCount, loaded, instances, topGpu);
  const hasSegments = segments.length > 0 && gpu.vram_total_bytes > 0;

  const hoverVal = hoverIdx != null ? points[hoverIdx] : undefined;
  const readoutValue =
    hoverVal != null
      ? `${Math.round(hoverVal)}`
      : gpu.util_percent != null
        ? `${Math.round(gpu.util_percent)}`
        : `${Math.round(vramFrac * 100)}`;
  const readoutLabel =
    hoverIdx != null && hoverVal != null
      ? `${gpu.util_percent != null ? "GPU" : "VRAM"} · ${sampleAgoLabel(points.length, hoverIdx)}`
      : gpu.util_percent != null
        ? "GPU load"
        : "VRAM";

  // Cap combined segment widths at 100% if estimated claims exceed reported total.
  const modelsTotal = segments.reduce((sum, s) => sum + s.bytes, 0);
  const scale = modelsTotal + otherBytes > gpu.vram_total_bytes && gpu.vram_total_bytes > 0
    ? gpu.vram_total_bytes / (modelsTotal + otherBytes)
    : 1;

  return (
    <div className={cn("space-y-2.5", cellPad)}>
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="truncate text-[13px] font-semibold" title={gpu.name}>
            {gpu.name}
          </div>
          <div className="mt-0.5 text-[11.5px] text-muted tabular">
            VRAM {formatBytes(gpu.vram_used_bytes)} / {formatBytes(gpu.vram_total_bytes)}
          </div>
        </div>
        <TileReadout value={readoutValue} unit="%" label={readoutLabel} />
      </div>

      {hasSegments ? (
        <div className="space-y-1.5">
          <div
            role="img"
            aria-label={`${gpu.name} VRAM allocation`}
            className="flex h-2 w-full gap-px overflow-hidden rounded-[2px] bg-raised"
          >
            {segments.map((seg) => {
              const pct = ((seg.bytes * scale) / gpu.vram_total_bytes) * 100;
              return (
                <div
                  key={seg.id}
                  className={cn("h-full min-w-[2px] transition-[width] duration-300", seg.colorClass)}
                  style={{ width: `${pct}%` }}
                  title={`${seg.label}: ${formatBytes(seg.bytes)}`}
                />
              );
            })}
            {otherBytes > 0 ? (
              <div
                className="h-full bg-line-strong/80 transition-[width] duration-300"
                style={{ width: `${((otherBytes * scale) / gpu.vram_total_bytes) * 100}%` }}
                title={`Other / OS: ${formatBytes(otherBytes)}`}
              />
            ) : null}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted">
            {segments.map((seg) => (
              <span key={seg.id} className="inline-flex min-w-0 items-center gap-1.5">
                <span className={cn("size-1.5 shrink-0 rounded-[1px]", seg.colorClass)} />
                <span className="max-w-32 truncate font-mono text-fg" title={seg.label}>
                  {seg.label}
                </span>
                <span className="font-mono text-faint tabular">{formatBytes(seg.bytes)}</span>
              </span>
            ))}
            {otherBytes > 0 ? (
              <span className="inline-flex items-center gap-1.5">
                <span className="size-1.5 shrink-0 rounded-[1px] bg-line-strong/80" />
                <span className="font-mono">OS/other</span>
                <span className="font-mono text-faint tabular">{formatBytes(otherBytes)}</span>
              </span>
            ) : null}
          </div>
        </div>
      ) : (
        <MetricBar value={vramFrac} barClass={vramBarColor(vramFrac)} label={`${gpu.name} VRAM`} />
      )}

      <Sparkline
        points={points}
        colorClass="text-metric-gpu"
        hoverIdx={hoverIdx}
        onHoverChange={setHoverIdx}
      />

      {gpu.temp_c != null || gpu.power_w != null ? (
        <div className="flex items-center gap-3 font-mono text-[11.5px] text-muted tabular">
          {gpu.temp_c != null ? (
            <span className="inline-flex items-center gap-1">
              <Flame className="size-3 text-faint" />
              {Math.round(gpu.temp_c)}°C
            </span>
          ) : null}
          {gpu.power_w != null ? (
            <span className="inline-flex items-center gap-1">
              <Zap className="size-3 text-faint" />
              {Math.round(gpu.power_w)}W
            </span>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

function CpuTile({ tel, hw, points, cellPad }: { tel: Telemetry; hw?: Hardware; points: number[]; cellPad: string }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const cpuPct = tel.cpu.percent;
  const cpuFrac =
    cpuPct != null
      ? cpuPct / 100
      : tel.cpu.load_1 != null && tel.cpu.cores > 0
        ? Math.min(1, tel.cpu.load_1 / tel.cpu.cores)
        : 0;

  const hoverVal = hoverIdx != null ? points[hoverIdx] : undefined;
  const readoutValue =
    hoverVal != null
      ? `${Math.round(hoverVal)}`
      : cpuPct != null
        ? `${Math.round(cpuPct)}`
        : tel.cpu.load_1 != null
          ? tel.cpu.load_1.toFixed(2)
          : "—";
  const readoutUnit = hoverVal != null || cpuPct != null ? "%" : undefined;
  const readoutLabel =
    hoverIdx != null && hoverVal != null
      ? `CPU · ${sampleAgoLabel(points.length, hoverIdx)}`
      : cpuPct != null
        ? "CPU load"
        : "1m load";

  return (
    <div className={cn("space-y-2.5", cellPad)}>
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="truncate text-[13px] font-semibold">Processor</div>
          <div className="mt-0.5 truncate text-[11.5px] text-muted">
            {hw?.cpu.model ? hw.cpu.model : `${tel.cpu.cores} logical cores`}
          </div>
        </div>
        <TileReadout value={readoutValue} unit={readoutUnit} label={readoutLabel} />
      </div>
      <MetricBar value={cpuFrac} barClass="bg-metric-cpu" label="CPU utilization" />
      <Sparkline
        points={points}
        colorClass="text-metric-cpu"
        hoverIdx={hoverIdx}
        onHoverChange={setHoverIdx}
      />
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
  );
}

function RamTile({ tel, hw, points, cellPad }: { tel: Telemetry; hw?: Hardware; points: number[]; cellPad: string }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const memFrac = tel.memory.total_bytes > 0 ? tel.memory.used_bytes / tel.memory.total_bytes : 0;

  const hoverVal = hoverIdx != null ? points[hoverIdx] : undefined;
  const readoutValue =
    hoverVal != null
      ? `${Math.round(hoverVal)}`
      : tel.memory.total_bytes > 0
        ? `${Math.round(tel.memory.percent)}`
        : "—";
  const readoutUnit = hoverVal != null || tel.memory.total_bytes > 0 ? "%" : undefined;
  const readoutLabel =
    hoverIdx != null && hoverVal != null
      ? `RAM · ${sampleAgoLabel(points.length, hoverIdx)}`
      : "RAM used";

  return (
    <div className={cn("space-y-2.5", cellPad)}>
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
        <TileReadout value={readoutValue} unit={readoutUnit} label={readoutLabel} />
      </div>
      <MetricBar value={memFrac} barClass="bg-metric-ram" label="System memory" />
      <Sparkline
        points={points}
        colorClass="text-metric-ram"
        hoverIdx={hoverIdx}
        onHoverChange={setHoverIdx}
      />
      {tel.memory.total_bytes > 0 ? (
        <div className="font-mono text-[11.5px] text-muted tabular">
          {formatBytes(Math.max(0, tel.memory.total_bytes - tel.memory.used_bytes))} available
        </div>
      ) : null}
    </div>
  );
}

/**
 * Live hardware telemetry console strip: real-time GPU VRAM/compute/temp/power,
 * segmented model VRAM allocation, CPU usage & load average, system RAM,
 * interactive rolling sparklines, and expandable top processes.
 */
export function TelemetryStrip({
  tel,
  hw,
  loaded,
  instances,
}: {
  tel: Telemetry;
  hw?: Hardware;
  loaded?: Loaded[];
  instances?: Instance[];
}) {
  const [showProcs, setShowProcs] = useState(false);
  const [, bump] = useState(0);
  const nodeKey = getTarget() || "local";
  const serverHistory = tel.history && tel.history.length > 0 ? tel.history : null;

  useEffect(() => {
    if (serverHistory) return;
    for (const g of tel.gpus) {
      const vramPct = g.vram_total_bytes > 0 ? (g.vram_used_bytes / g.vram_total_bytes) * 100 : 0;
      pushSeries(`${nodeKey}:gpu:${g.index}`, g.util_percent ?? vramPct);
    }
    if (tel.cpu.percent != null) {
      pushSeries(`${nodeKey}:cpu`, tel.cpu.percent);
    } else if (tel.cpu.load_1 != null && tel.cpu.cores > 0) {
      pushSeries(`${nodeKey}:cpu`, (tel.cpu.load_1 / tel.cpu.cores) * 100);
    }
    if (tel.memory.total_bytes > 0) {
      pushSeries(`${nodeKey}:ram`, tel.memory.percent);
    }
    bump((n) => n + 1);
  }, [serverHistory, tel.sampled_at, nodeKey, tel.gpus, tel.cpu.percent, tel.cpu.load_1, tel.cpu.cores, tel.memory.total_bytes, tel.memory.percent]);

  const cpuPoints = serverHistory
    ? extractSeries(serverHistory, (pt) => pt.cpu)
    : (historyStore.get(`${nodeKey}:cpu`) ?? []);
  const ramPoints = serverHistory
    ? extractSeries(serverHistory, (pt) => (tel.memory.total_bytes > 0 ? pt.ram : undefined))
    : (historyStore.get(`${nodeKey}:ram`) ?? []);

  const hasProcs = tel.top_gpu.length > 0 || tel.top_cpu.length > 0 || tel.top_memory.length > 0;

  const cellPad =
    tel.gpus.length >= 2
      ? "py-3 first:pt-0 last:pb-0 md:py-0 md:px-5 md:first:pl-0 md:last:pr-0"
      : "py-3 first:pt-0 last:pb-0 sm:py-0 sm:px-5 sm:first:pl-0 sm:last:pr-0";

  return (
    <section aria-label="Live machine telemetry" className="border-y border-line py-5">
      <div className="mb-3.5 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2.5">
          <span className="text-[11px] font-medium tracking-[0.06em] text-muted uppercase">Telemetry</span>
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
        {tel.gpus.map((g) => (
          <GpuTile
            key={g.index}
            gpu={g}
            gpuCount={tel.gpus.length}
            points={
              serverHistory
                ? extractSeries(serverHistory, (pt) => pt.gpus?.[g.index])
                : (historyStore.get(`${nodeKey}:gpu:${g.index}`) ?? [])
            }
            loaded={loaded}
            instances={instances}
            topGpu={tel.top_gpu}
            cellPad={cellPad}
          />
        ))}
        <CpuTile
          tel={tel}
          hw={hw}
          points={cpuPoints}
          cellPad={cellPad}
        />
        <RamTile
          tel={tel}
          hw={hw}
          points={ramPoints}
          cellPad={cellPad}
        />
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
      <div className="text-[11px] font-medium tracking-[0.06em] text-muted uppercase">{title}</div>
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
