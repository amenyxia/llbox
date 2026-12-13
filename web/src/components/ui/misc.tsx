import type { HTMLAttributes, ReactNode } from "react";
import { Loader2 } from "lucide-react";
import { cn } from "@/lib/utils";

export function Skeleton({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("animate-pulse rounded-[3px] bg-raised", className)} {...rest} />;
}

export function Spinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-4 animate-spin text-muted", className)} />;
}

/** A friendly empty state: icon, one line of what's missing, and what to do. */
export function Empty({ icon, title, children, action, className }: { icon?: ReactNode; title: ReactNode; children?: ReactNode; action?: ReactNode; className?: string }) {
  return (
    <div className={cn("flex flex-col items-center justify-center rounded-[3px] border border-dashed border-line bg-surface/60 px-6 py-14 text-center", className)}>
      {icon ? <div className="mb-3 rounded-[3px] border border-line bg-raised p-2.5 text-muted [&_svg]:size-5">{icon}</div> : null}
      <p className="font-medium">{title}</p>
      {children ? <p className="mt-1 max-w-md text-[13px] leading-relaxed text-muted">{children}</p> : null}
      {action ? <div className="mt-4">{action}</div> : null}
    </div>
  );
}

/** Page title row. */
export function PageHeader({ title, description, actions }: { title: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-end justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-[22px] leading-tight font-semibold tracking-[-0.025em]">{title}</h1>
        {description ? <p className="mt-1 text-[13px] text-muted">{description}</p> : null}
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-2">{actions}</div> : null}
    </div>
  );
}

export function Progress({
  value,
  className,
  tone = "accent",
  label,
}: {
  value: number | null | undefined;
  className?: string;
  tone?: "accent" | "ok" | "warn" | "bad";
  label?: string;
}) {
  const v = value == null ? null : Math.max(0, Math.min(1, value));
  const c = { accent: "bg-accent", ok: "bg-ok", warn: "bg-warn", bad: "bg-bad" }[tone];
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={v == null ? undefined : Math.round(v * 100)}
      className={cn("h-1.5 w-full overflow-hidden rounded-[2px] bg-raised", className)}
    >
      {v == null ? (
        <div className={cn("h-full w-1/3 animate-pulse rounded-[2px]", c)} />
      ) : (
        <div className={cn("h-full rounded-[2px] transition-[width] duration-300", c)} style={{ width: `${v * 100}%` }} />
      )}
    </div>
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return (
    <kbd className="inline-flex h-5 min-w-5 items-center justify-center rounded-[3px] border border-line bg-raised px-1 font-mono text-[11px] text-muted">
      {children}
    </kbd>
  );
}

/** A label/value pair for detail lists. */
export function Stat({ label, value, hint, className }: { label: ReactNode; value: ReactNode; hint?: ReactNode; className?: string }) {
  return (
    <div className={cn("min-w-0", className)}>
      <div className="text-xs text-muted">{label}</div>
      <div className="mt-0.5 truncate text-lg font-semibold tracking-[-0.02em] tabular">{value}</div>
      {hint ? <div className="truncate text-xs text-faint">{hint}</div> : null}
    </div>
  );
}

/** Table styling for plain <table>s. */
export function Table({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={cn("w-full max-w-full overflow-x-auto", className)}>
      <table className="w-full border-collapse text-left text-[13px] [&_td]:border-t [&_td]:border-line [&_td]:px-3 [&_td]:py-2.5 [&_th]:whitespace-nowrap [&_th]:px-3 [&_th]:py-2 [&_th]:text-xs [&_th]:font-medium [&_th]:text-muted [&_tr:hover_td]:bg-raised/50">
        {children}
      </table>
    </div>
  );
}

/** Monospace block with optional max height (logs, YAML, JSON). */
export function Code({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <pre className={cn("overflow-auto rounded-[3px] border border-line bg-raised p-3 font-mono text-[12px] leading-relaxed whitespace-pre-wrap break-all", className)}>
      {children}
    </pre>
  );
}
