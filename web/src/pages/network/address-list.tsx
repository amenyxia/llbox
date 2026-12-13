import { useState } from "react";
import { ArrowDown, ArrowUp, Plus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import type { AddressSuggestion } from "./types";

/**
 * An ordered list of addresses to edit: add, remove, move up and down.
 * The first one is tried first. People can type a bare IP or name; the
 * server fills in the port.
 */
export function AddressList({
  value,
  onChange,
  suggestions = [],
  placeholder = "e.g. 192.168.1.20",
  label,
}: {
  value: string[];
  onChange: (v: string[]) => void;
  suggestions?: AddressSuggestion[];
  placeholder?: string;
  label: string;
}) {
  const [draft, setDraft] = useState("");
  const add = (a: string) => {
    const t = a.trim();
    if (t && !value.includes(t)) onChange([...value, t]);
  };
  const move = (i: number, d: number) => {
    const next = [...value];
    [next[i], next[i + d]] = [next[i + d]!, next[i]!];
    onChange(next);
  };
  const open = suggestions.filter((s) => !value.includes(s.address));
  return (
    <div className="space-y-3">
      {value.length ? (
        <ol className="space-y-1.5">
          {value.map((a, i) => (
            <li key={a} className="flex flex-wrap items-center gap-1.5 rounded-[3px] border border-line bg-surface px-2.5 py-1.5">
              <span className="w-4 shrink-0 text-center text-xs text-faint tabular">{i + 1}</span>
              <span className="min-w-0 flex-1 basis-36 font-mono text-[12.5px] break-all">{a}</span>
              {i === 0 && value.length > 1 ? <Badge tone="accent">tried first</Badge> : null}
              <Button size="icon-sm" variant="ghost" aria-label={`Move ${a} up`} disabled={i === 0} onClick={() => move(i, -1)}>
                <ArrowUp />
              </Button>
              <Button size="icon-sm" variant="ghost" aria-label={`Move ${a} down`} disabled={i === value.length - 1} onClick={() => move(i, 1)}>
                <ArrowDown />
              </Button>
              <Button size="icon-sm" variant="ghost" aria-label={`Remove ${a}`} onClick={() => onChange(value.filter((x) => x !== a))}>
                <X />
              </Button>
            </li>
          ))}
        </ol>
      ) : null}
      <form
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          add(draft);
          setDraft("");
        }}
      >
        <Input aria-label={label} value={draft} onChange={(e) => setDraft(e.target.value)} placeholder={placeholder} spellCheck={false} autoComplete="off" className="font-mono text-[12.5px]" />
        <Button type="submit" variant="outline" disabled={!draft.trim()}>
          <Plus /> Add
        </Button>
      </form>
      {open.length ? (
        <div className="space-y-1.5">
          <p className="text-xs text-muted">Found on this computer. Click to add.</p>
          <div className="flex flex-wrap gap-1.5">
            {open.map((s) => (
              <Button key={s.address} size="sm" variant="outline" className="max-w-full" onClick={() => add(s.address)}>
                <Plus className="shrink-0" /> <span className="max-w-full min-w-0 truncate font-mono text-[12px]">{s.address}</span>
                <span className="shrink-0 text-faint">{s.kind === "vpn" ? "VPN" : "home network"}</span>
              </Button>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}
