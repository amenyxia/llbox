import { useState } from "react";
import { Plus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

/** Usage units the gateway counts, in plain words. */
export const UNITS: { value: string; label: string; short: string }[] = [
  { value: "requests", label: "Requests", short: "requests" },
  { value: "tokens_in", label: "Words read (new input tokens)", short: "input tokens" },
  { value: "tokens_cached", label: "Words reused from memory (cached input)", short: "cached input tokens" },
  { value: "tokens_out", label: "Words written (output tokens)", short: "output tokens" },
  { value: "images", label: "Images", short: "images" },
  { value: "audio_seconds", label: "Audio seconds", short: "audio seconds" },
  { value: "gpu_seconds", label: "Graphics-card seconds", short: "GPU seconds" },
  { value: "cost", label: "Spend (money)", short: "spend" },
];
export const unitLabel = (u: string) => UNITS.find((x) => x.value === u)?.label ?? u;
export const unitShort = (u: string) => UNITS.find((x) => x.value === u)?.short ?? u;

/** A list of text patterns with chips, an add box and optional suggestions. */
export function PatternInput({
  value,
  onChange,
  placeholder,
  suggestions = [],
  label,
}: {
  value: string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
  suggestions?: string[];
  label: string;
}) {
  const [text, setText] = useState("");
  const add = (s: string) => {
    const v = s.trim();
    if (v && !value.includes(v)) onChange([...value, v]);
    setText("");
  };
  const rest = suggestions.filter((s) => !value.includes(s));
  return (
    <div className="space-y-2">
      {value.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {value.map((v) => (
            <span key={v} className="inline-flex h-6 max-w-full items-center gap-1 rounded-[2px] bg-accent-soft pr-1 pl-2 text-[12.5px] text-accent">
              <span className="truncate">{v === "*" ? "Everything (*)" : v}</span>
              <button type="button" aria-label={`Remove ${v}`} className="grid size-4 place-items-center rounded-[2px] hover:bg-accent/15" onClick={() => onChange(value.filter((x) => x !== v))}>
                <X className="size-3" />
              </button>
            </span>
          ))}
        </div>
      ) : null}
      <div className="flex gap-2">
        <Input
          aria-label={label}
          value={text}
          placeholder={placeholder}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              add(text);
            }
          }}
        />
        <Button type="button" variant="outline" onClick={() => add(text)} disabled={!text.trim()}>
          <Plus /> Add
        </Button>
      </div>
      {rest.length > 0 ? (
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
          <span>Click to add:</span>
          {rest.map((s) => (
            <button key={s} type="button" onClick={() => add(s)} className="h-6 max-w-full truncate rounded-[2px] border border-line px-2 text-[12.5px] text-fg hover:bg-raised">
              {s === "*" ? "Everything (*)" : s}
            </button>
          ))}
        </div>
      ) : null}
    </div>
  );
}
