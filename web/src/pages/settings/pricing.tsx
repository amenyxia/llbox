import { useEffect, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Copy, Plus, Sparkles, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useEstimates, usePricing, type ComputerPricing, type Estimate, type Pricing } from "@/lib/costs";
import { useComputers } from "@/lib/managed";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { EstimateLine } from "@/components/estimate-line";
import { HourlyCostEditor } from "@/components/hourly-cost";
import { Field, Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { UNITS } from "@/pages/access/shared";

type Row = { pattern: string; prices: Record<string, string> };

const PRICED = UNITS.filter((u) => u.value !== "cost");
const TOKEN_UNITS = new Set(["tokens_in", "tokens_out", "tokens_cached"]);

const toRows = (m: ComputerPricing["models"]): Row[] =>
  Object.entries(m ?? {}).map(([pattern, u]) => ({ pattern, prices: Object.fromEntries(Object.entries(u).map(([k, v]) => [k, String(v)])) }));

/** Per-token price as typed → "per 1M tokens" for display. */
const perMillion = (v: string) => {
  const n = Number(v);
  return v && Number.isFinite(n) ? String(Number((n * 1e6).toPrecision(6))) : "";
};
/** A per-million estimate as the per-token price the table stores. */
const perToken = (permillion: number) => String(Number((permillion / 1e6).toPrecision(6)));

type Computer = { id: string; name: string; prefix?: string; online: boolean; worker: boolean; self: boolean };

export function PricingPanel() {
  const can = useCan("settings.manage");
  const qc = useQueryClient();
  const pricing = usePricing();
  const est = useEstimates();
  const { self, linked } = useComputers();
  const computers: Computer[] = useMemo(
    () => [
      ...(self ? [{ id: self.id, name: self.name, prefix: linked.length ? self.prefix : undefined, online: true, worker: false, self: true }] : []),
      ...linked.map((c) => ({ id: c.id, name: c.name, prefix: c.prefix, online: c.online, worker: c.role === "worker", self: false })),
    ],
    [self, linked],
  );
  const [currency, setCurrency] = useState("$");
  const [baseCurrency, setBaseCurrency] = useState<string | null>(null);
  useEffect(() => {
    if (!pricing.data) return;
    if (baseCurrency === null || currency === baseCurrency) {
      setCurrency(pricing.data.currency);
      setBaseCurrency(pricing.data.currency);
    }
  }, [pricing.data, baseCurrency, currency]);
  const saveCurrency = useMutation({
    mutationFn: () => api.put("/gateway/pricing", { currency }),
    onSuccess: () => {
      setBaseCurrency(currency);
      toast.success("Currency saved");
      void qc.invalidateQueries({ queryKey: ["pricing"] });
      void qc.invalidateQueries({ queryKey: ["costs"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Pricing"
          description="Optional. Each computer has its own prices and its own hourly cost. Put a price on usage to see what each key or model would cost, and to set spending caps on keys. Nothing is charged: it's bookkeeping."
        />
        <CardBody className="space-y-3 text-[13px] leading-relaxed text-muted">
          <p>Prices are shared by all your computers: change them on any one and the others follow, and saving one computer's prices never overwrites another's. The same model can cost differently on two computers, and a request is priced by the computer that did the work.</p>
          <p>
            Each row names a model (or a pattern like <code className="font-mono">qwen*</code>) and a price for <strong>one single unit</strong>. The most specific match wins. Words read and written are counted as{" "}
            <em>tokens</em> (roughly ¾ of a word). Prices are per single token, so 2 per million tokens is 0.000002; the “per 1M” helper under each token price shows the friendlier number. Words the engine had already
            worked out for an earlier request (<em>cached</em>) are counted and priced on their own.
          </p>
          <Field label="Money symbol or code" htmlFor="currency" help="Used everywhere prices and costs are shown, by all your computers.">
            <div className="flex flex-wrap items-center gap-2">
              <Input id="currency" value={currency} disabled={!can} maxLength={8} onChange={(e) => setCurrency(e.target.value)} placeholder="$" className="w-36" />
              {can ? (
                <Button variant="outline" size="md" disabled={currency === pricing.data?.currency} loading={saveCurrency.isPending} onClick={() => saveCurrency.mutate()}>
                  Save
                </Button>
              ) : null}
            </div>
          </Field>
        </CardBody>
      </Card>
      {pricing.isLoading ? <Skeleton className="h-40" /> : null}
      {pricing.error ? <p className="text-[13px] text-bad">{errorMessage(pricing.error)}</p> : null}
      {pricing.data
        ? computers.map((c) => (
            <ComputerSection key={c.id} computer={c} all={computers} pricing={pricing.data} estimates={est.data?.estimates ?? []} can={can} />
          ))
        : null}
      {est.data ? <p className="text-xs text-faint">{est.data.note}</p> : null}
    </div>
  );
}

function ComputerSection({ computer, all, pricing, estimates, can }: { computer: Computer; all: Computer[]; pricing: Pricing; estimates: Estimate[]; can: boolean }) {
  const qc = useQueryClient();
  const mine = pricing.computers[computer.id];
  const [rows, setRows] = useState<Row[]>(() => toRows(mine?.models));
  const [dirty, setDirty] = useState(false);
  useEffect(() => {
    if (!dirty) setRows(toRows(mine?.models));
  }, [mine?.models, dirty]);

  const edit = (next: Row[]) => {
    setRows(next);
    setDirty(true);
  };
  const upd = (i: number, f: (r: Row) => Row) => edit(rows.map((r, j) => (j === i ? f(r) : r)));

  const save = useMutation({
    mutationFn: () => {
      const models: Record<string, Record<string, number>> = {};
      for (const r of rows) {
        const p = r.pattern.trim();
        if (!p) continue;
        models[p] = Object.fromEntries(Object.entries(r.prices).filter(([, v]) => v !== "" && Number(v) >= 0).map(([k, v]) => [k, Number(v)]));
      }
      // Each computer's prices are a record of their own: saving this one never touches the others'.
      return api.put(`/gateway/pricing/computers/${seg(computer.id)}`, { ...(mine?.hourly ? { hourly: mine.hourly } : {}), models });
    },
    onSuccess: () => {
      toast.success(`Prices for ${computer.name} saved`);
      setDirty(false);
      for (const k of ["pricing", "features", "costs"]) void qc.invalidateQueries({ queryKey: [k] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const estFor = (pattern: string) => estimates.find((e) => e.computer === computer.id && e.model === pattern.trim());
  const useEstimate = (i: number, e: Estimate) =>
    upd(i, (r) => {
      const prices = { ...r.prices };
      if (e.per_million_in !== undefined) prices.tokens_in = perToken(e.per_million_in);
      if (e.per_million_out !== undefined) prices.tokens_out = perToken(e.per_million_out);
      if (e.per_million_cached !== undefined) prices.tokens_cached = perToken(e.per_million_cached);
      return { ...r, prices };
    });
  const others = all.filter((c) => c.id !== computer.id && (pricing.computers[c.id]?.models && Object.keys(pricing.computers[c.id]!.models!).length > 0));
  const copyFrom = (id: string) => {
    edit(toRows(pricing.computers[id]?.models));
    toast.message(`Copied the prices from ${all.find((c) => c.id === id)?.name ?? "that computer"}. Save to keep them.`);
  };

  return (
    <Card>
      <CardHeader
        icon={<StatusDot tone={computer.online ? "ok" : "neutral"} />}
        title={
          <span className="flex flex-wrap items-center gap-2">
            {computer.name}
            {computer.self ? <Badge tone="accent">this computer</Badge> : null}
            {computer.worker ? <Badge>worker</Badge> : null}
            {computer.prefix ? <Badge>{computer.prefix}:</Badge> : null}
            {computer.self ? null : <Badge tone={computer.online ? "ok" : "neutral"}>{computer.online ? "online" : "offline"}</Badge>}
          </span>
        }
        description="What it costs to run, and what each model on it costs per unit."
      />
      <CardBody className="space-y-4">
        <div className="rounded-[3px] border border-line p-3">
          <div className="mb-2 text-[13px] font-medium">Hourly cost</div>
          <HourlyCostEditor computer={computer.id} name={computer.name} current={mine?.hourly} currency={pricing.currency} canEdit={can} />
        </div>
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-[13px] font-medium">Model prices</div>
            {can && others.length ? (
              <div className="flex items-center gap-2">
                <Copy className="size-4 text-muted" />
                <Select
                  aria-label={`Copy prices to ${computer.name} from another computer`}
                  className="h-8 w-56"
                  value=""
                  placeholder="Copy prices from…"
                  onChange={copyFrom}
                  options={others.map((c) => ({ value: c.id, label: c.name }))}
                />
              </div>
            ) : null}
          </div>
          {rows.map((r, i) => {
            const e = estFor(r.pattern);
            return (
              <div key={i} className="space-y-3 rounded-[3px] border border-line p-3">
                <div className="flex items-center gap-2">
                  <Input aria-label="Model pattern" disabled={!can} value={r.pattern} onChange={(ev) => upd(i, (x) => ({ ...x, pattern: ev.target.value }))} placeholder="Model name or pattern, e.g. qwen* or *" />
                  {can ? (
                    <>
                      <Button size="sm" variant="outline" disabled={!e || e.per_million_out === undefined && e.per_million_in === undefined} title={e ? undefined : "Type an exact model name that has run on this computer to get an estimate"} onClick={() => e && useEstimate(i, e)}>
                        <Sparkles /> Use estimate
                      </Button>
                      <Button size="icon" variant="ghost" aria-label="Remove row" onClick={() => edit(rows.filter((_, j) => j !== i))}>
                        <Trash2 />
                      </Button>
                    </>
                  ) : null}
                </div>
                {e ? <EstimateLine e={e} currency={pricing.currency} /> : null}
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  {PRICED.map((u) => (
                    <div key={u.value} className="space-y-1">
                      <label className="text-xs text-muted" htmlFor={`p-${computer.id}-${i}-${u.value}`}>
                        {u.label}
                      </label>
                      <Input
                        id={`p-${computer.id}-${i}-${u.value}`}
                        type="number"
                        min={0}
                        step="any"
                        disabled={!can}
                        value={r.prices[u.value] ?? ""}
                        placeholder="0"
                        onChange={(ev) => upd(i, (x) => ({ ...x, prices: { ...x.prices, [u.value]: ev.target.value } }))}
                      />
                      {TOKEN_UNITS.has(u.value) && r.prices[u.value] ? <p className="text-xs text-faint">= {perMillion(r.prices[u.value]!)} per 1M tokens</p> : null}
                    </div>
                  ))}
                </div>
              </div>
            );
          })}
          {rows.length === 0 ? <p className="text-[13px] text-muted">No prices set for {computer.name}. Everything it does counts as free.</p> : null}
          {can ? (
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" size="sm" onClick={() => edit([...rows, { pattern: "*", prices: {} }])}>
                <Plus /> Add price row
              </Button>
              <Button variant="primary" size="sm" loading={save.isPending} disabled={!dirty} onClick={() => save.mutate()}>
                Save prices for {computer.name}
              </Button>
            </div>
          ) : (
            <p className="text-xs text-muted">Only people who can change settings can edit prices.</p>
          )}
        </div>
      </CardBody>
    </Card>
  );
}
