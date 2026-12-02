import { useMemo } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Boxes, Cpu, Download, Gauge, ListChecks, MemoryStick, Play, Server, Store } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { useComputers } from "@/lib/managed";
import { usePref } from "@/lib/prefs";
import { Select } from "@/components/ui/select";
import { isLive, useSystem, useTasks } from "@/lib/queries";
import type { Hardware, Install, Instance, Model, SchedulerState, Stat } from "@/lib/types";
import { formatBytes, formatDuration, formatNumber, timeAgo } from "@/lib/utils";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Empty, PageHeader, Progress, Skeleton, Stat as StatBox } from "@/components/ui/misc";
import { RestoreNotice } from "@/components/restore-notice";
import { PanelView, type PanelDef } from "@/pages/engines/panels";

function greeting(): string {
  const h = new Date().getHours();
  return h < 5 ? "Hello" : h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening";
}

/** "gpu0" → "Graphics card 0 (RTX 4090)"; "ram" → "System memory". */
function resourceLabel(name: string, hw?: Hardware): string {
  if (name === "ram") return "System memory (RAM)";
  const m = /^gpu(\d+)$/.exec(name);
  if (m) {
    const g = hw?.gpus.find((x) => x.index === Number(m[1]));
    return g ? `Graphics card ${m[1]} — ${g.name}` : `Graphics card ${m[1]}`;
  }
  return name;
}

const toneFor = (frac: number) => (frac >= 0.92 ? "bad" : frac >= 0.75 ? "warn" : "accent");

