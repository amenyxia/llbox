import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronRight, Pause, Play, Radio, Search, Trash2, X } from "lucide-react";
import { onEvent } from "@/lib/events";
import { useFeature } from "@/lib/features";
import { cn } from "@/lib/utils";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Empty } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Switch } from "@/components/ui/switch";

type Item = { n: number; at: Date; type: string; data: unknown };
type EventCategory = "all" | "models" | "tasks" | "mesh" | "system";

const CATEGORY_OPTIONS: readonly { value: EventCategory; label: string }[] = [
  { value: "all", label: "All" },
  { value: "models", label: "Models" },
  { value: "tasks", label: "Tasks" },
  { value: "mesh", label: "Mesh" },
  { value: "system", label: "System" },
];

type Obj = Record<string, unknown>;
const asObj = (d: unknown): Obj => (d && typeof d === "object" ? (d as Obj) : {});
const str = (v: unknown) => (typeof v === "string" ? v : "");

function categoryOf(type: string): Exclude<EventCategory, "all"> {
  if (type.startsWith("task.")) return "tasks";
  if (type.startsWith("mesh.")) return "mesh";
  if (
    type.startsWith("instance.") ||
    type.startsWith("models.") ||
    type.startsWith("sched.") ||
    type.startsWith("library.")
  ) {
    return "models";
  }
  return "system";
}

function formatPayload(data: unknown): string {
  if (data === undefined) return "null";
  try {
    return JSON.stringify(data, null, 2);
  } catch {
    return String(data);
  }
}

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
  const linking = useFeature("linking");
  const [items, setItems] = useState<Item[]>([]);
  const [paused, setPaused] = useState(false);
  const [logs, setLogs] = useState(false);
  const [category, setCategory] = useState<EventCategory>("all");
  const [search, setSearch] = useState("");
  const [expanded, setExpanded] = useState<Set<number>>(() => new Set());
  const n = useRef(0);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const logsRef = useRef(logs);
  logsRef.current = logs;

  const categoryOptions = useMemo(
    () => (linking ? CATEGORY_OPTIONS : CATEGORY_OPTIONS.filter((o) => o.value !== "mesh")),
    [linking],
  );
  const activeCategory: EventCategory = !linking && category === "mesh" ? "all" : category;

  useEffect(() => {
    const off = onEvent((type, data) => {
      if (pausedRef.current || (type === "task.log" && !logsRef.current)) return;
      setItems((l) => [{ n: ++n.current, at: new Date(), type, data }, ...l].slice(0, MAX));
    });
    return () => void off();
  }, []);

  const filtered = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return items.filter((item) => {
      if (activeCategory !== "all" && categoryOf(item.type) !== activeCategory) return false;
      if (!needle) return true;
      const summary = describe(item.type, item.data).toLowerCase();
      if (item.type.toLowerCase().includes(needle) || summary.includes(needle)) return true;
      return formatPayload(item.data).toLowerCase().includes(needle);
    });
  }, [items, activeCategory, search]);

  const toggleRow = (id: number) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const clearAll = () => {
    setItems([]);
    setExpanded(new Set());
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <span className="flex items-center gap-2 text-[13px] text-muted">
          <StatusDot tone={paused ? "neutral" : "ok"} />
          {paused ? "Paused" : "Listening for events"}
        </span>
        <Button size="sm" variant="outline" onClick={() => setPaused((p) => !p)}>
          {paused ? <Play /> : <Pause />} {paused ? "Resume" : "Pause"}
        </Button>
        <Button size="sm" variant="ghost" onClick={clearAll} disabled={!items.length}>
          <Trash2 /> Clear
        </Button>
        <label className="flex items-center gap-2 text-[13px] sm:ml-auto">
          <Switch checked={logs} onChange={setLogs} label="Include task log lines" /> Include task log lines
        </label>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <SegmentedControl label="Event type" value={activeCategory} onChange={setCategory} options={categoryOptions} />
        <div className="relative min-w-[200px] flex-1 sm:max-w-xs">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted" />
          <Input
            aria-label="Search live events"
            placeholder="Search events…"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="h-8 pr-8 pl-8 text-[13px]"
          />
          {search ? (
            <button
              type="button"
              aria-label="Clear event search"
              onClick={() => setSearch("")}
              className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
            >
              <X className="size-3.5" />
            </button>
          ) : null}
        </div>
      </div>
      <Card>
        {items.length === 0 ? (
          <Empty icon={<Radio />} title="No events yet">
            New events stream here as they happen.
          </Empty>
        ) : filtered.length === 0 ? (
          <Empty icon={<Radio />} title="No matching events">
            Try clearing the event type or search filter.
          </Empty>
        ) : (
          <ul className="divide-y divide-line">
            {filtered.map((i) => {
              const isOpen = expanded.has(i.n);
              return (
                <li key={i.n}>
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => toggleRow(i.n)}
                    className="flex w-full items-start gap-2.5 px-4 py-2.5 text-left text-[13px] transition-colors hover:bg-raised/50"
                  >
                    <ChevronRight className={cn("mt-0.5 size-3.5 shrink-0 text-muted transition-transform", isOpen && "rotate-90")} />
                    <span className="shrink-0 whitespace-nowrap pt-px text-xs text-faint tabular">{i.at.toLocaleTimeString()}</span>
                    <Badge tone={tone(i.type)} className="hidden shrink-0 sm:inline-flex">
                      {i.type}
                    </Badge>
                    <span className="min-w-0 flex-1 break-words">{describe(i.type, i.data)}</span>
                  </button>
                  {isOpen ? (
                    <div className="border-t border-line bg-raised/35 px-4 py-2.5">
                      <pre className="max-h-64 overflow-auto rounded-[2px] border border-line bg-surface p-2.5 font-mono text-[11.5px] leading-relaxed whitespace-pre-wrap break-all text-fg">
                        {formatPayload(i.data)}
                      </pre>
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        )}
      </Card>
    </div>
  );
}
