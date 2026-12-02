import { useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ArrowDown, ArrowLeft, ArrowUp, Eye, EyeOff, Pin, PinOff, Play, RefreshCw, Settings2, Square, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { cn, formatDate, timeAgo } from "@/lib/utils";
import { isLive } from "@/lib/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Empty, Skeleton, Stat } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ShareButton } from "../shared/share-dialog";
import { ActionControl, useActions } from "./actions";
import { LogView, PanelCard, panelTitle, sizeClass, type PanelDef } from "./panels";
import { InstallStatus, TaskLog, TaskProgress, instancePath, instanceTone, mountUrl, useGateway, useInstall, useInstallInstances, useRoutes } from "./shared";

type PanelRow = PanelDef & { hidden: boolean; pinned: boolean };

export function EngineDetailPage({ id }: { id: string }) {
  const q = useInstall(id);
  const inst = useInstallInstances(id);
  const canManage = useCan("installs.manage");
  const canLoad = useCan("models.load");
  const canShare = useCan("installs.read");
  const qc = useQueryClient();
  const nav = useNavigate();

  const start = useMutation({
    mutationFn: () => api.post(`/installs/${seg(id)}/start`),
    onSuccess: () => {
      toast.success("Starting…");
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const stop = useMutation({
    mutationFn: (x: string) => api.post(`/instances/${instancePath(x)}/stop`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["instances"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const update = useMutation({
    mutationFn: (toLibrary: boolean) => api.post(`/installs/${seg(id)}/update`, toLibrary ? { to_library: true } : undefined),
    onSuccess: () => {
      toast.success("Updating. This can take a few minutes.");
      void qc.invalidateQueries({ queryKey: ["install", id] });
      void qc.invalidateQueries({ queryKey: ["installs"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const remove = useMutation({
    mutationFn: () => api.del(`/installs/${seg(id)}`),
    onSuccess: () => {
      toast.success("Removed");
      void qc.invalidateQueries({ queryKey: ["installs"] });
      void nav({ to: "/engines" });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  if (q.isPending) return <Skeleton className="h-40" />;
  if (q.isError || !q.data) {
    return (
      <div className="space-y-4">
        <BackLink />
        <Card>
          <Empty icon={<AlertTriangle />} title="Couldn't open this engine">
            {q.error ? errorMessage(q.error) : "It may have been removed."}
          </Empty>
        </Card>
      </div>
    );
  }
  const i = q.data;
  const live = inst.data.filter(isLive);
  const busy = i.status === "installing" || i.status === "updating";
  const ready = i.status === "ready";

  return (
    <div className="space-y-5">
      <BackLink />
      <div className="flex flex-wrap items-start gap-x-4 gap-y-3">
        <div className="min-w-0 flex-1 basis-64">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">{i.name}</h1>
            <InstallStatus status={i.status} />
            <Badge>{i.kind === "service" ? "Service" : "Runner"}</Badge>
            {i.update_available ? <Badge tone="accent">{i.update_from === "library" ? "Your recipe was edited" : "Update available"}{i.latest_version ? ` (v${i.latest_version})` : ""}</Badge> : null}
          </div>
          <p className="mt-1 text-[13px] text-muted">
            {i.recipe_id} · version {i.recipe_version} · installed {timeAgo(i.created_at)}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {i.kind === "service" && ready && canLoad ? (
            live.length ? (
              <Button variant="outline" loading={stop.isPending} onClick={() => live.forEach((x) => stop.mutate(x.id))}>
                <Square /> Stop
              </Button>
            ) : (
              <Button variant="primary" loading={start.isPending} onClick={() => start.mutate()}>
                <Play /> Start
              </Button>
            )
          ) : null}
          {ready && canShare ? <ShareButton kind="recipe" installId={id} /> : null}
          {canManage ? (
            <>
              <Confirm
                trigger={
                  <Button variant="outline" disabled={busy || live.length > 0} loading={update.isPending}>
                    <RefreshCw /> {i.update_from === "library" ? "Update to the edited recipe" : "Update"}
                  </Button>
                }
                title={i.update_from === "library" ? `Update ${i.name} to your edited recipe?` : `Update ${i.name}?`}
                description={
                  i.update_from === "library"
                    ? `This engine was installed from one of your shared recipes, and that recipe has been edited since (version ${i.recipe_version} to ${i.latest_version ?? "newer"}). llbox switches this engine to the edited recipe and rebuilds it. It can take several minutes. Models and settings are kept.`
                    : "llbox fetches the newest version and rebuilds it if needed. It can take several minutes. Models and settings are kept."
                }
                confirmLabel="Update"
                onConfirm={() => update.mutateAsync(i.update_from === "library").catch(() => undefined)}
              />
              <Confirm
                trigger={
                  <Button variant="ghost" disabled={live.length > 0} aria-label={`Remove ${i.name}`}>
                    <Trash2 /> Remove
                  </Button>
                }
                danger
                title={`Remove ${i.name}?`}
                description="This deletes the installed program and its files. Your downloaded models stay where they are. You can install it again from the catalog."
                confirmLabel="Remove"
                onConfirm={() => remove.mutateAsync().catch(() => undefined)}
              />
            </>
          ) : null}
        </div>
      </div>
      {live.length && canManage ? <p className="-mt-2 text-xs text-muted">Stop it before updating or removing.</p> : null}

      {busy ? (
        <Card className="p-4">
          <TaskProgress taskId={i.task_id} fallbackLabel={i.status === "updating" ? "Updating…" : "Installing…"} />
          <p className="mt-2 text-xs text-muted">This keeps going if you leave the page. The log is under the Install tab.</p>
        </Card>
      ) : null}
      {i.status === "failed" ? (
        <div className="flex items-start gap-2 rounded-xl bg-bad-soft px-4 py-3 text-[13px] text-bad">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <div className="min-w-0 break-words">
            <p className="font-medium">The install didn't finish</p>
            <p>{i.error || "Open the Install tab for the log."}</p>
          </div>
        </div>
      ) : null}

      <Body id={id} />
    </div>
  );
}

function BackLink() {
  return (
    <Link to="/engines" className="inline-flex items-center gap-1.5 text-[13px] text-muted hover:text-fg">
      <ArrowLeft className="size-4" /> Engines
    </Link>
  );
}

function Body({ id }: { id: string }) {
  const [tab, setTab] = useState("overview");
  return (
    <Tabs value={tab} onValueChange={setTab}>
      <TabsList>
        <TabsTrigger value="overview">Overview</TabsTrigger>
        <TabsTrigger value="actions">Actions</TabsTrigger>
        <TabsTrigger value="logs">Logs</TabsTrigger>
        <TabsTrigger value="install">Install</TabsTrigger>
      </TabsList>
      <div className="pt-5">
        <TabsContent value="overview"><Overview id={id} /></TabsContent>
        <TabsContent value="actions"><ActionsTab id={id} /></TabsContent>
        <TabsContent value="logs"><LogsTab id={id} /></TabsContent>
        <TabsContent value="install"><InstallTab id={id} /></TabsContent>
      </div>
    </Tabs>
  );
}

// ---- overview ----

function Overview({ id }: { id: string }) {
  const canManage = useCan("installs.manage");
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["install", id, "panels"],
    queryFn: async () => (await api.get<{ panels: PanelRow[] }>(`/installs/${seg(id)}/panels`)).panels,
  });
  const inst = useInstallInstances(id);
  const mounts = (useRoutes().data?.mounts ?? []).filter((m) => m.install === id);
  const gw = useGateway();
  const customize = useFeature("customize");
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<PanelRow[]>([]);
  useEffect(() => {
    if (!editing && q.data) setDraft(q.data);
  }, [q.data, editing]);

  const save = useMutation({
    mutationFn: () =>
      api.put(`/installs/${seg(id)}/panels/overlay`, {
        order: draft.map((p) => p.id),
        hidden: draft.filter((p) => p.hidden).map((p) => p.id),
        pinned: draft.filter((p) => p.pinned).map((p) => p.id),
      }),
    onSuccess: () => {
      toast.success("Layout saved");
      setEditing(false);
      void qc.invalidateQueries({ queryKey: ["install", id, "panels"] });
      void qc.invalidateQueries({ queryKey: ["home"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const move = (idx: number, d: -1 | 1) =>
    setDraft((l) => {
      const n = [...l];
      [n[idx], n[idx + d]] = [n[idx + d], n[idx]];
      return n;
    });
  const patch = (idx: number, p: Partial<PanelRow>) => setDraft((l) => l.map((x, j) => (j === idx ? { ...x, ...p } : x)));

  if (q.isPending) return <Skeleton className="h-48" />;
  if (q.isError) return <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const shown = editing ? draft : (q.data ?? []).filter((p) => !p.hidden);
  const live = inst.data.filter(isLive);
  const openLinks = mounts.map((m) => ({ m, url: mountUrl(m, gw) })).filter((x) => x.url);

  return (
    <div className="space-y-4">
      {live.length || openLinks.length ? (
        <Card className="p-4">
          <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
            <Stat label="Status" value={live.length ? instanceTone(live[0]).label : "Not running"} />
            <Stat label="Running now" value={live.length} hint={live.map((x) => x.model?.id).filter(Boolean).join(", ") || undefined} />
            {openLinks.map(({ m, url }) => (
              <div key={m.name} className="min-w-0">
                <div className="text-xs text-muted">Web page</div>
                <a href={url!} target="_blank" rel="noopener noreferrer" className="mt-1 block truncate text-[14px] font-medium text-accent hover:underline">
                  Open {m.name}
                </a>
                {gw.localOnly ? <div className="text-xs text-faint">only reachable on this computer</div> : null}
              </div>
            ))}
          </div>
        </Card>
      ) : null}

      {canManage && customize && (q.data?.length ?? 0) > 0 ? (
        <div className="flex justify-end gap-2">
          {editing ? (
            <>
              <Button variant="ghost" onClick={() => setEditing(false)}>Cancel</Button>
              <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>Save layout</Button>
            </>
          ) : (
            <Button variant="outline" onClick={() => setEditing(true)}>
              <Settings2 /> Customize
            </Button>
          )}
        </div>
      ) : null}

      {!shown.length ? (
        <Card>
          <Empty icon={<Settings2 />} title={q.data?.length ? "All panels are hidden" : "No panels for this engine"}>
            {q.data?.length ? "Use Customize to show them again." : "This recipe doesn't define an overview. Actions and Logs are in the other tabs."}
          </Empty>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {shown.map((p, idx) => (
            <div key={p.id} className={cn("min-w-0", sizeClass(p.size))}>
              {editing ? (
                <Card className={cn("min-w-0", p.hidden && "opacity-60")}>
                  <CardHeader
                    title={panelTitle(p)}
                    description={p.hidden ? "Hidden" : p.pinned ? "Shown on Home" : undefined}
                    actions={
                      <>
                        <Button size="icon-sm" variant="ghost" aria-label={`Move ${panelTitle(p)} up`} disabled={idx === 0} onClick={() => move(idx, -1)}><ArrowUp /></Button>
                        <Button size="icon-sm" variant="ghost" aria-label={`Move ${panelTitle(p)} down`} disabled={idx === draft.length - 1} onClick={() => move(idx, 1)}><ArrowDown /></Button>
                        <Button size="icon-sm" variant="ghost" aria-label={`${p.hidden ? "Show" : "Hide"} ${panelTitle(p)}`} onClick={() => patch(idx, { hidden: !p.hidden })}>{p.hidden ? <EyeOff /> : <Eye />}</Button>
                        <Button size="icon-sm" variant="ghost" aria-label={`${p.pinned ? "Unpin" : "Pin"} ${panelTitle(p)} ${p.pinned ? "from" : "to"} Home`} onClick={() => patch(idx, { pinned: !p.pinned })}>{p.pinned ? <Pin className="text-accent" /> : <PinOff />}</Button>
                      </>
                    }
                  />
                </Card>
              ) : (
                <PanelCard install={id} panel={p} />
              )}
            </div>
          ))}
        </div>
      )}
      {editing ? <p className="text-xs text-muted">Move panels with the arrows, hide the ones you don't need, and pin the ones you want on the Home page.</p> : null}
    </div>
  );
}

// ---- actions ----

function ActionsTab({ id }: { id: string }) {
  const canRun = useCan("actions.run");
  const canManage = useCan("installs.manage");
  const q = useActions(id, undefined, true);
  const qc = useQueryClient();
  const approvals = useQuery({
    queryKey: ["actions", id, "approvals"],
    queryFn: () => api.get<{ approvals?: { sudo: boolean } }>(`/installs/${seg(id)}/actions`).then((r) => r.approvals?.sudo ?? false),
    enabled: canManage,
  });
  const sudo = useMutation({
    mutationFn: (on: boolean) => api.put(`/installs/${seg(id)}/approvals`, { sudo: on }),
    onSuccess: (_d, on) => {
      toast.success(on ? "Elevated commands allowed for this engine" : "Elevated commands blocked");
      void qc.invalidateQueries({ queryKey: ["actions", id, "approvals"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  if (q.isPending) return <Skeleton className="h-32" />;
  if (q.isError) return <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const all = q.data ?? [];
  const buttons = all.filter((a) => a.type !== "toggle");
  const toggles = all.filter((a) => a.type === "toggle");
  return (
    <div className="space-y-5">
      {!all.length ? (
        <Card>
          <Empty icon={<Play />} title="No actions">This engine doesn't offer any one-click actions.</Empty>
        </Card>
      ) : (
        <>
          {!canRun ? <p className="text-[13px] text-muted">You can see these actions but not run them.</p> : null}
          {toggles.length ? <div className="grid gap-2.5 sm:grid-cols-2">{toggles.map((a) => <ActionControl key={a.name} install={id} action={a} canRun={canRun} />)}</div> : null}
          {buttons.length ? (
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              {buttons.map((a) => (
                <Card key={a.name} className="flex flex-col gap-2 p-4">
                  <div className="text-[14px] font-semibold">{a.label}</div>
                  <p className="flex-1 text-[13px] text-muted">{a.help || "Runs this action on the engine."}</p>
                  <div><ActionControl install={id} action={a} canRun={canRun} /></div>
                </Card>
              ))}
            </div>
          ) : null}
        </>
      )}
      {canManage ? (
        <Card>
          <CardHeader title="Administrator commands" description="Some actions may need to run commands with administrator rights (sudo). They are blocked unless you allow them here." />
          <CardBody className="flex flex-wrap items-center gap-2">
            {approvals.data === undefined ? null : approvals.data ? (
              <Badge tone="warn">Allowed</Badge>
            ) : (
              <Badge tone="ok">Blocked</Badge>
            )}
            <Confirm
              trigger={<Button variant="outline" disabled={approvals.data === true}>Allow</Button>}
              title="Allow administrator commands?"
              description="Actions of this engine will be able to run commands with sudo on this computer. Only allow this for recipes you trust."
              confirmLabel="Allow"
              onConfirm={() => sudo.mutateAsync(true).catch(() => undefined)}
            />
            <Button variant="ghost" disabled={approvals.data === false} loading={sudo.isPending && sudo.variables === false} onClick={() => sudo.mutate(false)}>Block</Button>
          </CardBody>
        </Card>
      ) : null}
    </div>
  );
}

// ---- logs ----

function LogsTab({ id }: { id: string }) {
  const inst = useInstallInstances(id);
  const [pick, setPick] = useState("");
  const all = inst.data;
  const chosen = all.find((x) => x.id === pick) ?? all.find(isLive) ?? all[0];
  if (!all.length)
    return (
      <Card>
        <Empty icon={<Play />} title="Nothing to show yet">Logs appear once the engine has been started or a model has been loaded.</Empty>
      </Card>
    );
  return (
    <div className="space-y-3">
      {all.length > 1 ? (
        <div className="max-w-sm">
          <Select
            value={chosen?.id}
            onChange={setPick}
            options={all.map((x) => ({ value: x.id, label: `${x.model?.id ?? "Service"} · ${instanceTone(x).label}` }))}
          />
        </div>
      ) : null}
      {chosen ? <LogView key={chosen.id} instanceId={chosen.id} running={isLive(chosen)} /> : null}
    </div>
  );
}

// ---- install ----

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5 py-2 sm:flex-row sm:gap-4">
      <dt className="w-44 shrink-0 text-[13px] text-muted">{label}</dt>
      <dd className="min-w-0 text-[13px] break-words">{children}</dd>
    </div>
  );
}

function InstallTab({ id }: { id: string }) {
  const q = useInstall(id);
  const i = q.data;
  if (!i) return <Skeleton className="h-40" />;
  const lock = i.lock;
  const inputs = Object.entries(i.inputs ?? {});
  return (
    <div className="space-y-4">
      {i.error ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{i.error}</p> : null}
      <div className="grid gap-4 lg:grid-cols-2 [&>*]:min-w-0">
        <Card>
          <CardHeader title="Choices made at install" description="What was picked when this was set up." />
          <CardBody>
            {inputs.length ? (
              <dl className="divide-y divide-line">
                {inputs.map(([k, v]) => (
                  <Row key={k} label={k.replace(/[_-]+/g, " ").replace(/^./, (c) => c.toUpperCase())}>
                    {typeof v === "object" ? JSON.stringify(v) : typeof v === "boolean" ? (v ? "Yes" : "No") : String(v)}
                  </Row>
                ))}
              </dl>
            ) : (
              <p className="text-[13px] text-muted">None.</p>
            )}
          </CardBody>
        </Card>
        <Card>
          <CardHeader title="What's installed" description="The exact version, so it can be reproduced." />
          <CardBody>
            <dl className="divide-y divide-line">
              <Row label="Recipe">{i.recipe_id} {i.recipe_version} ({i.recipe_source === "import" ? "imported" : "built in"})</Row>
              {lock?.git ? <Row label="Source">{lock.git.repo} @ {lock.git.ref}</Row> : null}
              {lock?.git?.commit ? <Row label="Commit"><code className="font-mono text-xs break-all">{lock.git.commit.slice(0, 12)}</code></Row> : null}
              {lock?.release ? <Row label="Release">{lock.release.repo} {lock.release.tag}</Row> : null}
              {lock?.binary ? <Row label="Program"><code className="font-mono text-xs break-all">{lock.binary}</code></Row> : null}
              <Row label="Folder"><code className="font-mono text-xs break-all">{i.dir}</code></Row>
              <Row label="Installed">{formatDate(lock?.at ?? i.created_at)}</Row>
              <Row label="Last changed">{formatDate(i.updated_at)}</Row>
            </dl>
          </CardBody>
        </Card>
      </div>
      <Card>
        <CardHeader title="Install log" description="What happened while this was being set up." />
        <CardBody>{i.task_id ? <TaskLog taskId={i.task_id} height="max-h-96" /> : <p className="text-[13px] text-muted">No log was kept.</p>}</CardBody>
      </Card>
    </div>
  );
}
