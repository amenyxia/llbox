import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { BarChart3, Download } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { usePref } from "@/lib/prefs";
import { formatNumber } from "@/lib/utils";
import type { ApiKey } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { Card, CardHeader } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Empty, Skeleton, Table } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { KeyDetailDialog, type UsageRow } from "./key-detail";
import { ComputerBreakdown, type UsageComputer } from "./computers";
import { CostSummaryCard } from "./cost-summary";
import { useFeature } from "@/lib/features";
import { UNITS, unitLabel } from "./shared";

const iso = (d: Date) => d.toISOString().slice(0, 10);

function group(rows: UsageRow[], by: "KeyID" | "Target", unit: string) {
  const m = new Map<string, number>();
  for (const r of rows) if (r.Unit === unit) m.set(r[by], (m.get(r[by]) ?? 0) + r.Amount);
  return [...m.entries()].sort((a, b) => b[1] - a[1]);
}

export function UsagePanel() {
  const [from, setFrom] = useState(iso(new Date(Date.now() - 30 * 86400e3)));
  const [to, setTo] = useState(iso(new Date()));
  const [detailKeyId, setDetailKeyId] = useState<string | null>(null);
  const costs = useFeature("costs");
  const [unit, setUnit] = usePref<string>("usage.unit", "tokens_out");
  const unitOptions = useMemo(
    () => UNITS.filter((u) => costs || u.value !== "cost").map((u) => ({ value: u.value, label: u.label })),
    [costs],
  );
  const activeUnit = !costs && unit === "cost" ? "tokens_out" : unit;
  const q = useQuery({
    queryKey: ["keys", "usage-all", from, to],
    queryFn: () => api.get<{ rows: UsageRow[]; computers: UsageComputer[]; now: number }>("/usage", { from, to }),
    refetchInterval: 15_000,
  });
  const canManageKeys = useCan("keys.manage");
  const keys = useQuery({
    enabled: canManageKeys,
    queryKey: ["keys", true],
    queryFn: async () => (await api.get<{ keys: ApiKey[] }>("/keys", { all: 1 })).keys,
  });
  const keyMap = useMemo(() => new Map((keys.data ?? []).map((k) => [k.id, k])), [keys.data]);
  const names = useMemo(() => new Map((keys.data ?? []).map((k) => [k.id, k.name])), [keys.data]);
  const rows = q.data?.rows ?? [];
  const computers = q.data?.computers ?? [];
  const perKey = useMemo(() => group(rows, "KeyID", activeUnit), [rows, activeUnit]);
  const perTarget = useMemo(() => group(rows, "Target", activeUnit), [rows, activeUnit]);
  const total = perKey.reduce((a, [, v]) => a + v, 0);

  const exportJson = () => {
    const summary = {
      from,
      to,
      unit: activeUnit,
      unit_label: unitLabel(activeUnit),
      total,
      by_key: perKey.map(([key_id, amount]) => ({
        key_id,
        key_name: names.get(key_id) ?? null,
        amount,
      })),
      by_target: perTarget.map(([target, amount]) => ({
        target: target || null,
        amount,
      })),
      rows,
    };
    const url = URL.createObjectURL(new Blob([JSON.stringify(summary, null, 2)], { type: "application/json" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `llbox-usage-${from}-to-${to}.json`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end gap-3">
        <div className="w-full sm:w-72">
          <label htmlFor="u-unit" className="mb-1 block text-xs text-muted">
            Measure
          </label>
          <Select id="u-unit" value={activeUnit} onChange={setUnit} options={unitOptions} />
        </div>
        <div className="grid w-full grid-cols-2 gap-3 sm:flex sm:w-auto">
          <div>
            <label htmlFor="u-from" className="mb-1 block text-xs text-muted">
              From
            </label>
            <Input id="u-from" type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} className="w-full sm:w-40" />
          </div>
          <div>
            <label htmlFor="u-to" className="mb-1 block text-xs text-muted">
              To
            </label>
            <Input id="u-to" type="date" value={to} min={from} onChange={(e) => setTo(e.target.value)} className="w-full sm:w-40" />
          </div>
        </div>
        <div className="flex w-full items-end justify-between gap-3 sm:ml-auto sm:w-auto sm:justify-end">
          <div className="sm:text-right">
            <div className="text-xs text-muted">Total · {unitLabel(activeUnit)}</div>
            <div className="text-lg font-semibold tabular">{formatNumber(total, 2)}</div>
          </div>
          <Button size="sm" variant="outline" onClick={exportJson} disabled={!q.data || q.isLoading}>
            <Download /> Export JSON
          </Button>
        </div>
      </div>
      {computers.length > 1 ? <p className="text-[13px] text-muted">Numbers from all your computers, added together.</p> : null}
      {costs ? <CostSummaryCard from={from} to={to} /> : null}
      {q.isLoading ? (
        <Skeleton className="h-40" />
      ) : q.error ? (
        <Empty title="Couldn't load usage">{errorMessage(q.error)}</Empty>
      ) : perKey.length === 0 ? (
        <Card>
          <Empty icon={<BarChart3 />} title="Nothing counted in this period">
            Usage appears once apps start sending requests with an API key. Try another measure or a wider date range.
          </Empty>
        </Card>
      ) : (
        <div className="grid items-start gap-4 lg:grid-cols-2">
          <Card>
            <CardHeader title="By key" description="Who used how much. Select a key to inspect details." />
            <Table>
              <thead>
                <tr>
                  <th>Key</th>
                  <th className="text-right">{unitLabel(activeUnit)}</th>
                </tr>
              </thead>
              <tbody>
                {perKey.map(([k, v]) => {
                  const clickable = Boolean(k);
                  const label = names.get(k) ?? k;
                  return (
                    <tr
                      key={k}
                      onClick={clickable ? () => setDetailKeyId(k) : undefined}
                      className={clickable ? "cursor-pointer" : undefined}
                    >
                      <td className="max-w-56 truncate">
                        {clickable ? (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              setDetailKeyId(k);
                            }}
                            className="block max-w-full truncate text-left font-medium text-fg hover:text-accent focus:outline-none focus-visible:underline"
                          >
                            {label}
                          </button>
                        ) : (
                          label || "—"
                        )}
                      </td>
                      <td className="text-right tabular">{formatNumber(v, 2)}</td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          </Card>
          <Card>
            <CardHeader title="By model or app" description="What was used." />
            <Table>
              <thead>
                <tr>
                  <th>Target</th>
                  <th className="text-right">{unitLabel(activeUnit)}</th>
                </tr>
              </thead>
              <tbody>
                {perTarget.map(([k, v]) => (
                  <tr key={k}>
                    <td className="max-w-56 truncate">{k || "—"}</td>
                    <td className="text-right tabular">{formatNumber(v, 2)}</td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </Card>
        </div>
      )}
      {q.data ? <ComputerBreakdown rows={rows} computers={computers} now={q.data.now} unit={activeUnit} /> : null}
      <Dialog open={!!detailKeyId} onOpenChange={(o) => !o && setDetailKeyId(null)}>
        {detailKeyId ? (
          <KeyDetailDialog apiKey={keyMap.get(detailKeyId) ?? ({ id: detailKeyId, name: detailKeyId } as ApiKey)} />
        ) : null}
      </Dialog>
    </div>
  );
}
