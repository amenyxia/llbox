import { Fragment, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Globe, Search, X } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useModels, useSystem } from "@/lib/queries";
import { useDebounced } from "@/lib/use-debounced";
import { cn, formatDate, formatDuration, formatNumber, timeAgo } from "@/lib/utils";
import { Badge, type Tone } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Empty, Skeleton, Table } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";

type Entry = {
  id: number;
  ts: number;
  port: string;
  actor_kind: string;
  actor_id: string;
  actor_name: string;
  ip: string;
  method: string;
  path: string;
  operation: string;
  target: string;
  status: number;
  duration_ms: number;
  summary: string;
  ttft_ms?: number;
  gen_per_sec?: number;
  prompt_per_sec?: number;
  tokens_in?: number;
  tokens_out?: number;
  prompt_tokens?: number;
  completion_tokens?: number;
  computer?: string;
  node?: string;
  engine?: string;
  install_id?: string;
  model?: string;
  key_name?: string;
};

type SortKey = "newest" | "slowest" | "ttft" | "tokens";

const RANGES: Record<string, number> = { "1h": 3600e3, "24h": 86400e3, "7d": 7 * 86400e3, all: 0 };

const SORT_OPTIONS: { value: SortKey; label: string }[] = [
  { value: "newest", label: "Newest" },
  { value: "slowest", label: "Slowest" },
  { value: "ttft", label: "Highest TTFT" },
  { value: "tokens", label: "Most tokens" },
];

function entryModelTarget(e: Entry): string {
  return (e.model || e.target || "").trim();
}

function entryTokens(e: Entry): number {
  const prompt = e.tokens_in ?? e.prompt_tokens;
  const completion = e.tokens_out ?? e.completion_tokens;
  if (prompt == null && completion == null) return -1;
  return (prompt ?? 0) + (completion ?? 0);
}

function statusTone(s: number): Tone {
  return s >= 500 ? "bad" : s >= 400 ? "warn" : "ok";
}

function statusText(s: number) {
  if (s === 401) return "Not signed in";
  if (s === 403) return "Not allowed";
  if (s === 404) return "Not found";
  if (s === 429) return "Limit hit";
  if (s >= 500) return "Error";
  if (s >= 400) return "Refused";
  return "OK";
}

function who(e: Entry) {
  if (e.actor_kind === "anonymous" || !e.actor_name) return e.actor_name || "Not signed in";
  return e.actor_name;
}

function TimingStat({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <div className="text-[11px] text-faint">{label}</div>
      <div className="mt-0.5 truncate font-mono text-xs text-fg tabular">{value}</div>
    </div>
  );
}

