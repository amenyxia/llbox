import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/misc";
import { UNITS } from "@/pages/access/shared";

type Pricing = Record<string, Record<string, number>>;
type Row = { pattern: string; prices: Record<string, string> };

const PRICED = UNITS.filter((u) => u.value !== "cost");
const TOKEN_UNITS = new Set(["tokens_in", "tokens_out"]);

const toRows = (p: Pricing): Row[] =>
  Object.entries(p).map(([pattern, u]) => ({ pattern, prices: Object.fromEntries(Object.entries(u).map(([k, v]) => [k, String(v)])) }));

/** Per-token price as typed → "per 1M tokens" for display. */
const perMillion = (v: string) => {
  const n = Number(v);
  return v && Number.isFinite(n) ? String(Number((n * 1e6).toPrecision(6))) : "";
};

export function PricingPanel() {
  const can = useCan("settings.manage");
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["pricing"], queryFn: async () => (await api.get<{ pricing: Pricing }>("/gateway/pricing")).pricing });
  const [rows, setRows] = useState<Row[]>([]);
  useEffect(() => {
    if (q.data) setRows(toRows(q.data));
  }, [q.data]);

  const save = useMutation({
    mutationFn: () => {
      const pricing: Pricing = {};
      for (const r of rows) {
        const p = r.pattern.trim();
        if (!p) continue;
        pricing[p] = Object.fromEntries(Object.entries(r.prices).filter(([, v]) => v !== "" && Number(v) >= 0).map(([k, v]) => [k, Number(v)]));
      }
      return api.put("/gateway/pricing", { pricing });
    },
    onSuccess: () => {
      toast.success("Pricing saved");
      qc.invalidateQueries({ queryKey: ["pricing"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const upd = (i: number, f: (r: Row) => Row) => setRows(rows.map((r, j) => (j === i ? f(r) : r)));

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Pricing"
          description="Optional. Put a price on usage to see what each key or model would cost, and to set spending caps on keys. Nothing is charged — it's just bookkeeping."
        />
        <CardBody className="space-y-1 text-[13px] leading-relaxed text-muted">
          <p>Prices are shared by all your computers: change them on any one and the others follow.</p>
          <p>
            Each row names a model (or a pattern like <code className="font-mono">qwen*</code>) and a price for <strong>one single unit</strong>. The most specific match wins.
          </p>
          <p>
            Units: words read and written are counted as <em>tokens</em> (roughly ¾ of a word). Prices are per single token, so $2 per million tokens is 0.000002. Type it
            either way — the “per 1M” helper under each token price shows the friendlier number.
          </p>
        </CardBody>
      </Card>
      {q.isLoading ? <Skeleton className="h-40" /> : null}
      {q.error ? <p className="text-[13px] text-bad">{errorMessage(q.error)}</p> : null}
      {rows.map((r, i) => (
        <Card key={i}>
          <CardBody className="space-y-3 pt-4">
            <div className="flex items-center gap-2">
              <Input aria-label="Model pattern" disabled={!can} value={r.pattern} onChange={(e) => upd(i, (x) => ({ ...x, pattern: e.target.value }))} placeholder="Model name or pattern, e.g. qwen* or *" />
              {can ? (
                <Button size="icon" variant="ghost" aria-label="Remove row" onClick={() => setRows(rows.filter((_, j) => j !== i))}>
                  <Trash2 />
                </Button>
              ) : null}
            </div>
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              {PRICED.map((u) => (
                <div key={u.value} className="space-y-1">
                  <label className="text-xs text-muted" htmlFor={`p-${i}-${u.value}`}>
                    {u.label}
                  </label>
                  <Input
                    id={`p-${i}-${u.value}`}
                    type="number"
                    min={0}
                    step="any"
                    disabled={!can}
                    value={r.prices[u.value] ?? ""}
                    placeholder="0"
                    onChange={(e) => upd(i, (x) => ({ ...x, prices: { ...x.prices, [u.value]: e.target.value } }))}
                  />
                  {TOKEN_UNITS.has(u.value) && r.prices[u.value] ? <p className="text-xs text-faint">= {perMillion(r.prices[u.value]!)} per 1M tokens</p> : null}
                </div>
              ))}
            </div>
          </CardBody>
        </Card>
      ))}
      {q.data && rows.length === 0 ? <p className="text-[13px] text-muted">No prices set. Everything counts as free.</p> : null}
      {can ? (
        <div className="flex gap-2">
          <Button variant="outline" onClick={() => setRows([...rows, { pattern: "*", prices: {} }])}>
            <Plus /> Add price row
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
            Save pricing
          </Button>
        </div>
      ) : (
        <p className="text-xs text-muted">Only people who can change settings can edit prices.</p>
      )}
    </div>
  );
}
