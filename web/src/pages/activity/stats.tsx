import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, BarChart3, ChevronRight, RefreshCw } from "lucide-react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, formatDuration, formatNumber } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Empty, Skeleton, Table } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";

type StatComputer = {
  id: string;
  name: string;
  self?: boolean;
  role: string;
  removed?: boolean;
  online: boolean;
  last_seen?: number;
  as_of?: number;
};

type StatRow = {
  requests: number;
  errors: number;
  tokens_in: number;
  tokens_out: number;
  tokens_cached: number;
  latency_ms: number;
  ttft_ms: number;
  prompt_per_sec: number;
  gen_per_sec: number;
  busy_seconds: number;
};

type ComputerStats = StatRow & {
  computer: string;
  name: string;
};

type TargetStats = StatRow & {
  target: string;
  computers: ComputerStats[];
};

type HourStats = {
  hour: number;
  requests: number;
  errors: number;
  tokens_in: number;
  tokens_out: number;
};

type RequestStats = {
  hours: number;
  computer: string;
  now: number;
  computers: StatComputer[];
  targets: TargetStats[];
  series: HourStats[];
};

type RangeHours = "24" | "168" | "720";

const RANGE_OPTIONS: readonly { value: RangeHours; label: string }[] = [
  { value: "24", label: "24h" },
  { value: "168", label: "7d" },
  { value: "720", label: "30d" },
];

const HOUR = 3600;

function formatCompact(v: number): string {
  if (!Number.isFinite(v)) return "";
  const abs = Math.abs(v);
  if (abs >= 1_000_000_000) return `${(v / 1_000_000_000).toFixed(abs >= 10_000_000_000 ? 0 : 1)}B`;
  if (abs >= 1_000_000) return `${(v / 1_000_000).toFixed(abs >= 10_000_000 ? 0 : 1)}M`;
  if (abs >= 1_000) return `${(v / 1_000).toFixed(abs >= 10_000 ? 0 : 1)}k`;
  return String(Math.round(v));
}

function formatErrorRate(errors: number, requests: number): string {
  if (requests <= 0 || errors <= 0) return "0%";
  const pct = (errors / requests) * 100;
  if (pct < 0.1) return `${pct.toFixed(2)}%`;
  return `${pct.toFixed(1)}%`;
}

function fillHourlySeries(series: HourStats[], hours: number, nowMs: number) {
  if (series.length === 0) {
    return { x: [] as number[], tokensIn: [] as number[], tokensOut: [] as number[], requests: [] as number[], errors: [] as number[] };
  }
  const byHour = new Map<number, HourStats>();
  let minH = series[0].hour;
  let maxH = series[0].hour;
  for (const pt of series) {
    byHour.set(pt.hour, pt);
    if (pt.hour < minH) minH = pt.hour;
    if (pt.hour > maxH) maxH = pt.hour;
  }
  const nowHour = Math.floor((nowMs || Date.now()) / 1000 / HOUR) * HOUR;
  const end = Math.max(nowHour, maxH);
  const start = Math.min(end - Math.max(1, hours - 1) * HOUR, minH);

  const x: number[] = [];
  const tokensIn: number[] = [];
  const tokensOut: number[] = [];
  const requests: number[] = [];
  const errors: number[] = [];

  for (let h = start; h <= end; h += HOUR) {
    const pt = byHour.get(h);
    x.push(h);
    tokensIn.push(pt?.tokens_in ?? 0);
    tokensOut.push(pt?.tokens_out ?? 0);
    requests.push(pt?.requests ?? 0);
    errors.push(pt?.errors ?? 0);
  }
  return { x, tokensIn, tokensOut, requests, errors };
}

type ChartSeriesSpec = {
  label: string;
  values: number[];
  token: string;
};