function MemoryCard({ s, hw }: { s: SchedulerState; hw?: Hardware }) {
  const names = Object.keys(s.capacity).sort();
  const live = s.loaded.filter((l) => !l.freed);
  return (
    <Card>
      <CardHeader
        icon={<MemoryStick />}
        title="Memory"
        description="Models live in your graphics card or system memory while they are loaded. When it fills up, llbox unloads something to make room."
      />
      <CardBody className="space-y-5">
        {names.length === 0 ? (
          <p className="text-[13px] text-muted">No memory information yet.</p>
        ) : (
          names.map((n) => {
            const cap = s.capacity[n] ?? 0;
            const used = s.used[n] ?? 0;
            const reserve = s.reserve[n] ?? 0;
            const frac = cap > 0 ? used / cap : 0;
            const holders = live
              .map((l) => ({ id: l.model_id ?? l.install_id, bytes: l.claims?.[n] ?? 0 }))
              .filter((x) => x.bytes > 0)
              .sort((a, b) => b.bytes - a.bytes);
            return (
              <div key={n} className="space-y-2">
                <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                  <div className="text-[13px] font-medium">{resourceLabel(n, hw)}</div>
                  <div className="text-[13px] text-muted tabular">
                    {formatBytes(used)} of {formatBytes(cap)} in use · {formatBytes(Math.max(0, cap - used))} free
                  </div>
                </div>
                <Progress value={frac} tone={toneFor(frac)} className="h-2" />
                {reserve > 0 ? <p className="text-xs text-faint">{formatBytes(reserve)} is kept free on purpose (set in Settings).</p> : null}
                {holders.length > 0 ? (
                  <ul className="space-y-1 text-[13px]">
                    {holders.map((h) => (
                      <li key={h.id} className="flex items-center justify-between gap-3">
                        <span className="min-w-0 truncate text-muted">{h.id}</span>
                        <span className="shrink-0 tabular">{formatBytes(h.bytes)}</span>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-xs text-faint">Nothing is using it right now.</p>
                )}
              </div>
            );
          })
        )}
      </CardBody>
    </Card>
  );
}

function stateBadge(state: Instance["state"]) {
  switch (state) {
    case "ready":
      return <Badge tone="ok">Ready</Badge>;
    case "starting":
      return <Badge tone="warn">Starting…</Badge>;
    case "stopping":
      return <Badge>Stopping…</Badge>;
    case "failed":
      return <Badge tone="bad">Failed</Badge>;
    default:
      return <Badge>Stopped</Badge>;
  }
}

function RunningCard({ instances }: { instances: Instance[] }) {
  const canLoad = useCan("models.load");
  const qc = useQueryClient();
  const stop = useMutation({
    mutationFn: (id: string) => api.post(`/instances/${id.split("/").map(seg).join("/")}/stop`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["instances"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Card>
      <CardHeader icon={<Play />} title="What's running" description="Loaded models and apps. They answer requests right away." />
      <CardBody>
        {instances.length === 0 ? (
          <p className="text-[13px] text-muted">Nothing is loaded. Models load automatically when someone uses them, or you can load one yourself.</p>
        ) : (
          <ul className="divide-y divide-line">
            {instances.map((x) => (
              <li key={x.id} className="flex items-center gap-3 py-2.5">
                <StatusDot tone={x.state === "ready" ? "ok" : "warn"} pulse={x.state === "starting"} />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[13.5px] font-medium">{x.model?.id ?? x.install_id}</div>
                  <div className="text-xs text-muted">
                    {x.kind === "service" ? "App" : "Model"} · started {timeAgo(x.started)}
                  </div>
                </div>
                {stateBadge(x.state)}
                {canLoad ? (
                  <Confirm
                    trigger={<Button size="sm" variant="outline">Unload</Button>}
                    title={`Unload ${x.model?.id ?? x.install_id}?`}
                    description="It stops answering requests and frees its memory. It loads again the next time someone asks for it."
                    confirmLabel="Unload"
                    onConfirm={() => stop.mutateAsync(x.id)}
                  />
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </CardBody>
    </Card>
  );
}

type GroupStats = {
  computers: { id: string; name: string; role: string }[];
  targets: { target: string; requests: number; errors: number; gen_per_sec: number; prompt_per_sec: number; ttft_ms: number; computers: { computer: string; name: string; requests: number }[] }[];
};

/** Speed numbers from every computer's hourly summaries (this computer's live hour included). */
function GroupSpeedCard() {
  const { self, linked } = useComputers();
  const [saved, setComputer] = usePref<string>("home.computer", "all");
  // A computer that has gone away (or isn't known yet) shows everyone's numbers.
  const computer = saved === "all" || saved === self?.id || linked.some((c) => c.id === saved) ? saved : "all";
  const q = useQuery({
    queryKey: ["status", "group-stats", computer],
    queryFn: () => api.get<GroupStats>("/stats/requests", { hours: 24, computer }),
    refetchInterval: 30_000,
  });
  const options = [
    { value: "all", label: "All computers" },
    ...(self ? [{ value: self.id, label: `${self.name} (this computer)` }] : []),
    ...linked.map((c) => ({ value: c.id, label: c.name })),
  ];
  const rows = (q.data?.targets ?? []).filter((t) => t.requests > 0);
  return (
    <Card>
      <CardHeader
        icon={<Gauge />}
        title="How fast are your models?"
        description="Averages over the last 24 hours. Higher words-per-second is faster; lower wait is better."
        actions={<div className="w-44 sm:w-56"><Select value={computer} onChange={setComputer} options={options} /></div>}
      />
      <CardBody>
        {rows.length === 0 ? (
          <p className="text-[13px] text-muted">Nothing to show for this choice yet. A computer's numbers for the current hour appear once the hour is over.</p>
        ) : (
          <div className="grid gap-3 sm:grid-cols-2">
            {rows.map((t) => (
              <div key={t.target} className="rounded-xl border border-line p-3">
                <div className="truncate text-[13.5px] font-medium">{t.target}</div>
                <div className="mt-2 grid grid-cols-3 gap-2">
                  <StatBox label="Writing" value={t.gen_per_sec ? formatNumber(t.gen_per_sec, 1) : "—"} hint="tokens/sec" />
                  <StatBox label="Reading" value={t.prompt_per_sec ? formatNumber(t.prompt_per_sec, 0) : "—"} hint="tokens/sec" />
                  <StatBox label="First word" value={t.ttft_ms ? formatDuration(t.ttft_ms) : "—"} hint="wait" />
                </div>
                <div className="mt-2 text-xs text-faint">
                  {formatNumber(t.requests, 0)} requests{t.errors ? ` · ${formatNumber(t.errors, 0)} failed` : ""}
                  {computer === "all" && t.computers.length > 1 ? ` · on ${t.computers.map((c) => c.name).join(", ")}` : ""}
                </div>
              </div>
            ))}
          </div>
        )}
      </CardBody>
    </Card>
  );
}

function SpeedCard() {
  const { linked } = useComputers();
  if (linked.length > 0) return <GroupSpeedCard />;
  return <LocalSpeedCard />;
}

function LocalSpeedCard() {
  const q = useQuery({
    queryKey: ["status", "metrics"],
    queryFn: async () => (await api.get<{ targets: Stat[] }>("/metrics")).targets,
    refetchInterval: 20_000,
  });
  const rows = (q.data ?? []).filter((t) => t.requests > 0);
  if (rows.length === 0) return null;
  return (
    <Card>
      <CardHeader
        icon={<Gauge />}
        title="How fast are your models?"
        description="Averages from recent requests. Higher words-per-second is faster; lower wait is better."
      />
      <CardBody>
        <div className="grid gap-3 sm:grid-cols-2">
          {rows.map((t) => (
            <div key={t.target} className="rounded-xl border border-line p-3">
              <div className="truncate text-[13.5px] font-medium">{t.target}</div>
              <div className="mt-2 grid grid-cols-3 gap-2">
                <StatBox label="Writing" value={t.gen_per_sec ? formatNumber(t.gen_per_sec, 1) : "—"} hint="tokens/sec" />
                <StatBox label="Reading" value={t.prompt_per_sec ? formatNumber(t.prompt_per_sec, 0) : "—"} hint="tokens/sec" />
                <StatBox label="First word" value={t.ttft_ms ? formatDuration(t.ttft_ms) : "—"} hint="wait" />
              </div>
              <div className="mt-2 text-xs text-faint">
                {formatNumber(t.requests, 0)} requests{t.errors ? ` · ${formatNumber(t.errors, 0)} failed` : ""} · last {timeAgo(t.last)}
              </div>
            </div>
          ))}
        </div>
      </CardBody>
    </Card>
  );
}

function TasksCard() {
  const tasks = useTasks({ status: "running", limit: 20 });
  const list = tasks.data ?? [];
  if (list.length === 0) return null;
  return (
    <Card>
      <CardHeader
        icon={<ListChecks />}
        title="In progress"
        description="Downloads, installs and other long jobs."
        actions={
          <Link to="/activity" className="text-[13px] text-accent hover:underline">
            See all
          </Link>
        }
      />
      <CardBody className="space-y-3">
        {list.map((t) => (
          <div key={t.id} className="space-y-1.5">
            <div className="flex items-baseline justify-between gap-3">
              <span className="min-w-0 truncate text-[13.5px] font-medium">{t.title}</span>
              <span className="shrink-0 text-xs text-muted tabular">{t.progress != null ? `${Math.round(t.progress * 100)}%` : t.step || "working…"}</span>
            </div>
            <Progress value={t.progress} />
            {t.step && t.progress != null ? <div className="truncate text-xs text-faint">{t.step}</div> : null}
          </div>
        ))}
      </CardBody>
    </Card>
  );
}

function HardwareCard({ hw }: { hw: Hardware }) {
  return (
    <Card>
      <CardHeader icon={<Cpu />} title="This machine" description="What llbox has to work with." />
      <CardBody className="space-y-3 text-[13px]">
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
          <dt className="text-muted">Graphics</dt>
          <dd className="min-w-0">
            {hw.gpus.length === 0 ? (
              <span className="text-muted">No graphics card found. Models will run on the processor, which is slower.</span>
            ) : (
              hw.gpus.map((g) => (
                <div key={g.index} className="truncate">
                  {g.name} <span className="text-muted tabular">· {formatBytes(g.vram)}{g.unified ? " shared" : ""}</span>
                </div>
              ))
            )}
          </dd>
          <dt className="text-muted">Memory</dt>
          <dd className="tabular">{formatBytes(hw.ram)}</dd>
          <dt className="text-muted">Processor</dt>
          <dd className="min-w-0 truncate">
            {hw.cpu.model} <span className="text-muted">· {hw.cpu.threads} threads</span>
          </dd>
          <dt className="text-muted">Free disk</dt>
          <dd className="tabular">{formatBytes(hw.disk_free)}</dd>
        </dl>
        {hw.warnings?.length ? (
          <ul className="space-y-1 rounded-lg bg-warn-soft p-2.5 text-warn">
            {hw.warnings.map((w) => (
              <li key={w}>{w}</li>
            ))}
          </ul>
        ) : null}
      </CardBody>
    </Card>
  );
}

type HomePanel = { install: string; panel: PanelDef };

function PinnedPanels() {
  const can = useCan("installs.read");
  const q = useQuery({
    queryKey: ["home", "panels"],
    queryFn: async () => (await api.get<{ panels: HomePanel[] }>("/home/panels")).panels,
    enabled: can,
  });
  const panels = q.data ?? [];
  if (panels.length === 0) return null;
  return (
    <section className="space-y-3">
      <h2 className="text-[13px] font-medium text-muted">Pinned</h2>
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {panels.map((p) => (
          <Card key={`${p.install}/${p.panel.id}`} className={p.panel.size === "full" ? "md:col-span-2 xl:col-span-3" : p.panel.size === "wide" ? "xl:col-span-2" : ""}>
            <CardHeader title={p.panel.title} description={p.install} />
            <CardBody>
              <PanelView install={p.install} panel={p.panel} />
            </CardBody>
          </Card>
        ))}
      </div>
    </section>
  );
}

function GetStarted({ hasEngine, hasModel }: { hasEngine: boolean; hasModel: boolean }) {
  const steps = [
    { to: "/engines", icon: <Cpu />, title: "Install an engine", text: "An engine is the program that runs models. Pick one and llbox sets it up for this machine.", cap: "installs.manage", done: hasEngine },
    { to: "/models", icon: <Download />, title: "Download a model", text: "Search for a model, pick a size that fits, and download it.", cap: "models.edit", done: hasModel },
    { to: "/models", icon: <Play />, title: "Load a model", text: "Load it and try it out with a test prompt.", cap: "models.load", done: false },
    { to: "/catalog", icon: <Store />, title: "Browse the catalog", text: "Apps and engines you can add with one click.", cap: "installs.read", done: false },
  ];
  return (
    <Card>
      <CardHeader title="Get started" description="This node is empty. Here is the quickest way to get a model answering questions." />
      <CardBody>
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          {steps.map((s, i) => (
            <Link key={i} to={s.to} className="group rounded-xl border border-line p-3.5 transition-colors hover:border-accent/50 hover:bg-raised">
              <div className="mb-2 flex items-center gap-2 text-accent [&_svg]:size-4">
                {s.icon}
                {s.done ? <Badge tone="ok">Done</Badge> : null}
              </div>
              <div className="text-[13.5px] font-medium">{s.title}</div>
              <p className="mt-0.5 text-[13px] leading-relaxed text-muted">{s.text}</p>
            </Link>
          ))}
        </div>
      </CardBody>
    </Card>
  );
}

export function HomePage() {
  const { me } = useMe();
  const sys = useSystem();
  const canModels = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const canSystem = useCan("system.read");
  // Same query keys as the shared hooks, but only asked for when the account may read them.
  const sched = useQuery({ queryKey: ["scheduler"], queryFn: () => api.get<SchedulerState>("/scheduler"), refetchInterval: 15_000, enabled: canModels });
  const instances = useQuery({
    queryKey: ["instances"],
    queryFn: async () => (await api.get<{ instances: Instance[] }>("/instances")).instances,
    refetchInterval: 15_000,
    enabled: canModels,
  });
  const hw = useQuery({ queryKey: ["status", "hardware"], queryFn: () => api.get<Hardware>("/system/hardware"), staleTime: 5 * 60_000, enabled: canSystem });
  const installs = useQuery({ queryKey: ["installs"], queryFn: async () => (await api.get<{ installs: Install[] }>("/installs")).installs, enabled: canInstalls });
  const models = useQuery({ queryKey: ["models", ""], queryFn: async () => (await api.get<{ models: Model[] }>("/models")).models, enabled: canModels });

  const live = useMemo(() => (instances.data ?? []).filter(isLive), [instances.data]);
  const name = me.account?.username ?? me.key?.name ?? "";
  const loading = (canModels && sched.isLoading) || (canInstalls && installs.isLoading);
  const empty = canInstalls && !installs.isLoading && (installs.data?.length ?? 0) === 0;
  const noModels = canModels && !models.isLoading && (models.data?.length ?? 0) === 0;

  return (
    <div className="space-y-6">
      <PageHeader
        title={`${greeting()}${name ? `, ${name}` : ""}`}
        description={
          <>
            <Server className="mr-1 inline size-3.5 align-[-2px]" />
            {sys.data ? (
              <>
                {sys.data.node} is up and running
                {sys.data.uptime_seconds ? ` · online for ${formatDuration(sys.data.uptime_seconds * 1000)}` : ""}
              </>
            ) : (
              "Checking in on your node…"
            )}
          </>
        }
      />

      <RestoreNotice />

      {loading ? (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <Skeleton className="h-56" />
          <Skeleton className="h-56" />
        </div>
      ) : null}

      {empty || (noModels && live.length === 0) ? <GetStarted hasEngine={!empty} hasModel={!noModels} /> : null}

      <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-2">
        <div className="space-y-4">
          {canModels && sched.data ? <MemoryCard s={sched.data} hw={hw.data} /> : null}
          {canModels ? <SpeedCard /> : null}
        </div>
        <div className="space-y-4">
          {canModels ? <RunningCard instances={live} /> : null}
          {canInstalls ? <TasksCard /> : null}
          {hw.data ? <HardwareCard hw={hw.data} /> : null}
        </div>
      </div>

      <PinnedPanels />

      {!canModels && !canInstalls ? (
        <Empty icon={<Boxes />} title="Welcome">Your account can't see models or engines. Ask the node owner for more access.</Empty>
      ) : null}
    </div>
  );
}
