import { useMemo } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity, Boxes, Cpu, Download, ExternalLink, Gauge, Layers, ListChecks, MemoryStick, Play, RotateCw, Server, Square, Store,
} from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useComputers } from "@/lib/managed";
import { usePref } from "@/lib/prefs";
import { Select } from "@/components/ui/select";
import { isLive, useHardware, useInstances, useInstalls, useModels, useScheduler, useSystem, useTasks, useTelemetry } from "@/lib/queries";
import type { Hardware, Install, Instance, SchedulerState, Stat } from "@/lib/types";
import { cn, formatBytes, formatDuration, formatNumber, timeAgo } from "@/lib/utils";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Empty, Progress, Skeleton, Stat as StatBox } from "@/components/ui/misc";
import { RestoreNotice } from "@/components/restore-notice";
import { PanelView, type PanelDef } from "@/pages/engines/panels";
import { InstallStatus, instanceTone, mountUrl, useGateway, useRoutes, useServiceActions } from "@/pages/engines/shared";
import { ClusterStrip } from "./cluster-strip";
import { TelemetryStrip } from "./telemetry-strip";

function resourceLabel(name: string, hw?: Hardware): string {
  if (name === "ram") return "System memory";
  const m = /^gpu(\d+)$/.exec(name);
  if (m) {
    const g = hw?.gpus.find((x) => x.index === Number(m[1]));
    return g ? `GPU ${m[1]} (${g.name})` : `GPU ${m[1]}`;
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
        title="Scheduler budget"
      />
      <CardBody>
        {names.length === 0 ? (
          <p className="text-[13px] text-muted">No memory budget data yet.</p>
        ) : (
          <div className="divide-y divide-line">
            {names.map((n) => {
              const cap = s.capacity[n] ?? 0;
              const used = s.used[n] ?? 0;
              const reserve = s.reserve[n] ?? 0;
              const frac = cap > 0 ? used / cap : 0;
              const holders = live
                .map((l) => ({ id: l.model_id ?? l.install_id, bytes: l.claims?.[n] ?? 0 }))
                .filter((x) => x.bytes > 0)
                .sort((a, b) => b.bytes - a.bytes);
              return (
                <div key={n} className="space-y-1.5 py-3 first:pt-0 last:pb-0">
                  <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                    <div className="text-[13px] font-medium">{resourceLabel(n, hw)}</div>
                    <div className="font-mono text-[12px] text-muted tabular">
                      {formatBytes(used)} / {formatBytes(cap)} claimed
                    </div>
                  </div>
                  <Progress value={frac} tone={toneFor(frac)} label={resourceLabel(n, hw)} />
                  {reserve > 0 ? <p className="text-xs text-faint">{formatBytes(reserve)} reserved free in Settings.</p> : null}
                  {holders.length > 0 ? (
                    <ul className="space-y-1 pt-0.5 text-[12.5px]">
                      {holders.map((h) => (
                        <li key={h.id} className="flex items-center justify-between gap-3">
                          <span className="min-w-0 truncate text-muted">{h.id}</span>
                          <span className="shrink-0 font-mono text-xs tabular">{formatBytes(h.bytes)}</span>
                        </li>
                      ))}
                    </ul>
                  ) : null}
                </div>
              );
            })}
          </div>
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
      <CardHeader
        icon={<Play />}
        title="Active workloads"
        actions={
          <Link to="/models" className={buttonClass("ghost", "sm")}>
            All models
          </Link>
        }
      />
      <CardBody>
        {instances.length === 0 ? (
          <p className="text-[13px] text-muted">Nothing loaded.</p>
        ) : (
          <ul className="divide-y divide-line">
            {instances.map((x) => (
              <li key={x.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 py-2.5 first:pt-0 last:pb-0">
                <StatusDot tone={x.state === "ready" ? (x.freed ? "warn" : "ok") : "warn"} />
                <div className="min-w-0 flex-1 basis-40">
                  <div className="truncate text-[13.5px] font-medium">{x.model?.id ?? x.install_id}</div>
                  <div className="truncate text-xs text-muted">
                    {x.kind === "service" ? "Service" : x.install_id} · up {timeAgo(x.started)}
                  </div>
                </div>
                <div className="ml-auto flex shrink-0 items-center gap-2">
                  {stateBadge(x.state)}
                  {canLoad ? (
                    <Confirm
                      trigger={<Button size="sm" variant="outline">Unload</Button>}
                      title={`Unload ${x.model?.id ?? x.install_id}?`}
                      description="Stops the instance and frees its memory."
                      confirmLabel="Unload"
                      onConfirm={() => stop.mutateAsync(x.id)}
                    />
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        )}
      </CardBody>
    </Card>
  );
}

function ServicesCard({ installs, instances }: { installs: Install[]; instances: Instance[] }) {
  const canLoad = useCan("models.load");
  const canModels = useCan("models.read");
  const routes = useRoutes(canModels);
  const gw = useGateway();
  const { start, restart, stop } = useServiceActions();
  const services = installs.filter((i) => i.kind === "service");
  if (services.length === 0) return null;

  return (
    <Card>
      <CardHeader
        icon={<Layers />}
        title="Services"
        actions={
          <Link to="/engines" className={buttonClass("ghost", "sm")}>
            All engines
          </Link>
        }
      />
      <CardBody>
        <ul className="divide-y divide-line">
          {services.map((s) => {
            const insts = instances.filter((x) => x.install_id === s.id);
            const live = insts.filter(isLive);
            const ready = s.status === "ready";
            const mounts = (routes.data?.mounts ?? []).filter((m) => m.install === s.id);
            const openUrl = mounts.map((m) => mountUrl(m, gw)).find(Boolean) ?? null;
            const firstLive = live[0];
            const st = firstLive ? instanceTone(firstLive) : null;
            const dotTone = st ? st.tone : s.status === "failed" ? "bad" : s.status === "installing" || s.status === "updating" ? "accent" : "neutral";
            return (
              <li key={s.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 py-2.5 first:pt-0 last:pb-0">
                <StatusDot tone={dotTone} />
                <div className="min-w-0 flex-1 basis-36">
                  <Link to="/engines/$id" params={{ id: s.id }} className="block truncate text-[13.5px] font-medium hover:text-accent">
                    {s.name}
                  </Link>
                  <div className="flex items-center gap-1.5 text-xs text-muted">
                    {ready ? (
                      <>
                        <span>{st ? st.label : "Stopped"}</span>
                        {firstLive?.port ? <span className="font-mono tabular">· :{firstLive.port}</span> : null}
                      </>
                    ) : (
                      <InstallStatus status={s.status} />
                    )}
                  </div>
                </div>
                <div className="flex items-center gap-1.5">
                  {ready && canLoad ? (
                    live.length > 0 ? (
                      <>
                        {openUrl ? (
                          <a href={openUrl} target="_blank" rel="noopener noreferrer" className={buttonClass("primary", "sm")}>
                            <ExternalLink /> Open
                          </a>
                        ) : null}
                        <Button
                          size="sm"
                          variant="outline"
                          loading={restart.isPending && live.some((x) => x.id === restart.variables)}
                          disabled={stop.isPending && live.some((x) => x.id === stop.variables)}
                          onClick={() => live.forEach((x) => restart.mutate(x.id))}
                        >
                          <RotateCw /> Restart
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          loading={stop.isPending && live.some((x) => x.id === stop.variables)}
                          disabled={restart.isPending && live.some((x) => x.id === restart.variables)}
                          onClick={() => live.forEach((x) => stop.mutate(x.id))}
                        >
                          <Square /> Stop
                        </Button>
                      </>
                    ) : (
                      <Button size="sm" variant="primary" loading={start.isPending && start.variables === s.id} onClick={() => start.mutate(s.id)}>
                        <Play /> Start
                      </Button>
                    )
                  ) : live.length > 0 && openUrl ? (
                    <a href={openUrl} target="_blank" rel="noopener noreferrer" className={buttonClass("primary", "sm")}>
                      <ExternalLink /> Open
                    </a>
                  ) : null}
                </div>
              </li>
            );
          })}
        </ul>
      </CardBody>
    </Card>
  );
}

type GroupStats = {
  computers: { id: string; name: string; role: string }[];
  targets: { target: string; requests: number; errors: number; gen_per_sec: number; prompt_per_sec: number; ttft_ms: number; computers: { computer: string; name: string; requests: number }[] }[];
};

type ThroughputRow = {
  target: string;
  requests: number;
  errors: number;
  gen_per_sec?: number;
  prompt_per_sec?: number;
  ttft_ms?: number;
  meta: string;
};

function ThroughputRows({ rows }: { rows: ThroughputRow[] }) {
  return (
    <ul className="divide-y divide-line">
      {rows.map((t) => (
        <li key={t.target} className="py-3 first:pt-0 last:pb-0">
          <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
            <div className="min-w-0 truncate font-mono text-[12.5px] font-medium">{t.target}</div>
            <div className="min-w-0 max-w-full truncate font-mono text-[11.5px] text-muted tabular">
              {formatNumber(t.requests, 0)} req{t.errors ? ` · ${formatNumber(t.errors, 0)} err` : ""}
              {t.meta ? ` · ${t.meta}` : ""}
            </div>
          </div>
          <div className="mt-2 grid grid-cols-3 gap-2 sm:gap-3">
            <StatBox label="Generate" value={t.gen_per_sec ? formatNumber(t.gen_per_sec, 1) : "—"} hint="tok/s" />
            <StatBox label="Prompt" value={t.prompt_per_sec ? formatNumber(t.prompt_per_sec, 0) : "—"} hint="tok/s" />
            <StatBox label="TTFT" value={t.ttft_ms ? formatDuration(t.ttft_ms) : "—"} hint="first token" />
          </div>
        </li>
      ))}
    </ul>
  );
}

function GroupSpeedCard() {
  const { self, linked } = useComputers();
  const [saved, setComputer] = usePref<string>("home.computer", "all");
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
  const rows = (q.data?.targets ?? [])
    .filter((t) => t.requests > 0)
    .map((t) => ({
      ...t,
      meta: computer === "all" && t.computers.length > 1 ? t.computers.map((c) => c.name).join(", ") : "",
    }));
  return (
    <Card>
      <CardHeader
        icon={<Gauge />}
        title="Model throughput"
        description="24-hour averages."
        actions={
          <div className="w-full sm:w-52">
            <Select aria-label="Filter throughput by computer" value={computer} onChange={setComputer} options={options} />
          </div>
        }
      />
      <CardBody>
        {q.isPending ? (
          <Skeleton className="h-20" />
        ) : q.isError ? (
          <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : rows.length === 0 ? (
          <p className="text-[13px] text-muted">No completed requests in the last 24 hours.</p>
        ) : (
          <ThroughputRows rows={rows} />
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
  const rows = (q.data ?? [])
    .filter((t) => t.requests > 0)
    .map((t) => ({
      ...t,
      meta: timeAgo(t.last),
    }));
  if (q.isError) {
    return (
      <Card>
        <CardHeader icon={<Gauge />} title="Model throughput" description="Recent averages." />
        <CardBody>
          <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>
        </CardBody>
      </Card>
    );
  }
  if (rows.length === 0) return null;
  return (
    <Card>
      <CardHeader icon={<Gauge />} title="Model throughput" description="Recent averages." />
      <CardBody>
        <ThroughputRows rows={rows} />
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
        title="Running jobs"
        actions={
          <Link to="/activity" className="text-[12.5px] font-medium text-accent hover:underline">
            All activity
          </Link>
        }
      />
      <CardBody>
        <div className="divide-y divide-line">
          {list.map((t) => (
            <div key={t.id} className="space-y-1.5 py-3 first:pt-0 last:pb-0">
              <div className="flex items-baseline justify-between gap-3">
                <span className="min-w-0 truncate text-[13px] font-medium">{t.title}</span>
                <span className="shrink-0 font-mono text-xs text-muted tabular">
                  {t.progress != null ? `${Math.round(t.progress * 100)}%` : t.step || "working…"}
                </span>
              </div>
              <Progress value={t.progress} label={t.title} />
              {t.step && t.progress != null ? <div className="truncate text-xs text-muted">{t.step}</div> : null}
            </div>
          ))}
        </div>
      </CardBody>
    </Card>
  );
}

function HardwareCard({ hw }: { hw: Hardware }) {
  return (
    <Card>
      <CardHeader icon={<Cpu />} title="Hardware profile" />
      <CardBody className="space-y-3">
        <dl className="divide-y divide-line text-[13px]">
          <div className="grid grid-cols-[6.5rem_1fr] items-baseline gap-3 py-2.5 first:pt-0 last:pb-0">
            <dt className="text-muted">Graphics</dt>
            <dd className="min-w-0">
              {hw.gpus.length === 0 ? (
                <span className="text-muted">CPU-only (no GPU detected)</span>
              ) : (
                hw.gpus.map((g) => (
                  <div key={g.index} className="break-words">
                    {g.name}{" "}
                    <span className="font-mono text-xs whitespace-nowrap text-muted tabular">
                      · {formatBytes(g.vram)}{g.unified ? " shared" : ""}
                    </span>
                  </div>
                ))
              )}
            </dd>
          </div>
          <div className="grid grid-cols-[6.5rem_1fr] items-baseline gap-3 py-2.5 first:pt-0 last:pb-0">
            <dt className="text-muted">Memory</dt>
            <dd className="font-mono text-[12.5px] tabular">{formatBytes(hw.ram)}</dd>
          </div>
          <div className="grid grid-cols-[6.5rem_1fr] items-baseline gap-3 py-2.5 first:pt-0 last:pb-0">
            <dt className="text-muted">Processor</dt>
            <dd className="min-w-0 break-words">
              {hw.cpu.model}{" "}
              <span className="whitespace-nowrap text-muted">({hw.cpu.threads} threads)</span>
            </dd>
          </div>
          <div className="grid grid-cols-[6.5rem_1fr] items-baseline gap-3 py-2.5 first:pt-0 last:pb-0">
            <dt className="text-muted">Free disk</dt>
            <dd className="font-mono text-[12.5px] tabular">{formatBytes(hw.disk_free)}</dd>
          </div>
        </dl>
        {hw.warnings?.length ? (
          <ul className="space-y-1 rounded-[3px] border border-warn/25 bg-warn-soft/70 px-3 py-2 text-xs text-warn">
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
    <section className="space-y-4 border-t border-line pt-6">
      <h2 className="text-[13px] font-medium text-muted">Pinned panels</h2>
      <div className="grid gap-8 md:grid-cols-2 xl:grid-cols-3">
        {panels.map((p) => (
          <Card key={`${p.install}/${p.panel.id}`} className={p.panel.size === "full" ? "md:col-span-2 xl:col-span-3" : p.panel.size === "wide" ? "xl:col-span-2" : ""}>
            <CardHeader
              title={p.panel.title}
              description={
                <Link to="/engines/$id" params={{ id: p.install }} className="hover:text-accent hover:underline">
                  {p.install}
                </Link>
              }
            />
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
  const { can } = useMe();
  const steps = [
    { to: "/engines", icon: <Cpu />, title: "Install an AI engine", text: "Pick a local AI runner like llama.cpp, MLX, or vLLM.", cap: "installs.manage", done: hasEngine },
    { to: "/files", icon: <Download />, title: "Download a model", text: "Search Hugging Face and download a model to this computer.", cap: "files.manage", done: hasModel },
    { to: "/playground", icon: <Play />, title: "Start chatting", text: "Pick a model and try it out right in your browser.", cap: "models.load", done: false },
    { to: "/catalog", icon: <Store />, title: "Browse the catalog", text: "One-click installs for AI engines and local web apps.", cap: "installs.read", done: false },
  ].filter((s) => can(s.cap));

  if (steps.length === 0) return null;
  return (
    <Card>
      <CardHeader title="Get started" />
      <CardBody>
        <div
          className={cn(
            "grid gap-5",
            steps.length === 1
              ? ""
              : steps.length === 2
                ? "sm:grid-cols-2"
                : steps.length === 3
                  ? "sm:grid-cols-3"
                  : "sm:grid-cols-2 xl:grid-cols-4",
          )}
        >
          {steps.map((s) => (
            <Link key={s.title} to={s.to} className="group block border-t border-line pt-3 transition-colors hover:border-accent">
              <div className="mb-2 flex items-center gap-2 text-accent [&_svg]:size-4">
                {s.icon}
                {s.done ? <Badge tone="ok">Done</Badge> : null}
              </div>
              <div className="text-[13.5px] font-medium group-hover:text-accent">{s.title}</div>
              <p className="mt-0.5 text-[12.5px] leading-relaxed text-muted">{s.text}</p>
            </Link>
          ))}
        </div>
      </CardBody>
    </Card>
  );
}

export function HomePage() {
  const canModels = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const canSystem = useCan("system.read");
  const ops = useFeature("ops");

  const sys = useSystem(canSystem);
  const hw = useHardware(canSystem);
  const tel = useTelemetry(canSystem, 3_000);
  const sched = useScheduler(canModels);
  const instances = useInstances(canModels);
  const installs = useInstalls(canInstalls);
  const models = useModels(undefined, canModels);

  const live = useMemo(() => (instances.data ?? []).filter(isLive), [instances.data]);
  const loading = (canModels && sched.isLoading) || (canInstalls && installs.isLoading);
  const empty = canInstalls && !installs.isLoading && (installs.data?.length ?? 0) === 0;
  const noModels = canModels && !models.isLoading && (models.data?.length ?? 0) === 0;

  return (
    <div className="space-y-8">
      <div>
        <ClusterStrip localLoadedCount={canModels ? live.length : undefined} />

        {/* Compact node status header */}
        <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-[22px] leading-tight font-semibold tracking-[-0.025em]">
            {sys.data?.node ?? "Overview"}
          </h1>
          <p className="mt-1 flex flex-wrap items-center gap-2 text-[13px] text-muted">
            <span className="inline-flex items-center gap-1.5">
              <Server className="size-3.5" />
              {sys.data ? `${sys.data.os}/${sys.data.arch}` : "Node status"}
            </span>
            {sys.data?.uptime_seconds ? (
              <span className="font-mono text-xs tabular">· up {formatDuration(sys.data.uptime_seconds * 1000)}</span>
            ) : null}
            {canModels ? (
              <span className="font-mono text-xs tabular">
                · {live.length} active {live.length === 1 ? "workload" : "workloads"}
              </span>
            ) : null}
          </p>
        </div>
        {canModels || canInstalls ? (
          <div className="flex flex-wrap items-center gap-2">
            {canModels ? (
              <Link to="/models" className={buttonClass("outline", "sm")}>
                <Boxes /> Models
              </Link>
            ) : null}
            {canInstalls ? (
              <Link to="/activity" className={buttonClass("ghost", "sm")}>
                <Activity /> Activity
              </Link>
            ) : null}
          </div>
        ) : null}
        </div>
      </div>

      <RestoreNotice />

      {/* Hero: live hardware telemetry strip */}
      {canSystem && tel.data ? (
        <TelemetryStrip tel={tel.data} hw={hw.data} loaded={sched.data?.loaded} instances={live} />
      ) : null}

      {loading ? (
        <div className="grid grid-cols-1 gap-8 lg:grid-cols-2">
          <Skeleton className="h-48" />
          <Skeleton className="h-48" />
        </div>
      ) : null}

      {empty || (noModels && live.length === 0) ? <GetStarted hasEngine={!empty} hasModel={!noModels} /> : null}

      <div className="grid grid-cols-1 items-start gap-8 lg:grid-cols-2">
        <div className="space-y-8">
          {canInstalls ? <ServicesCard installs={installs.data ?? []} instances={instances.data ?? []} /> : null}
          {canModels ? <RunningCard instances={live} /> : null}
          {canModels ? <SpeedCard /> : null}
        </div>
        <div className="space-y-8">
          {canInstalls ? <TasksCard /> : null}
          {ops && canModels && sched.data ? <MemoryCard s={sched.data} hw={hw.data} /> : null}
          {hw.data ? <HardwareCard hw={hw.data} /> : null}
        </div>
      </div>

      <PinnedPanels />

      {!canModels && !canInstalls ? (
        <Empty icon={<Boxes />} title="Limited access">
          Your account doesn&rsquo;t have permission to view models or engines. Ask the node owner for access.
        </Empty>
      ) : null}
    </div>
  );
}