function TimingBreakdown({
  entry: e,
  modelEngineMap,
  localNode,
}: {
  entry: Entry;
  modelEngineMap: ReadonlyMap<string, string>;
  localNode?: string;
}) {
  const totalMs = Math.max(0, e.duration_ms || 0);
  const rawTtft = e.ttft_ms;
  const ttftMs = rawTtft != null && Number.isFinite(rawTtft) && rawTtft >= 0 ? Math.min(totalMs || rawTtft, rawTtft) : null;
  const genMs = ttftMs != null ? Math.max(0, totalMs - ttftMs) : null;

  const ttftPct = ttftMs != null && totalMs > 0 ? (ttftMs / totalMs) * 100 : 0;
  const genPct = genMs != null && totalMs > 0 ? Math.max(0, 100 - ttftPct) : 0;

  const promptTokens = e.tokens_in ?? e.prompt_tokens;
  const completionTokens = e.tokens_out ?? e.completion_tokens;
  const computedSpeed =
    completionTokens != null && completionTokens >= 2 && genMs != null && genMs >= 10
      ? (completionTokens - 1) / (genMs / 1000)
      : null;
  const genSpeed =
    e.gen_per_sec != null && Number.isFinite(e.gen_per_sec) && e.gen_per_sec > 0
      ? e.gen_per_sec
      : computedSpeed != null && Number.isFinite(computedSpeed)
        ? computedSpeed
        : null;

  const targetModel = e.model || e.target;
  const engine = e.engine || e.install_id || (targetModel ? modelEngineMap.get(targetModel) : undefined);
  const engineModel = engine && targetModel ? `${engine} / ${targetModel}` : targetModel || engine || "—";
  const targetComputer = e.computer || e.node || localNode || "—";
  const apiKeyName = e.key_name || (e.actor_kind === "key" ? e.actor_name : "") || "—";

  return (
    <div className="space-y-3">
      <div className="space-y-1.5">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted">
          <div className="flex flex-wrap items-center gap-3 font-mono tabular">
            {ttftMs != null ? (
              <>
                <span className="inline-flex items-center gap-1.5">
                  <span className="inline-block size-2 rounded-[2px]" style={{ backgroundColor: "var(--color-metric-cpu)" }} />
                  TTFT / wait {formatDuration(ttftMs)} ({Math.round(ttftPct)}%)
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="inline-block size-2 rounded-[2px]" style={{ backgroundColor: "var(--color-metric-gpu)" }} />
                  Generation {formatDuration(genMs)} ({Math.round(genPct)}%)
                </span>
              </>
            ) : (
              <span className="inline-flex items-center gap-1.5">
                <span className="inline-block size-2 rounded-[2px]" style={{ backgroundColor: "var(--color-metric-cpu)" }} />
                Request duration {formatDuration(totalMs)}
              </span>
            )}
          </div>
          <span className="font-mono text-faint tabular">Total {formatDuration(totalMs)}</span>
        </div>
        <div className="flex h-2 w-full gap-px overflow-hidden rounded-[2px] bg-raised">
          {totalMs > 0 && ttftMs != null ? (
            <>
              {ttftPct > 0 ? (
                <div
                  className="h-full"
                  style={{ width: `${ttftPct}%`, backgroundColor: "var(--color-metric-cpu)" }}
                  title={`TTFT / wait: ${formatDuration(ttftMs)}`}
                />
              ) : null}
              {genPct > 0 ? (
                <div
                  className="h-full"
                  style={{ width: `${genPct}%`, backgroundColor: "var(--color-metric-gpu)" }}
                  title={`Generation: ${formatDuration(genMs)}`}
                />
              ) : null}
            </>
          ) : totalMs > 0 ? (
            <div
              className="h-full w-full"
              style={{ backgroundColor: "var(--color-metric-cpu)" }}
              title={`Total duration: ${formatDuration(totalMs)}`}
            />
          ) : null}
        </div>
      </div>

      <div className="grid grid-cols-2 gap-x-6 gap-y-2 border-t border-line pt-2.5 sm:grid-cols-4">
        <TimingStat label="HTTP status" value={`${e.status} ${statusText(e.status)}`} />
        <TimingStat label="Timestamp" value={formatDate(new Date(e.ts).toISOString())} />
        <TimingStat label="TTFT" value={ttftMs != null ? formatDuration(ttftMs) : "—"} />
        <TimingStat label="Total duration" value={formatDuration(totalMs)} />
        <TimingStat label="Generation speed" value={genSpeed != null ? `${formatNumber(genSpeed, 1)} tok/s` : "—"} />
        <TimingStat label="Prompt tokens" value={promptTokens != null ? formatNumber(promptTokens, 0) : "—"} />
        <TimingStat label="Completion tokens" value={completionTokens != null ? formatNumber(completionTokens, 0) : "—"} />
        <TimingStat label="Target computer" value={targetComputer} />
        <TimingStat label="Engine / Model" value={engineModel} />
        <TimingStat label="API key" value={apiKeyName} />
      </div>
    </div>
  );
}

