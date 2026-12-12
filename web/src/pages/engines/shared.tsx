import { useEffect, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { onEvent } from "@/lib/events";
import { useInstances, useSystem } from "@/lib/queries";
import type { Install, Instance, SystemInfo, Task } from "@/lib/types";
import { Badge, StatusDot, type Tone } from "@/components/ui/badge";
import { Progress } from "@/components/ui/misc";
import { cn } from "@/lib/utils";

export type MountRoute = { name: string; install: string; ui: string; websocket: boolean };
export type Routes = { models: { model: string; install: string }[]; mounts: MountRoute[] };

export const useRoutes = (enabled = true) =>
  useQuery({ enabled, queryKey: ["routes"], queryFn: () => api.get<Routes>("/routes"), refetchInterval: 30_000 });

export const useInstall = (id: string) =>
  useQuery({
    queryKey: ["install", id],
    queryFn: () => api.get<Install & { lock?: InstallLock }>(`/installs/${seg(id)}`),
    refetchInterval: (q) => (q.state.data?.status === "installing" || q.state.data?.status === "updating" ? 4000 : false),
  });

export type InstallLock = {
  recipe_hash?: string;
  git?: { repo: string; ref: string; commit: string };
  release?: { repo: string; tag: string; assets?: { name: string }[] };
  binary?: string;
  at?: string;
};

/** Instances belonging to one install. */
export function useInstallInstances(install: string) {
  const q = useInstances();
  return { ...q, data: (q.data ?? []).filter((x) => x.install_id === install) };
}

export const instancePath = (id: string) => id.split("/").map(seg).join("/");

// eslint-disable-next-line no-control-regex
const ANSI_RE = /\x1b\[[0-9;]*[A-Za-z]/g;

/** Remove ANSI color/control sequences from log text. */
export const stripAnsi = (s: string) => s.replace(ANSI_RE, "");

/** Start, restart, and stop mutations for service/engine instances. */
export function useServiceActions() {
  const qc = useQueryClient();
  const start = useMutation({
    mutationFn: (installId: string) => api.post(`/installs/${seg(installId)}/start`),
    onSuccess: () => {
      toast.success("Starting…");
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const restart = useMutation({
    mutationFn: (instanceId: string) => api.post(`/instances/${instancePath(instanceId)}/restart`),
    onSuccess: () => {
      toast.success("Restarting…");
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const stop = useMutation({
    mutationFn: (instanceId: string) => api.post(`/instances/${instancePath(instanceId)}/stop`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["instances"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  return { start, restart, stop };
}

export function installTone(status: string): { tone: Tone; label: string; busy: boolean } {
  switch (status) {
    case "ready":
      return { tone: "ok", label: "Ready", busy: false };
    case "installing":
      return { tone: "accent", label: "Installing", busy: true };
    case "updating":
      return { tone: "accent", label: "Updating", busy: true };
    case "failed":
      return { tone: "bad", label: "Failed", busy: false };
    default:
      return { tone: "neutral", label: status, busy: false };
  }
}

export function InstallStatus({ status }: { status: string }) {
  const s = installTone(status);
  return (
    <Badge tone={s.tone}>
      <StatusDot tone={s.tone} pulse={s.busy} /> {s.label}
    </Badge>
  );
}

export function instanceTone(x: Instance): { tone: Tone; label: string } {
  if (x.state === "ready") return { tone: "ok", label: x.freed ? "Memory freed" : "Running" };
  if (x.state === "starting") return { tone: "accent", label: "Starting" };
  if (x.state === "stopping") return { tone: "warn", label: "Stopping" };
  if (x.state === "failed") return { tone: "bad", label: "Failed" };
  return { tone: "neutral", label: "Stopped" };
}

export const useTask = (id?: string) =>
  useQuery({
    queryKey: ["task", id ?? ""],
    enabled: !!id,
    queryFn: () => api.get<Task>(`/tasks/${seg(id!)}`),
    refetchInterval: (q) => (q.state.data?.status === "running" ? 3000 : false),
  });

/** Task progress bar with its current step. */
export function TaskProgress({ taskId, task, fallbackLabel = "Working…" }: { taskId?: string; task?: Task; fallbackLabel?: string }) {
  const fetched = useTask(task ? undefined : taskId).data;
  const t = task ?? fetched;
  if (!t) return null;
  const running = t.status === "running";
  return (
    <div className="space-y-1.5">
      <div className="flex items-baseline justify-between gap-3 text-[13px]">
        <span className="min-w-0 truncate">{running ? t.step || fallbackLabel : taskEnd(t)}</span>
        {running && t.progress != null ? <span className="tabular text-muted">{Math.round(t.progress * 100)}%</span> : null}
      </div>
      <Progress value={running ? (t.progress ?? null) : t.status === "done" ? 1 : 0} tone={t.status === "done" ? "ok" : t.status === "running" ? "accent" : "bad"} />
    </div>
  );
}

function taskEnd(t: Task) {
  if (t.status === "done") return "Finished";
  if (t.status === "failed") return t.error ? `Failed: ${t.error}` : "Failed";
  if (t.status === "canceled") return "Canceled";
  return "Interrupted";
}

/** Live task log: fetches what exists, then keeps up while the task runs. */
export function TaskLog({ taskId, height = "max-h-72" }: { taskId: string; height?: string }) {
  const [lines, setLines] = useState<string[]>([]);
  const next = useRef(0);
  const task = useTask(taskId).data;
  const running = task?.status === "running";
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setLines([]);
    next.current = 0;
  }, [taskId]);

  useEffect(() => {
    let stop = false;
    let inFlight = false;
    const pull = async () => {
      if (inFlight) return;
      inFlight = true;
      try {
        const r = await api.get<{ lines: string[]; next: number }>(`/tasks/${seg(taskId)}/logs`, { from: next.current });
        if (stop) return;
        if (r.lines.length) setLines((l) => [...l, ...r.lines].slice(-2000));
        next.current = r.next;
      } catch {
        /* the log may not exist yet */
      } finally {
        inFlight = false;
      }
    };
    void pull();
    const off = onEvent((type, data) => {
      if (type !== "task.log") return;
      const d = data as { task_id?: string; id?: string } | undefined;
      if (d && (d.task_id || d.id) && d.task_id !== taskId && d.id !== taskId) return;
      void pull();
    });
    const timer = running ? setInterval(pull, 2500) : undefined;
    return () => {
      stop = true;
      off();
      if (timer) clearInterval(timer);
    };
  }, [taskId, running]);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 64;
    if (nearBottom) el.scrollTop = el.scrollHeight;
  }, [lines]);

  return (
    <div ref={box} className={cn("min-h-16 overflow-auto rounded-[3px] border border-line bg-raised p-3", height)}>
      <pre className="font-mono text-[12px] leading-relaxed whitespace-pre-wrap break-all">
        {lines.length ? lines.join("\n") : <span className="text-muted">{running ? "Waiting for output…" : "No log."}</span>}
      </pre>
    </div>
  );
}

/** Where the gateway can be reached from this browser. */
export function useGateway(): { origin: string; localOnly: boolean; host: string; baseDomain?: string; bound: boolean } {
  const canSystem = useCan("system.read");
  const sys = useSystem(canSystem).data as SystemInfo | undefined;
  const addr = sys?.listen.gateway ?? "";
  const i = addr.lastIndexOf(":");
  let host = i >= 0 ? addr.slice(0, i).replace(/^\[|\]$/g, "") : addr;
  const port = i >= 0 ? addr.slice(i + 1) : "";
  const localOnly = host === "127.0.0.1" || host === "localhost" || host === "::1";
  if (host === "" || host === "0.0.0.0" || host === "::") host = window.location.hostname;
  const h = host.includes(":") ? `[${host}]` : host;
  const proto = localOnly ? "http:" : window.location.protocol;
  // A worker has no gateway: its apps are opened through your own computers.
  return { origin: `${proto}//${h}${port ? `:${port}` : ""}`, localOnly, host, baseDomain: sys?.base_domain, bound: addr !== "" || !sys };
}

export function mountUrl(m: MountRoute, gw: { origin: string; baseDomain?: string; bound?: boolean }): string | null {
  if (gw.bound === false) return null;
  if (m.ui === "prefix") return `${gw.origin}/${m.name}/`;
  if (m.ui === "subdomain" && gw.baseDomain) {
    const u = new URL(gw.origin);
    return `${u.protocol}//${m.name}.${gw.baseDomain}${u.port ? `:${u.port}` : ""}/`;
  }
  return null;
}

export function Section({ title, children }: { title: ReactNode; children: ReactNode }) {
  return (
    <section className="space-y-2.5">
      <h2 className="text-[12px] font-semibold tracking-wide text-muted uppercase">{title}</h2>
      {children}
    </section>
  );
}
