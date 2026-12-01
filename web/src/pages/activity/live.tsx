import { useEffect, useRef, useState } from "react";
import { Pause, Play, Radio, Trash2 } from "lucide-react";
import { onEvent } from "@/lib/events";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";

type Item = { n: number; at: Date; type: string; data: unknown };

type Obj = Record<string, unknown>;
const asObj = (d: unknown): Obj => (d && typeof d === "object" ? (d as Obj) : {});
const str = (v: unknown) => (typeof v === "string" ? v : "");

/** A sentence for an event; falls back to the raw event name. */
function describe(type: string, data: unknown): string {
  const d = asObj(data);
  switch (type) {
    case "task.updated":
      return `${str(d.title) || "A task"} — ${str(d.status) || "updated"}${typeof d.progress === "number" ? ` (${Math.round(d.progress * 100)}%)` : ""}`;
    case "task.log":
      return str(d.line) || "log line";
    case "instance.updated":
      return `${str(asObj(d.model).id) || str(d.install_id) || str(d.id) || "An instance"} is ${str(d.state) || "updated"}`;
    case "install.updated":
      return `${str(d.name) || str(d.id) || "An engine"} — ${str(d.status) || "updated"}`;
    case "install.removed":
      return `An engine was removed`;
    case "sched.plan":
      return `The scheduler made room for ${str(asObj(d.target).id) || "a model"}`;
    case "sched.idle":
      return `Unloaded ${str(d.id) || str(d.target) || "a model"} because it sat idle`;
    case "sched.load_failed":
      return `Couldn't load ${str(d.target) || "a model"}: ${str(d.error)}`;
    case "account.created":
      return `Account ${str(d.username)} was created`;
    case "account.updated":
      return `Account ${str(d.username)} was changed`;
    case "account.deleted":
      return `An account was deleted`;
    case "key.created":
      return `API key ${str(d.name)} was created`;
    default:
      return type;
  }
}

function tone(type: string) {
  if (type.endsWith("load_failed")) return "bad" as const;
  if (type.startsWith("task.")) return "accent" as const;
  if (type.startsWith("instance.") || type.startsWith("sched.")) return "ok" as const;
  if (type.startsWith("account.") || type.startsWith("key.")) return "warn" as const;
  return "neutral" as const;
}

const MAX = 300;

export function LivePanel() {
  const [items, setItems] = useState<Item[]>([]);
  const [paused, setPaused] = useState(false);
  const [logs, setLogs] = useState(false);
  const n = useRef(0);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const logsRef = useRef(logs);
  logsRef.current = logs;

  useEffect(() => {
    const off = onEvent((type, data) => {
      if (pausedRef.current || (type === "task.log" && !logsRef.current)) return;
      setItems((l) => [{ n: ++n.current, at: new Date(), type, data }, ...l].slice(0, MAX));
    });
    return () => void off();
  }, []);

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <span className="flex items-center gap-2 text-[13px] text-muted">
          <StatusDot tone={paused ? "neutral" : "ok"} pulse={!paused} />
          {paused ? "Paused" : "Listening for events"}
        </span>
        <Button size="sm" variant="outline" onClick={() => setPaused((p) => !p)}>
          {paused ? <Play /> : <Pause />} {paused ? "Resume" : "Pause"}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => setItems([])} disabled={!items.length}>
          <Trash2 /> Clear
        </Button>
        <label className="ml-auto flex items-center gap-2 text-[13px]">
          <Switch checked={logs} onChange={setLogs} label="Include task log lines" /> Include task log lines
        </label>
      </div>
      <Card>
        {items.length === 0 ? (
          <Empty icon={<Radio />} title="Nothing yet">
            Things that happen from now on — models loading, downloads moving, accounts changing — appear here as they happen.
          </Empty>
        ) : (
          <ul className="divide-y divide-line">
            {items.map((i) => (
              <li key={i.n} className="flex items-start gap-3 px-4 py-2.5 text-[13px]">
                <span className="w-16 shrink-0 pt-px text-xs text-faint tabular">{i.at.toLocaleTimeString()}</span>
                <Badge tone={tone(i.type)} className="hidden shrink-0 sm:inline-flex">
                  {i.type}
                </Badge>
                <span className="min-w-0 flex-1 break-words">{describe(i.type, i.data)}</span>
              </li>
            ))}
          </ul>
        )}
      </Card>
    </div>
  );
}