export function RequestsPanel() {
  const canModels = useCan("models.read");
  const canSystem = useCan("system.read");
  const modelsQ = useModels(undefined, canModels);
  const sysQ = useSystem(canSystem);
  const [text, setText] = useState("");
  const debounced = useDebounced(text.trim(), 250);
  const q = text.trim() === "" ? "" : debounced;
  const [actor, setActor] = useState("any");
  const [port, setPort] = useState("any");
  const [targetFilter, setTargetFilter] = useState("all");
  const [sort, setSort] = useState<SortKey>("newest");
  const [onlyErrors, setOnlyErrors] = useState(false);
  const [range, setRange] = useState("24h");
  const [limit, setLimit] = useState(100);
  const [auto, setAuto] = useState(true);
  const [hideUi, setHideUi] = useState(true);
  const [expandedId, setExpandedId] = useState<number | null>(null);

  const modelEngineMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const m of modelsQ.data ?? []) {
      map.set(m.id, m.install_id);
    }
    return map;
  }, [modelsQ.data]);

  const toggle = (id: number) => setExpandedId((cur) => (cur === id ? null : id));

  const query = useQuery({
    queryKey: ["history", { q, actor, port, onlyErrors, range, limit, hideUi }],
    queryFn: async () =>
      (
        await api.get<{ entries: Entry[] }>("/history", {
          q,
          actor_kind: actor === "any" ? undefined : actor,
          port: port === "any" ? undefined : port,
          min_status: onlyErrors ? 400 : undefined,
          hide_ui: hideUi ? 1 : undefined,
          since: RANGES[range] ? Date.now() - RANGES[range] : undefined,
          limit,
        })
      ).entries,
    refetchInterval: auto ? 5000 : false,
  });
  const all = useMemo(() => query.data ?? [], [query.data]);

  const targetOptions = useMemo(() => {
    const distinct = new Set<string>();
    for (const e of all) {
      const m = entryModelTarget(e);
      if (m) distinct.add(m);
    }
    if (targetFilter !== "all") distinct.add(targetFilter);
    return [
      { value: "all", label: "Any model / target" },
      ...[...distinct].sort((a, b) => a.localeCompare(b)).map((m) => ({ value: m, label: m })),
    ];
  }, [all, targetFilter]);

  const rows = useMemo(() => {
    const filtered = targetFilter === "all" ? all : all.filter((e) => entryModelTarget(e) === targetFilter);
    if (sort === "newest") return filtered;
    const sorted = [...filtered];
    sorted.sort((a, b) => {
      if (sort === "slowest") return (b.duration_ms ?? 0) - (a.duration_ms ?? 0) || b.ts - a.ts;
      if (sort === "ttft") return (b.ttft_ms ?? -1) - (a.ttft_ms ?? -1) || b.ts - a.ts;
      return entryTokens(b) - entryTokens(a) || b.ts - a.ts;
    });
    return sorted;
  }, [all, targetFilter, sort]);

  return (
    <div className="space-y-3">
      <form className="space-y-2.5" onSubmit={(e) => e.preventDefault()}>
        <div className="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap sm:items-center">
          <div className="relative col-span-2 sm:min-w-52 sm:flex-1">
            <Search className="pointer-events-none absolute top-2.5 left-2.5 size-4 text-faint" />
            <Input aria-label="Search requests" className="pr-8 pl-8" placeholder="Search requests" value={text} onChange={(e) => setText(e.target.value)} />
            {text ? (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => setText("")}
                className="absolute top-1/2 right-1.5 -translate-y-1/2 rounded-[2px] p-1 text-faint hover:bg-raised hover:text-fg"
              >
                <X className="size-3.5" />
              </button>
            ) : null}
          </div>
          <div className="w-full sm:w-36">
            <Select
              aria-label="Time range"
              value={range}
              onChange={setRange}
              options={[
                { value: "1h", label: "Last hour" },
                { value: "24h", label: "Last 24 hours" },
                { value: "7d", label: "Last 7 days" },
                { value: "all", label: "All time" },
              ]}
            />
          </div>
          <div className="w-full sm:w-36">
            <Select
              aria-label="Who"
              value={actor}
              onChange={setActor}
              options={[
                { value: "any", label: "Anyone" },
                { value: "account", label: "People" },
                { value: "key", label: "API keys" },
                { value: "anonymous", label: "Not signed in" },
              ]}
            />
          </div>
          <div className="w-full sm:w-36">
            <Select
              aria-label="Port"
              value={port}
              onChange={setPort}
              options={[
                { value: "any", label: "Any door" },
                { value: "llbox", label: "Admin & UI" },
                { value: "gateway", label: "Model gateway" },
              ]}
            />
          </div>
          <div className="w-full sm:w-44">
            <Select aria-label="Model or target" value={targetFilter} onChange={setTargetFilter} options={targetOptions} />
          </div>
          <div className="w-full sm:w-36">
            <Select aria-label="Sort requests" value={sort} onChange={(v) => setSort(v as SortKey)} options={SORT_OPTIONS} />
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-t border-line pt-2">
          <label className="flex items-center gap-2 text-[13px]">
            <Switch checked={onlyErrors} onChange={setOnlyErrors} label="Only problems" /> Only problems
          </label>
          <label className="flex items-center gap-2 text-[13px]">
            <Switch checked={hideUi} onChange={setHideUi} label="Hide background lookups" /> Hide background lookups
          </label>
          <label className="flex items-center gap-2 text-[13px] sm:ml-auto">
            <Switch checked={auto} onChange={setAuto} label="Auto-refresh" /> Auto-refresh
          </label>
        </div>
      </form>
      <Card>
        {query.isLoading ? (
          <div className="space-y-2 p-4">
            <Skeleton className="h-9" />
            <Skeleton className="h-9" />
            <Skeleton className="h-9" />
          </div>
        ) : query.error ? (
          <Empty title="Couldn't load requests">{errorMessage(query.error)}</Empty>
        ) : rows.length === 0 ? (
          <Empty icon={<Globe />} title="No matching requests">
            Try clearing filters or widening the time range.
          </Empty>
        ) : (
          <>
            <Table>
              <thead>
                <tr>
                  <th className="w-7" aria-label="Timing breakdown" />
                  <th>When</th>
                  <th className="hidden sm:table-cell">Who</th>
                  <th>What</th>
                  <th className="hidden md:table-cell">Model / target</th>
                  <th>Result</th>
                  <th className="hidden sm:table-cell">Took</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e) => {
                  const isOpen = expandedId === e.id;
                  return (
                    <Fragment key={e.id}>
                      <tr className="cursor-pointer" onClick={() => toggle(e.id)}>
                        <td className="w-7 pr-0">
                          <button
                            type="button"
                            aria-expanded={isOpen}
                            aria-label={isOpen ? "Collapse timing breakdown" : "Expand timing breakdown"}
                            onClick={(ev) => {
                              ev.stopPropagation();
                              toggle(e.id);
                            }}
                            className="inline-flex size-5 items-center justify-center rounded-[2px] text-muted transition-colors hover:bg-raised hover:text-fg"
                          >
                            <ChevronRight className={cn("size-3.5 transition-transform", isOpen && "rotate-90")} />
                          </button>
                        </td>
                        <td className="whitespace-nowrap text-muted">
                          <Tooltip content={formatDate(new Date(e.ts).toISOString())}>
                            <span>{timeAgo(new Date(e.ts).toISOString())}</span>
                          </Tooltip>
                        </td>
                        <td className="hidden max-w-40 sm:table-cell">
                          <div className="truncate">{who(e)}</div>
                          <div className="truncate text-xs text-faint">
                            {e.actor_kind === "key" ? "API key" : e.actor_kind === "account" ? "Person" : "Anonymous"} · {e.ip}
                          </div>
                        </td>
                        <td className="max-w-72">
                          <div className="truncate">{e.summary || e.operation || e.path}</div>
                          <div className="truncate font-mono text-xs text-faint">
                            {e.method} {e.path}
                          </div>
                          <div className="truncate text-xs text-muted sm:hidden">
                            {who(e)} · <span className="font-mono tabular">{formatDuration(e.duration_ms)}</span>
                          </div>
                        </td>
                        <td className="hidden max-w-40 truncate md:table-cell">{e.target || <span className="text-faint">—</span>}</td>
                        <td className="whitespace-nowrap">
                          <Tooltip content={`HTTP ${e.status}`}>
                            <Badge tone={statusTone(e.status)}>{statusText(e.status)}</Badge>
                          </Tooltip>
                        </td>
                        <td className="hidden whitespace-nowrap font-mono tabular sm:table-cell">{formatDuration(e.duration_ms)}</td>
                      </tr>
                      {isOpen ? (
                        <tr className="bg-raised/35 hover:bg-raised/35">
                          <td colSpan={7} className="bg-raised/35 px-4 py-3">
                            <TimingBreakdown entry={e} modelEngineMap={modelEngineMap} localNode={sysQ.data?.node} />
                          </td>
                        </tr>
                      ) : null}
                    </Fragment>
                  );
                })}
              </tbody>
            </Table>
            {all.length >= limit && limit < 1000 ? (
              <div className="border-t border-line p-3 text-center">
                <Button variant="outline" size="sm" onClick={() => setLimit((l) => Math.min(1000, l + 200))}>
                  Show more
                </Button>
              </div>
            ) : null}
          </>
        )}
      </Card>
    </div>
  );
}
