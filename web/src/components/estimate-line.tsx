import { Link } from "@tanstack/react-router";
import { money, speedSource, useEstimates, type Estimate } from "@/lib/costs";
import { useFeature } from "@/lib/features";
import { useComputers, useManaged } from "@/lib/managed";

/** What a model costs to run on a computer, from its speed and the computer's hourly cost. */
export function EstimateLine({ e, currency }: { e: Estimate; currency: string }) {
  if (e.per_million_out === undefined && e.per_million_in === undefined) {
    return <p className="text-xs text-muted">{e.reason ?? "No estimate yet."}</p>;
  }
  return (
    <div className="rounded-[3px] bg-accent-soft px-3 py-2 text-xs text-accent">
      <div>
        <strong className="font-semibold">Estimate on {e.computer_name}:</strong>{" "}
        {e.per_million_out !== undefined ? <>about {money(e.per_million_out, currency)} per 1M tokens written</> : null}
        {e.per_million_out !== undefined && e.per_million_in !== undefined ? ", " : null}
        {e.per_million_in !== undefined ? <>{money(e.per_million_in, currency)} per 1M tokens read</> : null}
        {e.per_million_cached !== undefined ? <>, reused (cached) tokens almost free</> : null}.
      </div>
      <div className="mt-0.5 text-accent/80">
        Speed: {e.pp_per_sec ? `${Math.round(e.pp_per_sec)} read` : "—"} / {e.tg_per_sec ? `${Math.round(e.tg_per_sec)} written` : "—"} tokens per second, {speedSource(e) || "unknown source"}. Assumes one request at a time; engines
        that batch requests cost less per token.
      </div>
    </div>
  );
}

/** The estimate for one model on the computer being managed (nothing when the cost feature is off). */
export function ModelCostLine({ model }: { model: string }) {
  const on = useFeature("costs");
  const m = useManaged();
  const { self } = useComputers();
  const computer = m.id || self?.id || "";
  const q = useEstimates({ model, computer }, on && !!computer);
  if (!on || !q.data) return null;
  const e = q.data.estimates[0];
  if (!e) return null;
  return (
    <div className="space-y-1">
      <EstimateLine e={e} currency={q.data.currency} />
      <p className="text-xs text-muted">
        To use it as this model's price, press “Use estimate” in{" "}
        <Link to="/settings" className="text-accent hover:underline">
          Settings → Pricing
        </Link>
        .
      </p>
    </div>
  );
}
