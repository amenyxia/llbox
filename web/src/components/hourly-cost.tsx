import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { busyRate, money, type Hourly } from "@/lib/costs";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Field, Input } from "@/components/ui/input";
import { SegmentedControl } from "@/components/ui/segmented";

const num = (v: string) => (v.trim() === "" ? undefined : Number(v));
const str = (n: number | undefined) => (n === undefined ? "" : String(n));

/**
 * What one computer costs per hour: a price you pay, or the electricity your
 * own hardware uses. The same data is edited on the Pricing page and on the
 * computer's card in Network.
 */
export function HourlyCostEditor({
  computer,
  name,
  current,
  currency,
  canEdit,
  compact,
}: {
  computer: string;
  name: string;
  current?: Hourly;
  currency: string;
  canEdit: boolean;
  compact?: boolean;
}) {
  const qc = useQueryClient();
  const [kind, setKind] = useState<Hourly["kind"]>(current?.kind ?? "rent");
  const [perHour, setPerHour] = useState(str(current?.per_hour));
  const [busy, setBusy] = useState(str(current?.watts_busy));
  const [idle, setIdle] = useState(str(current?.watts_idle));
  const [kwh, setKwh] = useState(str(current?.kwh_price));
  const [dirty, setDirty] = useState(false);
  const currentKey = JSON.stringify(current ?? null);
  const prevKey = useRef(currentKey);
  useEffect(() => {
    if (currentKey === prevKey.current) return;
    prevKey.current = currentKey;
    if (!dirty) {
      setKind(current?.kind ?? "rent");
      setPerHour(str(current?.per_hour));
      setBusy(str(current?.watts_busy));
      setIdle(str(current?.watts_idle));
      setKwh(str(current?.kwh_price));
    }
  }, [currentKey, current, dirty]);

  const draft: Hourly = kind === "rent" ? { kind, per_hour: num(perHour) ?? 0 } : { kind, watts_busy: num(busy) ?? 0, watts_idle: num(idle), kwh_price: num(kwh) ?? 0 };
  const bad = [draft.per_hour, draft.watts_busy, draft.watts_idle, draft.kwh_price].some((v) => v !== undefined && !(v >= 0));
  const save = useMutation({
    mutationFn: (h: Hourly | null) => api.put(`/costs/computers/${seg(computer)}/hourly`, h ?? {}),
    onSuccess: (_, h) => {
      setDirty(false);
      toast.success(h ? `Saved what ${name} costs per hour` : `Removed the hourly cost of ${name}`);
      for (const k of ["pricing", "costs", "features"]) void qc.invalidateQueries({ queryKey: [k] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const id = `hc-${computer}`;
  const rate = busyRate(draft);

  return (
    <div className="space-y-3">
      <SegmentedControl
        label={`How ${name} is paid for`}
        value={kind}
        disabled={!canEdit}
        onChange={(k) => {
          setKind(k);
          setDirty(true);
        }}
        options={[
          { value: "rent", label: "I pay per hour" },
          { value: "own", label: "My own hardware" },
        ]}
      />
      {kind === "rent" ? (
        <Field label={`Price per hour (${currency})`} htmlFor={`${id}-rent`} help="What the provider charges for this computer for one hour, whether you use it or not.">
          <Input id={`${id}-rent`} type="number" min={0} step="any" disabled={!canEdit} value={perHour} onChange={(e) => { setPerHour(e.target.value); setDirty(true); }} placeholder="e.g. 0.50" className="max-w-48" />
        </Field>
      ) : (
        <div className={cn("grid gap-3", compact ? "sm:grid-cols-1" : "sm:grid-cols-3")}>
          <Field label="Watts while working" htmlFor={`${id}-w`} help="How much power it draws when a model is running. Check the plug or the card's spec.">
            <Input id={`${id}-w`} type="number" min={0} step="any" disabled={!canEdit} value={busy} onChange={(e) => { setBusy(e.target.value); setDirty(true); }} placeholder="e.g. 450" />
          </Field>
          <Field label="Watts when idle (optional)" htmlFor={`${id}-i`} help="Power it draws while waiting. Leave empty to ignore.">
            <Input id={`${id}-i`} type="number" min={0} step="any" disabled={!canEdit} value={idle} onChange={(e) => { setIdle(e.target.value); setDirty(true); }} placeholder="e.g. 60" />
          </Field>
          <Field label={`Electricity price per kWh (${currency})`} htmlFor={`${id}-k`} help="From your power bill.">
            <Input id={`${id}-k`} type="number" min={0} step="any" disabled={!canEdit} value={kwh} onChange={(e) => { setKwh(e.target.value); setDirty(true); }} placeholder="e.g. 0.30" />
          </Field>
        </div>
      )}
      <p className="text-[13px] text-muted">
        {rate > 0 ? (
          <>
            ≈ <strong className="font-semibold text-fg tabular">{money(rate, currency)}</strong> for each hour {name} spends working.
          </>
        ) : (
          "No hourly cost set, so no cost estimate for this computer."
        )}
      </p>
      {canEdit ? (
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" size="sm" loading={save.isPending} disabled={bad} onClick={() => save.mutate(rate > 0 || (draft.watts_idle ?? 0) > 0 ? draft : null)}>
            Save hourly cost
          </Button>
          {current ? (
            <Button variant="ghost" size="sm" disabled={save.isPending} onClick={() => save.mutate(null)}>
              Remove
            </Button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
