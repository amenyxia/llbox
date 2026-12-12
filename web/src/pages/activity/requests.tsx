import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Globe, Search, X } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useDebounced } from "@/lib/use-debounced";
import { formatDate, formatDuration, timeAgo } from "@/lib/utils";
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
};

const RANGES: Record<string, number> = { "1h": 3600e3, "24h": 86400e3, "7d": 7 * 86400e3, all: 0 };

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

export function RequestsPanel() {
  const [text, setText] = useState("");
  const debounced = useDebounced(text.trim(), 250);
  const q = text.trim() === "" ? "" : debounced;
  const [actor, setActor] = useState("any");
  const [port, setPort] = useState("any");
  const [onlyErrors, setOnlyErrors] = useState(false);
  const [range, setRange] = useState("24h");
  const [limit, setLimit] = useState(100);
  const [auto, setAuto] = useState(true);
  const [hideUi, setHideUi] = useState(true);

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
  const all = query.data ?? [];
  const rows = all;

  return (
    <div className="space-y-3">
      <form className="flex flex-wrap items-center gap-2" onSubmit={(e) => e.preventDefault()}>
        <div className="relative min-w-48 flex-1 sm:max-w-72">
          <Search className="pointer-events-none absolute top-2.5 left-2.5 size-4 text-faint" />
          <Input aria-label="Search requests" className="pr-8 pl-8" placeholder="Search requests" value={text} onChange={(e) => setText(e.target.value)} />
          {text ? (
            <button
              type="button"
              aria-label="Clear search"
              onClick={() => setText("")}
              className="absolute top-1/2 right-1.5 -translate-y-1/2 rounded p-1 text-faint hover:bg-raised hover:text-fg"
            >
              <X className="size-3.5" />
            </button>
          ) : null}
        </div>
        <div className="w-36">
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
        <div className="w-36">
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
        <div className="w-36">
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
        <label className="flex items-center gap-2 text-[13px]">
          <Switch checked={onlyErrors} onChange={setOnlyErrors} label="Only problems" /> Only problems
        </label>
        <label className="flex items-center gap-2 text-[13px]">
          <Switch checked={hideUi} onChange={setHideUi} label="Hide background lookups" /> Hide background lookups
        </label>
        <label className="ml-auto flex items-center gap-2 text-[13px]">
          <Switch checked={auto} onChange={setAuto} label="Auto-refresh" /> Auto-refresh
        </label>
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
                  <th>When</th>
                  <th>Who</th>
                  <th>What</th>
                  <th className="hidden md:table-cell">Model / target</th>
                  <th>Result</th>
                  <th className="hidden sm:table-cell">Took</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e) => (
                  <tr key={e.id}>
                    <td className="whitespace-nowrap text-muted">
                      <Tooltip content={formatDate(new Date(e.ts).toISOString())}>
                        <span>{timeAgo(new Date(e.ts).toISOString())}</span>
                      </Tooltip>
                    </td>
                    <td className="max-w-40">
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
                    </td>
                    <td className="hidden max-w-40 truncate md:table-cell">{e.target || <span className="text-faint">—</span>}</td>
                    <td className="whitespace-nowrap">
                      <Tooltip content={`HTTP ${e.status}`}>
                        <Badge tone={statusTone(e.status)}>{statusText(e.status)}</Badge>
                      </Tooltip>
                    </td>
                    <td className="hidden whitespace-nowrap tabular sm:table-cell">{formatDuration(e.duration_ms)}</td>
                  </tr>
                ))}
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
