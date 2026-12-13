import { AlertTriangle, ArrowRight, CheckCircle2, Info } from "lucide-react";
import { formatBytes } from "@/lib/utils";
import type { Plan } from "@/lib/types";
import { cn } from "@/lib/utils";

/** "gpu0" → "GPU 0", "ram" → "System memory". */
export function resourceLabel(key: string): string {
  const m = /^gpu(\d+)$/.exec(key);
  if (m) return `GPU ${m[1]} memory`;
  if (key === "ram") return "System memory (RAM)";
  return key;
}

function Bar({ label, cap, used, need }: { label: string; cap: number; used: number; need: number }) {
  const total = Math.max(cap, used + need, 1);
  const over = used + need > cap;
  return (
    <div className="space-y-1">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 text-xs">
        <span className="font-medium text-fg">{label}</span>
        <span className={cn("tabular", over ? "text-bad" : "text-muted")}>
          {formatBytes(used + need)} of {formatBytes(cap)} in use after loading
        </span>
      </div>
      <div className="relative flex h-2.5 w-full overflow-hidden rounded-[2px] bg-raised">
        <div className="h-full bg-line-strong" style={{ width: `${(used / total) * 100}%` }} title="Already in use" />
        <div className={cn("h-full", over ? "bg-bad" : "bg-accent")} style={{ width: `${(need / total) * 100}%` }} title="This model" />
        {over ? <div className="absolute inset-y-0 w-px bg-fg/60" style={{ left: `${(cap / total) * 100}%` }} /> : null}
      </div>
      <div className="flex flex-wrap gap-x-3 gap-y-1 text-[11px] text-faint">
        <span className="flex items-center gap-1">
          <i className="inline-block size-2 rounded-[2px] bg-line-strong" /> already in use ({formatBytes(used)})
        </span>
        <span className="flex items-center gap-1">
          <i className={cn("inline-block size-2 rounded-[2px]", over ? "bg-bad" : "bg-accent")} /> this model ({formatBytes(need)})
        </span>
      </div>
    </div>
  );
}

/** A friendly explanation of a scheduler dry-run. */
export function PlanView({ plan }: { plan: Plan }) {
  const claims = plan.target.claims ?? {};
  const cap = plan.capacity ?? {};
  const used = plan.used_after ?? {};
  const keys = Array.from(new Set([...Object.keys(claims), ...Object.keys(cap)])).filter((k) => (claims[k] ?? 0) > 0 || (used[k] ?? 0) > 0);
  return (
    <div className="space-y-4">
      <div
        className={cn(
          "flex items-start gap-2.5 rounded-[3px] px-3 py-2.5 text-[13px] leading-relaxed",
          plan.already_loaded ? "bg-ok-soft text-ok" : plan.fits ? "bg-accent-soft text-accent" : "bg-warn-soft text-warn",
        )}
      >
        {plan.fits ? <CheckCircle2 className="mt-0.5 size-4 shrink-0" /> : <AlertTriangle className="mt-0.5 size-4 shrink-0" />}
        <div>
          <p className="font-medium">
            {plan.already_loaded
              ? "Already loaded: nothing to do."
              : plan.fits
                ? "This model fits."
                : "This model doesn't fit in the memory that's available."}
          </p>
          {plan.summary ? <p className="mt-0.5 opacity-90">{plan.summary}</p> : null}
        </div>
      </div>

      {plan.evict.length > 0 ? (
        <div>
          <h4 className="mb-1.5 text-[13px] font-semibold">To make room, llbox will</h4>
          <ul className="space-y-1.5">
            {plan.evict.map((e) => (
              <li key={e.id} className="flex items-start gap-2 text-[13px]">
                <ArrowRight className="mt-0.5 size-3.5 shrink-0 text-muted" />
                <span>
                  <span className="font-medium">{e.via === "free" ? "Free the memory of" : "Stop"}</span>{" "}
                  <span className="font-mono text-[12px]">{e.id}</span>
                  {e.reason ? <span className="text-muted"> — {e.reason}</span> : null}
                </span>
              </li>
            ))}
          </ul>
        </div>
      ) : !plan.already_loaded ? (
        <p className="text-[13px] text-muted">Nothing else needs to be stopped.</p>
      ) : null}

      {keys.length > 0 ? (
        <div className="space-y-3">
          <h4 className="text-[13px] font-semibold">Memory</h4>
          {keys.map((k) => (
            <Bar key={k} label={resourceLabel(k)} cap={cap[k] ?? 0} used={used[k] ?? 0} need={claims[k] ?? 0} />
          ))}
          <p className="text-xs text-muted">These are estimates; the real use depends on context size and other settings.</p>
        </div>
      ) : null}

      {plan.notes.length > 0 ? (
        <ul className="space-y-1">
          {plan.notes.map((n, i) => (
            <li key={i} className="flex items-start gap-2 text-xs text-muted">
              <Info className="mt-0.5 size-3.5 shrink-0" /> {n}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
