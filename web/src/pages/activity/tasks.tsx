import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, ListChecks, Search, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { onEvent } from "@/lib/events";
import { useTasks } from "@/lib/queries";
import type { Task } from "@/lib/types";
import { copyText, formatDate, formatDuration, timeAgo } from "@/lib/utils";
import { Badge, type Tone } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm, Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Empty, Progress, Skeleton, Table } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";

const STATUS: Record<Task["status"], { label: string; tone: Tone }> = {
  running: { label: "Running", tone: "accent" },
  done: { label: "Done", tone: "ok" },
  failed: { label: "Failed", tone: "bad" },
  canceled: { label: "Canceled", tone: "neutral" },
  interrupted: { label: "Interrupted", tone: "warn" },
};

const KINDS: Record<string, string> = {
  install: "Install",
  update: "Update",
  download: "Download",
  action: "Action",
  build: "Build",
};
const kindLabel = (k: string) => KINDS[k] ?? k.replace(/[._-]/g, " ").replace(/^\w/, (c) => c.toUpperCase());

function duration(t: Task) {
  const end = t.ended ? new Date(t.ended).getTime() : Date.now();
  return formatDuration(end - new Date(t.started).getTime());
}

export function TasksPanel() {
  const [status, setStatus] = useState("all");
  const [kind, setKind] = useState("all");
  const [search, setSearch] = useState("");
  const [open, setOpen] = useState<Task | null>(null);
  const q = useTasks({ limit: 200 });
  const allTasks = q.data ?? [];
  const kinds = [...new Set(allTasks.map((t) => t.kind))].sort();
  const tasks = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return allTasks.filter((t) => {
      if (status !== "all" && t.status !== status) return false;
      if (kind !== "all" && t.kind !== kind) return false;
      if (needle) {
        const hay = `${t.title}\n${t.target ?? ""}\n${t.kind}\n${kindLabel(t.kind)}`.toLowerCase();
        if (!hay.includes(needle)) return false;
      }
      return true;
    });
  }, [allTasks, status, kind, search]);

  // keep the open dialog's task fresh from the list
  const current = open ? (allTasks.find((t) => t.id === open.id) ?? open) : null;

  return (
    <div className="space-y-3">
      <div className="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap sm:items-center">
        <div className="relative col-span-2 sm:min-w-48 sm:flex-1 sm:max-w-64">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted" />
          <Input
            aria-label="Search tasks"
            placeholder="Search tasks…"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="h-9 pr-8 pl-8 text-[13px]"
          />
          {search ? (
            <button
              type="button"
              aria-label="Clear task search"
              onClick={() => setSearch("")}
              className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
            >
              <X className="size-3.5" />
            </button>
          ) : null}
        </div>
        <div className="w-full sm:w-40">
          <Select
            aria-label="Status"
            value={status}
            onChange={setStatus}
            options={[{ value: "all", label: "Any status" }, ...Object.entries(STATUS).map(([value, s]) => ({ value, label: s.label }))]}
          />
        </div>
        <div className="w-full sm:w-40">
          <Select aria-label="Kind" value={kind} onChange={setKind} options={[{ value: "all", label: "Any kind" }, ...kinds.map((k) => ({ value: k, label: kindLabel(k) }))]} />
        </div>
      </div>
      <Card>
        {q.isLoading ? (
          <div className="space-y-2 p-4">
            <Skeleton className="h-9" />
            <Skeleton className="h-9" />
            <Skeleton className="h-9" />
          </div>
        ) : q.error ? (
          <Empty title="Couldn't load tasks">{errorMessage(q.error)}</Empty>
        ) : tasks.length === 0 ? (
          <Empty icon={<ListChecks />} title={allTasks.length === 0 ? "No tasks yet" : "No matching tasks"}>
            {allTasks.length === 0 ? "Installs, downloads, and jobs appear here." : "Try clearing the search, status, or kind filter."}
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <th>What</th>
                <th>Status</th>
                <th className="hidden sm:table-cell">Progress</th>
                <th className="hidden md:table-cell">Started</th>
                <th className="hidden sm:table-cell">Took</th>
              </tr>
            </thead>
            <tbody>
              {tasks.map((t) => (
                <tr key={t.id} className="cursor-pointer" onClick={() => setOpen(t)}>
                  <td className="max-w-[16rem]">
                    <button
                      type="button"
                      className="block max-w-full truncate text-left font-medium hover:underline"
                      onClick={(e) => {
                        e.stopPropagation();
                        setOpen(t);
                      }}
                    >
                      {t.title}
                    </button>
                    <div className="truncate text-xs text-muted">
                      {kindLabel(t.kind)}
                      {t.target ? ` · ${t.target}` : ""}
                      <span className="sm:hidden">
                        {" "}· {duration(t)}
                        {t.status === "running" && t.progress != null ? ` · ${Math.round(t.progress * 100)}%` : ""}
                      </span>
                    </div>
                  </td>
                  <td>
                    <Badge tone={STATUS[t.status]?.tone}>{STATUS[t.status]?.label ?? t.status}</Badge>
                  </td>
                  <td className="hidden w-40 sm:table-cell">
                    {t.status === "running" ? (
                      <div className="flex items-center gap-2">
                        <Progress value={t.progress} />
                        <span className="w-9 shrink-0 text-right text-xs text-muted tabular">{t.progress != null ? `${Math.round(t.progress * 100)}%` : ""}</span>
                      </div>
                    ) : (
                      <span className="block max-w-48 truncate text-xs text-muted">{t.error || t.step || ""}</span>
                    )}
                  </td>
                  <td className="hidden whitespace-nowrap text-muted md:table-cell">{timeAgo(t.started)}</td>
                  <td className="hidden whitespace-nowrap tabular sm:table-cell">{duration(t)}</td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)}>
        {current ? <TaskDialog task={current} /> : null}
      </Dialog>
    </div>
  );
}

function TaskDialog({ task }: { task: Task }) {
  const canCancel = useCan("installs.manage");
  const qc = useQueryClient();
  const [lines, setLines] = useState<string[]>([]);
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);
  const next = useRef(0);
  const busy = useRef(false);
  const box = useRef<HTMLPreElement>(null);
  const stick = useRef(true);
  const running = task.status === "running";

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    };
  }, []);

  const load = useRef(async () => {});
  load.current = async () => {
    if (busy.current) return;
    busy.current = true;
    try {
      const r = await api.get<{ lines: string[]; next: number }>(`/tasks/${seg(task.id)}/logs`, { from: next.current });
      if (r.lines.length) setLines((l) => [...l, ...r.lines]);
      next.current = r.next;
    } catch {
      /* log may not exist yet */
    } finally {
      busy.current = false;
    }
  };

  useEffect(() => {
    void load.current();
    const off = onEvent((type, data) => {
      if (type === "task.log" && (data as { id?: string } | undefined)?.id === task.id) void load.current();
    });
    return () => void off();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [task.id]);

  // one last fetch when the task ends, and a slow poll as a fallback
  useEffect(() => {
    if (!running) {
      void load.current();
      return;
    }
    const t = setInterval(() => void load.current(), 4000);
    return () => clearInterval(t);
  }, [running]);

  useEffect(() => {
    const el = box.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [lines]);

  const cancel = useMutation({
    mutationFn: () => api.post(`/tasks/${seg(task.id)}/cancel`),
    onSuccess: () => {
      toast.success("Cancel requested");
      qc.invalidateQueries({ queryKey: ["tasks"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const logText = lines.join("\n");
  const copyLog = async () => {
    if (!logText) return;
    if (await copyText(logText)) {
      setCopied(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(false), 1800);
    } else {
      toast.error("Couldn't copy task log");
    }
  };

  return (
    <DialogContent
      wide
      title={task.title}
      description={`${kindLabel(task.kind)}${task.target ? ` · ${task.target}` : ""} · started ${formatDate(task.started)}`}
      footer={
        running && canCancel ? (
          <Confirm
            trigger={<Button variant="danger">Cancel task</Button>}
            title="Cancel this task?"
            description="In-progress work may be discarded."
            confirmLabel="Cancel task"
            danger
            onConfirm={() => cancel.mutateAsync()}
          />
        ) : undefined
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <Badge tone={STATUS[task.status]?.tone}>{STATUS[task.status]?.label ?? task.status}</Badge>
            <span className="text-[13px] text-muted tabular">{duration(task)}</span>
            {task.step ? <span className="min-w-0 truncate text-[13px] text-muted">{task.step}</span> : null}
          </div>
          <Button size="sm" variant="outline" disabled={!logText} onClick={() => void copyLog()}>
            {copied ? <Check /> : <Copy />} {copied ? "Copied" : "Copy log"}
          </Button>
        </div>
        {running ? <Progress value={task.progress} /> : null}
        {task.error ? <p className="rounded-[3px] bg-bad-soft p-2.5 text-[13px] text-bad">{task.error}</p> : null}
        <pre
          ref={box}
          onScroll={(e) => {
            const el = e.currentTarget;
            stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
          }}
          className="h-72 overflow-auto rounded-[3px] border border-line bg-raised p-3 font-mono text-[12px] leading-relaxed whitespace-pre-wrap break-all"
        >
          {lines.length ? logText : <span className="text-faint">No log output yet.</span>}
        </pre>
      </div>
    </DialogContent>
  );
}
