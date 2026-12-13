import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { formatNumber } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { LineChart } from "@/components/chart";
import { DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Skeleton, Stat } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import type { ApiKey } from "@/lib/types";
import { UNITS, unitLabel, unitShort } from "./shared";
import { ComputerBreakdown, type UsageComputer } from "./computers";

export type UsageRow = { KeyID: string; Target: string; Unit: string; Day: string; Amount: number; Node: string };
type Totals = Record<"day" | "month", Record<string, number>>;
type Quota = { unit: string; period: "day" | "month"; max: number; target?: string };
type Limits = { rpm?: number; concurrent?: number; quotas?: Quota[]; warn_at?: number };

const DAY = 86400;

/** Daily sums of one unit across targets, filled with zeros over the last `days` days. */
export function dailySeries(rows: UsageRow[], unit: string, days = 30) {
  const sums = new Map<number, number>();
  for (const r of rows) {
    if (r.Unit !== unit) continue;
    const t = Math.floor(new Date(r.Day).getTime() / 1000 / DAY) * DAY;
    sums.set(t, (sums.get(t) ?? 0) + r.Amount);
  }
  const end = Math.floor(Date.now() / 1000 / DAY) * DAY;
  const x: number[] = [];
  const y: number[] = [];
  for (let i = days - 1; i >= 0; i--) {
    const t = end - i * DAY;
    x.push(t);
    y.push(sums.get(t) ?? 0);
  }
  return { x, y };
}

export function KeyDetailDialog({ apiKey }: { apiKey: ApiKey }) {
  const limits = useFeature("limits");
  return (
    <DialogContent wide title={apiKey.name} description={limits ? "How much this key has been used, and what it's allowed to use." : "How much this key has been used."}>
      <Tabs defaultValue="usage">
        {limits ? (
          <TabsList>
            <TabsTrigger value="usage">Usage</TabsTrigger>
            <TabsTrigger value="limits">Limits</TabsTrigger>
          </TabsList>
        ) : null}
        <TabsContent value="usage" className="pt-4">
          <UsageTab id={apiKey.id} />
        </TabsContent>
        {limits ? (
          <TabsContent value="limits" className="pt-4">
            <LimitsTab id={apiKey.id} />
          </TabsContent>
        ) : null}
      </Tabs>
    </DialogContent>
  );
}

function UsageTab({ id }: { id: string }) {
  const [unit, setUnit] = useState("requests");
  const q = useQuery({
    queryKey: ["keys", "usage", id],
    queryFn: () => api.get<{ rows: UsageRow[]; totals: Totals; computers: UsageComputer[]; now: number }>(`/keys/${seg(id)}/usage`),
    refetchInterval: 15_000,
  });
  const series = useMemo(() => dailySeries(q.data?.rows ?? [], unit), [q.data, unit]);
  const chartSeries = useMemo(() => [{ label: unitLabel(unit), values: series.y }], [series, unit]);
  if (q.isLoading) return <Skeleton className="h-40" />;
  if (q.error) return <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const t = q.data!.totals;
  const tiles = ["requests", "tokens_in", "tokens_out"];
  const empty = (q.data!.rows.length ?? 0) === 0;
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        {(["day", "month"] as const).map((p) => (
          <div key={p} className="rounded-[3px] border border-line p-3">
            <div className="mb-2 text-[13px] font-medium">{p === "day" ? "Today" : "This month"}</div>
            <div className="grid gap-2 sm:grid-cols-3">
              {tiles.map((u) => (
                <Stat key={u} label={unitShort(u)} value={formatNumber(t[p]?.[u] ?? 0, 0)} />
              ))}
            </div>
          </div>
        ))}
      </div>
      {empty ? (
        <p className="text-[13px] text-muted">This key hasn't been used in the last 30 days.</p>
      ) : (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="text-[13px] font-medium">Last 30 days</div>
            <div className="w-full sm:w-56">
              <Select value={unit} onChange={setUnit} options={UNITS.filter((u) => u.value !== "cost").map((u) => ({ value: u.value, label: u.label }))} />
            </div>
          </div>
          <LineChart x={series.x} series={chartSeries} height={180} />
        </div>
      )}
      <ComputerBreakdown rows={q.data!.rows} computers={q.data!.computers} now={q.data!.now} unit={unit} description="How much each computer counted of the measure above, over the last 30 days." />
      <p className="text-xs text-faint">
        {q.data!.computers.length > 1 ? "Numbers from all your computers, added together. " : ""}Days are counted in UTC.
      </p>
    </div>
  );
}

function quotaSentence(q: Quota): string {
  const per = q.period === "day" ? "per day" : "per month";
  const what = q.unit === "cost" ? `${formatNumber(q.max)} of spend` : `${formatNumber(q.max, 0)} ${unitShort(q.unit)}`;
  return `At most ${what} ${per}${q.target ? `, counting only ${q.target}` : ""}.`;
}

