import { cn } from "@/lib/utils";

export type FeaturesChoice = "basic" | "advanced";

/**
 * Basic or Advanced for a new account: Basic hides the optional features
 * (costs, limits, linking computers, …); Advanced shows them all. It can be
 * changed any time in Settings → Your features.
 */
export function FeaturesChoiceField({ value, onChange }: { value: FeaturesChoice; onChange: (v: FeaturesChoice) => void }) {
  return (
    <div className="space-y-1.5">
      <div className="text-[13px] font-medium">What to show</div>
      <div role="group" aria-label="What to show" className="grid w-full grid-cols-2 rounded-[3px] border border-line bg-surface p-0.5">
        {(
          [
            ["basic", "Just the basics"],
            ["advanced", "Advanced features too"],
          ] as const
        ).map(([k, label]) => (
          <button
            key={k}
            type="button"
            aria-pressed={value === k}
            onClick={() => onChange(k)}
            className={cn("min-h-8 py-1 text-center leading-tight rounded-[2px] px-3 text-[13px] font-medium", value === k ? "bg-raised text-fg" : "text-muted hover:text-fg")}
          >
            {label}
          </button>
        ))}
      </div>
      <p className="text-xs leading-relaxed text-muted">
        {value === "basic"
          ? "Hides the things most people never need. You can turn any of them on later in Settings → Your features."
          : "Shows everything: costs, limits, linking computers, workers and more. You can turn any of them off later in Settings → Your features."}
      </p>
    </div>
  );
}