function StatsChart({
  title,
  description,
  x,
  series,
  empty,
  height = 190,
}: {
  title: string;
  description: string;
  x: number[];
  series: ChartSeriesSpec[];
  empty: boolean;
  height?: number;
}) {
  const host = useRef<HTMLDivElement>(null);
  const [themeRev, setThemeRev] = useState(0);

  useEffect(() => {
    const mo = new MutationObserver(() => setThemeRev((n) => n + 1));
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-accent"] });
    return () => mo.disconnect();
  }, []);

  useEffect(() => {
    const el = host.current;
    if (!el || empty || x.length === 0) return;

    const css = getComputedStyle(document.documentElement);
    const tok = (name: string) => css.getPropertyValue(name).trim();
    const axis = {
      stroke: tok("--color-muted"),
      grid: { stroke: tok("--color-line"), width: 1 },
      ticks: { stroke: tok("--color-line") },
    };

    const plot = new uPlot(
      {
        width: Math.max(200, el.clientWidth),
        height,
        legend: { show: true },
        cursor: { drag: { x: false, y: false } },
        scales: {
          x: { time: true },
          y: {
            range: (_u, _min, max) => [0, max > 0 ? max * 1.12 : 1],
          },
        },
        axes: [
          {
            ...axis,
            space: 60,
          },
          {
            ...axis,
            size: el.clientWidth < 400 ? 42 : 54,
            values: (_u, vals) => vals.map((v) => formatCompact(v)),
          },
        ],
        series: [
          {},
          ...series.map((s) => ({
            label: s.label,
            stroke: tok(s.token),
            width: 2,
            points: { show: false },
            value: (_u: uPlot, v: number | null) => (v == null ? "—" : formatNumber(v, 0)),
          })),
        ],
      },
      [x, ...series.map((s) => s.values)] as uPlot.AlignedData,
      el,
    );

    const ro = new ResizeObserver(() => {
      if (el.clientWidth > 0) plot.setSize({ width: Math.max(200, el.clientWidth), height });
    });
    ro.observe(el);

    return () => {
      ro.disconnect();
      plot.destroy();
    };
  }, [x, series, empty, height, themeRev]);

  return (
    <Card variant="panel" className="min-w-0 p-4">
      <CardHeader title={title} description={description} className="pb-2" />
      <CardBody>
        {empty ? (
          <div className="flex h-[190px] items-center justify-center rounded-[2px] border border-dashed border-line bg-raised/30 text-[13px] text-muted">
            No hourly data in this window.
          </div>
        ) : (
          <div
            ref={host}
            className="w-full min-w-0 overflow-hidden [&_.u-legend]:flex [&_.u-legend]:flex-wrap [&_.u-legend]:justify-start [&_.u-legend]:pt-1 [&_.u-legend]:text-xs [&_.u-legend]:text-muted"
          />
        )}
      </CardBody>
    </Card>
  );
}

function KpiCell({
  label,
  value,
  hint,
  tone,
  className,
}: {
  label: string;
  value: string;
  hint?: string;
  tone?: "bad";
  className?: string;
}) {
  return (
    <div className={cn("min-w-0 rounded-[3px] border border-line bg-surface px-3.5 py-2.5", className)}>
      <div className="text-xs text-muted">{label}</div>
      <div className={cn("mt-0.5 truncate text-lg font-semibold tracking-[-0.02em] tabular", tone === "bad" && "text-bad")}>
        {value}
      </div>
      {hint ? <div className="mt-0.5 truncate text-xs text-faint tabular">{hint}</div> : null}
    </div>
  );
}