function LimitsTab({ id }: { id: string }) {
  const admin = useCan("keys.admin");
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["keys", "limits", id], queryFn: () => api.get<Limits>(`/keys/${seg(id)}/limits`) });
  const [rpm, setRpm] = useState("");
  const [conc, setConc] = useState("");
  const [warn, setWarn] = useState("");
  const [quotas, setQuotas] = useState<Quota[]>([]);
  useEffect(() => {
    if (!q.data) return;
    setRpm(q.data.rpm ? String(q.data.rpm) : "");
    setConc(q.data.concurrent ? String(q.data.concurrent) : "");
    setWarn(q.data.warn_at ? String(Math.round(q.data.warn_at * 100)) : "");
    setQuotas(q.data.quotas ?? []);
  }, [q.data]);

  const save = useMutation({
    mutationFn: () => {
      if (quotas.some((x) => (x.unit === "cost" ? !(x.max > 0) : !(x.max >= 1)))) {
        throw new Error("Each quota needs a positive maximum (at least 1 for counts, or above 0 for spend).");
      }
      if (Number(warn) > 100) throw new Error("“Warn me at” is a percentage between 1 and 100.");
      return api.put(`/keys/${seg(id)}/limits`, {
        rpm: Math.max(0, Number(rpm) || 0),
        concurrent: Math.max(0, Number(conc) || 0),
        warn_at: warn ? Math.max(0, Number(warn)) / 100 : 0,
        quotas: quotas.map((x) => ({ ...x, target: x.target || undefined })),
      });
    },
    onSuccess: () => {
      toast.success("Limits saved");
      qc.invalidateQueries({ queryKey: ["keys", "limits", id] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  if (q.isLoading) return <Skeleton className="h-40" />;
  if (q.error) return <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const set = (i: number, p: Partial<Quota>) => setQuotas(quotas.map((x, j) => (j === i ? { ...x, ...p } : x)));
  const ro = !admin;

  return (
    <div className="space-y-5">
      <p className="text-[13px] leading-relaxed text-muted">
        Limits stop one key from using too much. When a limit is hit the app gets a polite “too many requests” answer until it resets. Empty means no limit. Limits count the use on all your computers together.
        {ro ? " Only an administrator can change limits." : ""}
      </p>
      <div className="grid gap-4 sm:grid-cols-3">
        <Field label="Requests per minute" htmlFor="l-rpm" help="How often it may call in any minute.">
          <Input id="l-rpm" type="number" min={0} disabled={ro} value={rpm} onChange={(e) => setRpm(e.target.value)} placeholder="No limit" />
        </Field>
        <Field label="At the same time" htmlFor="l-conc" help="How many requests may run at once.">
          <Input id="l-conc" type="number" min={0} disabled={ro} value={conc} onChange={(e) => setConc(e.target.value)} placeholder="No limit" />
        </Field>
        <Field label="Warn me at (%)" htmlFor="l-warn" help="Flag when a quota is this full.">
          <Input id="l-warn" type="number" min={0} max={100} disabled={ro} value={warn} onChange={(e) => setWarn(e.target.value)} placeholder="Off" />
        </Field>
      </div>

      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <div className="text-[13px] font-medium">Quotas</div>
          {!ro ? (
            <Button size="sm" variant="outline" onClick={() => setQuotas([...quotas, { unit: "tokens_out", period: "month", max: 1000000 }])}>
              <Plus /> Add quota
            </Button>
          ) : null}
        </div>
        {quotas.length === 0 ? <p className="text-[13px] text-muted">No quotas. This key can use as much as it likes.</p> : null}
        {quotas.map((x, i) => (
          <div key={i} className="space-y-2 rounded-[3px] border border-line p-3">
            <div className="grid gap-2 sm:grid-cols-[2fr_1.2fr_1fr_1.2fr_auto]">
              <Select disabled={ro} value={x.unit} onChange={(v) => set(i, { unit: v })} options={UNITS.map((u) => ({ value: u.value, label: u.label }))} />
              <Select
                disabled={ro}
                value={x.period}
                onChange={(v) => set(i, { period: v as Quota["period"] })}
                options={[
                  { value: "day", label: "Per day" },
                  { value: "month", label: "Per month" },
                ]}
              />
              <Input aria-label="Maximum" type="number" min={0} disabled={ro} value={x.max} onChange={(e) => set(i, { max: Number(e.target.value) })} />
              <Input aria-label="Only for models matching" disabled={ro} value={x.target ?? ""} onChange={(e) => set(i, { target: e.target.value })} placeholder="All models" />
              {!ro ? (
                <Button size="icon" variant="ghost" aria-label="Remove quota" onClick={() => setQuotas(quotas.filter((_, j) => j !== i))}>
                  <Trash2 />
                </Button>
              ) : null}
            </div>
            <p className="text-xs text-muted">{quotaSentence(x)}</p>
          </div>
        ))}
      </div>
      {!ro ? (
        <div className="flex justify-end">
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
            Save limits
          </Button>
        </div>
      ) : null}
    </div>
  );
}