export function StatsPanel() {
  const canModels = useCan("models.read");
  const [range, setRange] = useState<RangeHours>("24");
  const [computer, setComputer] = useState<string>("all");
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());

  const hours = Number(range);

  const q = useQuery({
    queryKey: ["stats", "requests", hours, computer],
    queryFn: () => api.get<RequestStats>("/stats/requests", { hours, computer }),
    enabled: canModels,
    refetchInterval: 30_000,
  });

  const computers = q.data?.computers ?? [];
  const targets = q.data?.targets ?? [];
  const rawSeries = q.data?.series ?? [];

  const computerOptions = useMemo(
    () => [
      { value: "all", label: "All computers" },
      ...computers.map((c) => ({
        value: c.id,
        label: c.self ? `${c.name} (this computer)` : c.name,
      })),
    ],
    [computers],
  );

  const activeComputer =
    computer === "all" || computers.some((c) => c.id === computer) ? computer : "all";

  const summary = useMemo(() => {
    let requests = 0;
    let errors = 0;
    let tokensIn = 0;
    let tokensOut = 0;
    let speedWeight = 0;
    let speedWeightedSum = 0;

    for (const t of targets) {
      requests += t.requests;
      errors += t.errors;
      tokensIn += t.tokens_in;
      tokensOut += t.tokens_out;
      if (t.gen_per_sec > 0) {
        const w = t.tokens_out > 0 ? t.tokens_out : t.requests;
        if (w > 0) {
          speedWeightedSum += t.gen_per_sec * w;
          speedWeight += w;
        }
      }
    }

    return {
      requests,
      errors,
      tokensIn,
      tokensOut,
      avgGenPerSec: speedWeight > 0 ? speedWeightedSum / speedWeight : null,
    };
  }, [targets]);

  const filled = useMemo(
    () => fillHourlySeries(rawSeries, hours, q.data?.now ?? Date.now()),
    [rawSeries, hours, q.data?.now],
  );

  const tokenSeries = useMemo<ChartSeriesSpec[]>(
    () => [
      { label: "Prompt tokens", values: filled.tokensIn, token: "--color-accent" },
      { label: "Completion tokens", values: filled.tokensOut, token: "--color-ok" },
    ],
    [filled.tokensIn, filled.tokensOut],
  );

  const requestSeries = useMemo<ChartSeriesSpec[]>(
    () => [
      { label: "Requests", values: filled.requests, token: "--color-accent" },
      { label: "Errors", values: filled.errors, token: "--color-bad" },
    ],
    [filled.requests, filled.errors],
  );

  const toggleTarget = (target: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(target)) next.delete(target);
      else next.add(target);
      return next;
    });
  };

  const hasData = targets.length > 0 || rawSeries.length > 0;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <SegmentedControl label="Time range" value={range} onChange={setRange} options={RANGE_OPTIONS} />
        {computers.length > 1 ? (
          <div className="w-52">
            <Select
              aria-label="Computer"
              value={activeComputer}
              onChange={setComputer}
              options={computerOptions}
              className="h-8 px-2.5 text-[12.5px]"
            />
          </div>
        ) : null}
      </div>

      {q.isLoading ? (
        <div className="space-y-4">
          <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-5">
            {Array.from({ length: 5 }).map((_, i) => (
              <Skeleton key={i} className={cn("h-[74px]", i === 4 && "col-span-2 sm:col-span-1")} />
            ))}
          </div>
          <div className="grid gap-4 lg:grid-cols-2">
            <Skeleton className="h-[254px]" />
            <Skeleton className="h-[254px]" />
          </div>
          <Skeleton className="h-48" />
        </div>
      ) : q.isError ? (
        <Empty
          icon={<AlertTriangle />}
          title="Couldn't load request stats"
          action={
            <Button size="sm" variant="outline" onClick={() => void q.refetch()}>
              <RefreshCw /> Retry
            </Button>
          }
        >
          {errorMessage(q.error)}
        </Empty>
      ) : !hasData ? (
        <Empty icon={<BarChart3 />} title="No request stats yet">
          Requests served in the last {RANGE_OPTIONS.find((r) => r.value === range)?.label ?? `${hours}h`} will appear here.
        </Empty>
      ) : (
        <>
          <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-5">
            <KpiCell label="Total requests" value={formatNumber(summary.requests, 0)} />
            <KpiCell label="Tokens in" value={formatNumber(summary.tokensIn, 0)} />
            <KpiCell label="Tokens out" value={formatNumber(summary.tokensOut, 0)} />
            <KpiCell
              label="Error rate"
              value={formatErrorRate(summary.errors, summary.requests)}
              hint={`${formatNumber(summary.errors, 0)} ${summary.errors === 1 ? "error" : "errors"}`}
              tone={summary.errors > 0 ? "bad" : undefined}
            />
            <KpiCell
              label="Avg speed"
              value={summary.avgGenPerSec != null ? `${formatNumber(summary.avgGenPerSec, 1)} tok/s` : "—"}
              hint="Weighted generation"
              className="col-span-2 sm:col-span-1"
            />
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <StatsChart
              title="Tokens per hour"
              description="Prompt and completion tokens processed each hour."
              x={filled.x}
              series={tokenSeries}
              empty={rawSeries.length === 0}
            />
            <StatsChart
              title="Requests per hour"
              description="Total requests and errors each hour."
              x={filled.x}
              series={requestSeries}
              empty={rawSeries.length === 0}
            />
          </div>

          <Card variant="panel" className="overflow-hidden">
            <div className="border-b border-line px-4 py-3">
              <h3 className="text-[14px] font-semibold tracking-[-0.01em]">Models breakdown</h3>
              <p className="mt-0.5 text-[13px] text-muted">
                Per-model totals and average latency across the selected window.
              </p>
            </div>
            {targets.length === 0 ? (
              <div className="px-4 py-8 text-center text-[13px] text-muted">No per-model data in this window.</div>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <th className="min-w-[140px] max-w-[200px]">Model</th>
                    <th className="whitespace-nowrap text-right">Requests</th>
                    <th className="whitespace-nowrap text-right">Errors</th>
                    <th className="whitespace-nowrap text-right">Tokens in</th>
                    <th className="whitespace-nowrap text-right">Tokens out</th>
                    <th className="whitespace-nowrap text-right">Avg TTFT</th>
                    <th className="whitespace-nowrap text-right">Avg speed</th>
                  </tr>
                </thead>
                <tbody>
                  {targets.map((t) => {
                    const expandable = activeComputer === "all" && t.computers.length > 1;
                    const isOpen = expandable && expanded.has(t.target);
                    return (
                      <Fragment key={t.target}>
                        <tr>
                          <td className="min-w-[140px] max-w-[200px] font-mono text-[12.5px] font-medium">
                            {expandable ? (
                              <button
                                type="button"
                                aria-expanded={isOpen}
                                onClick={() => toggleTarget(t.target)}
                                className="inline-flex max-w-full items-center gap-1.5 text-left hover:text-accent"
                              >
                                <ChevronRight
                                  className={cn(
                                    "size-3.5 shrink-0 text-muted transition-transform",
                                    isOpen && "rotate-90",
                                  )}
                                />
                                <span className="truncate">{t.target}</span>
                                <span className="shrink-0 font-sans text-[11px] font-normal text-faint">
                                  {t.computers.length} computers
                                </span>
                              </button>
                            ) : (
                              <span className="block truncate">{t.target}</span>
                            )}
                          </td>
                          <td className="whitespace-nowrap text-right font-mono tabular">{formatNumber(t.requests, 0)}</td>
                          <td className={cn("whitespace-nowrap text-right font-mono tabular", t.errors > 0 && "text-bad")}>
                            {formatNumber(t.errors, 0)}
                          </td>
                          <td className="whitespace-nowrap text-right font-mono tabular">{formatNumber(t.tokens_in, 0)}</td>
                          <td className="whitespace-nowrap text-right font-mono tabular">{formatNumber(t.tokens_out, 0)}</td>
                          <td className="whitespace-nowrap text-right font-mono tabular">
                            {t.ttft_ms > 0 ? formatDuration(t.ttft_ms) : "—"}
                          </td>
                          <td className="whitespace-nowrap text-right font-mono tabular">
                            {t.gen_per_sec > 0 ? `${formatNumber(t.gen_per_sec, 1)} tok/s` : "—"}
                          </td>
                        </tr>
                        {isOpen
                          ? t.computers.map((c) => (
                              <tr key={`${t.target}:${c.computer}`} className="bg-raised/35 text-muted">
                                <td className="min-w-[140px] max-w-[200px] truncate pl-8 text-[12.5px]">{c.name || c.computer}</td>
                                <td className="whitespace-nowrap text-right font-mono text-xs tabular">{formatNumber(c.requests, 0)}</td>
                                <td className={cn("whitespace-nowrap text-right font-mono text-xs tabular", c.errors > 0 && "text-bad")}>
                                  {formatNumber(c.errors, 0)}
                                </td>
                                <td className="whitespace-nowrap text-right font-mono text-xs tabular">{formatNumber(c.tokens_in, 0)}</td>
                                <td className="whitespace-nowrap text-right font-mono text-xs tabular">{formatNumber(c.tokens_out, 0)}</td>
                                <td className="whitespace-nowrap text-right font-mono text-xs tabular">
                                  {c.ttft_ms > 0 ? formatDuration(c.ttft_ms) : "—"}
                                </td>
                                <td className="whitespace-nowrap text-right font-mono text-xs tabular">
                                  {c.gen_per_sec > 0 ? `${formatNumber(c.gen_per_sec, 1)} tok/s` : "—"}
                                </td>
                              </tr>
                            ))
                          : null}
                      </Fragment>
                    );
                  })}
                </tbody>
              </Table>
            )}
          </Card>
        </>
      )}
    </div>
  );
}
