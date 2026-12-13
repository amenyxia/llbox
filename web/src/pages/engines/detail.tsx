import { lazy, Suspense, useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ArrowDown, ArrowLeft, ArrowUp, Eye, EyeOff, FileCode2, Pin, PinOff, Play, RefreshCw, RotateCcw, RotateCw, Save, Settings2, Square, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { cn, formatBytes, formatDate, timeAgo } from "@/lib/utils";
import { isLive } from "@/lib/queries";
import type { Install } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm, Dialog, DialogContent } from "@/components/ui/dialog";
import { Empty, Skeleton, Stat } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ShareButton } from "../shared/share-dialog";
import { RemoveEngine } from "./remove-dialog";
import { UpdateEngine, updateLabel } from "./update-dialog";
import { ActionControl, useActions } from "./actions";
import { LogView, PanelCard, panelTitle, sizeClass, type PanelDef } from "./panels";
import { EngineParamsTab } from "./params-schema";
import { InstallStatus, TaskLog, TaskProgress, instancePath, instanceTone, mountUrl, useGateway, useInstall, useInstallInstances, useRoutes, useServiceActions } from "./shared";

type PanelRow = PanelDef & { hidden: boolean; pinned: boolean };
type ConfigFileMeta = { index: number; label: string; path: string; exists: boolean; size: number };
type ConfigFilePayload = { content?: string; text?: string };

const LazyCodeEditor = lazy(() => import("@/components/code-editor").then((m) => ({ default: m.CodeEditor })));

export function EngineDetailPage({ id }: { id: string }) {
  const canModels = useCan("models.read");
  const q = useInstall(id);
  const inst = useInstallInstances(id, canModels);
  const canManage = useCan("installs.manage");
  const canLoad = useCan("models.load");
  const canShare = useCan("installs.read");
  const opsOn = useFeature("ops");
  const nav = useNavigate();
  const { start, restart, stop } = useServiceActions();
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
            {i.update_available ? (
              <Badge tone="accent" className="max-w-full">
                <span className="truncate">
                  {i.update_from === "library" ? "Your recipe was edited" : i.update_from === "catalog" ? "Newer recipe in the catalog" : "Update available"}
                  {i.latest_version ? ` (v${i.latest_version})` : ""}
                </span>
              </Badge>
            ) : null}
          </div>
          <p className="mt-1 text-[13px] text-muted">
            {i.recipe_id} · version {i.recipe_version} · installed {timeAgo(i.created_at)}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {i.kind === "service" && ready && canLoad ? (
            live.length ? (
              <>
                <Button
                  variant="outline"
                  loading={restart.isPending}
                  disabled={stop.isPending}
                  onClick={() => live.forEach((x) => restart.mutate(x.id))}
                >
                  <RotateCw /> Restart
                </Button>
                <Button
                  variant="outline"
                  loading={stop.isPending}
                  disabled={restart.isPending}
                  onClick={() => live.forEach((x) => stop.mutate(x.id))}
                >
                  <Square /> Stop
                </Button>
              </>
            ) : (
              <Button variant="primary" loading={start.isPending} onClick={() => start.mutate(id)}>
                <Play /> Start
              </Button>
            )
          ) : null}
          {ready && canShare && opsOn ? <ShareButton kind="recipe" installId={id} /> : null}
          {canManage ? (
            <>
              <UpdateEngine
                id={id}
                name={i.name}
                from={i.update_from === "library" || i.update_from === "catalog" ? i.update_from : undefined}
                trigger={
                  <Button variant="outline" disabled={busy || live.length > 0}>
                    <RefreshCw /> {updateLabel(i.update_from === "library" || i.update_from === "catalog" ? i.update_from : undefined)}
                  </Button>
                }
              />
              <RemoveEngine
                id={id}
                name={i.name}
                onRemoved={() => void nav({ to: "/engines" })}
                trigger={
                  <Button variant="ghost" aria-label={`Remove ${i.name}`}>
                    <Trash2 /> Remove
                  </Button>
                }
              />
            </>
          ) : null}
        </div>
      </div>
      {live.length > 0 && canManage ? (
        <p className="-mt-2 text-xs text-muted">
          {i.kind === "service" ? "Stop the service before updating." : "Unload running models before updating."}
        </p>
      ) : null}

      {busy ? (
        <Card variant="panel" className="p-4">
          <TaskProgress taskId={i.task_id} fallbackLabel={i.status === "updating" ? "Updating…" : "Installing…"} />
          <p className="mt-2 text-xs text-muted">This keeps going if you leave the page. The log is under the Install tab.</p>
        </Card>
      ) : null}
      {i.status === "failed" ? (
        <div className="flex items-start gap-2 rounded-[3px] bg-bad-soft px-4 py-3 text-[13px] text-bad">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <div className="min-w-0 break-words">
            <p className="font-medium">The install didn't finish</p>
            <p>{i.error || "Open the Install tab for the log."}</p>
          </div>
        </div>
      ) : null}

      <Body id={id} kind={i.kind} />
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

function Body({ id, kind }: { id: string; kind: Install["kind"] }) {
  const [tab, setTab] = useState("overview");
  const canModels = useCan("models.read");
  const canEditModels = useCan("models.edit");
  const rawOn = useFeature("raw_flags");
  const showParams = rawOn && kind !== "service" && canModels;
  const configsQ = useQuery({
    queryKey: ["install", id, "configs"],
    enabled: rawOn,
    queryFn: async () => (await api.get<{ configs?: ConfigFileMeta[] }>(`/installs/${seg(id)}/configs`)).configs ?? [],
    retry: false,
  });
  const configs = configsQ.data ?? [];
  const hasConfigs = rawOn && configs.length > 0;
  const activeTab = (tab === "configs" && !hasConfigs) || (tab === "parameters" && !showParams) ? "overview" : tab;

  return (
    <Tabs value={activeTab} onValueChange={setTab}>
      <TabsList>
        <TabsTrigger value="overview">Overview</TabsTrigger>
        {showParams ? <TabsTrigger value="parameters">Parameters</TabsTrigger> : null}
        <TabsTrigger value="actions">Actions</TabsTrigger>
        {hasConfigs ? <TabsTrigger value="configs">Configs</TabsTrigger> : null}
        <TabsTrigger value="logs">Logs</TabsTrigger>
        <TabsTrigger value="install">Install</TabsTrigger>
      </TabsList>
      <div className="pt-5">
        <TabsContent value="overview"><Overview id={id} /></TabsContent>
        {showParams ? (
          <TabsContent value="parameters"><EngineParamsTab installId={id} canEdit={canEditModels} /></TabsContent>
        ) : null}
        <TabsContent value="actions"><ActionsTab id={id} /></TabsContent>
        {hasConfigs ? (
          <TabsContent value="configs"><ConfigsTab id={id} configs={configs} /></TabsContent>
        ) : null}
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
  const canModels = useCan("models.read");
  const inst = useInstallInstances(id, canModels);
  const mounts = (useRoutes(canModels).data?.mounts ?? []).filter((m) => m.install === id);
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
  if (q.isError) return <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const shown = editing ? draft : (q.data ?? []).filter((p) => !p.hidden);
  const live = inst.data.filter(isLive);
  const openLinks = mounts.map((m) => ({ m, url: mountUrl(m, gw) })).filter((x) => x.url);

  return (
    <div className="space-y-4">
      {live.length || openLinks.length ? (
        <Card variant="panel" className="p-4">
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
                <Card variant="panel" className={cn("min-w-0 px-4 pt-3", p.hidden && "opacity-60")}>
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
  if (q.isError) return <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>;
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
                <Card variant="panel" key={a.name} className="flex flex-col gap-2 p-4">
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

// ---- configs ----

function ConfigsTab({ id, configs }: { id: string; configs: ConfigFileMeta[] }) {
  const canManage = useCan("installs.manage");
  const canLoad = useCan("models.load");
  const canModels = useCan("models.read");
  const inst = useInstallInstances(id, canModels);
  const live = inst.data.filter(isLive);
  const qc = useQueryClient();
  const [selectedIdx, setSelectedIdx] = useState<number>(() => configs[0]?.index ?? 0);
  const [pendingSwitchIdx, setPendingSwitchIdx] = useState<number | null>(null);
  const active = configs.find((c) => c.index === selectedIdx) ?? configs[0];
  const idx = active?.index ?? 0;

  const fileQ = useQuery({
    queryKey: ["install", id, "config", idx],
    enabled: Boolean(active),
    queryFn: async () => {
      const res = await api.get<ConfigFilePayload | string>(`/installs/${seg(id)}/configs/${idx}`);
      return typeof res === "string" ? res : (res.content ?? res.text ?? "");
    },
  });

  const [draft, setDraft] = useState("");
  const [syncedFor, setSyncedFor] = useState("");
  const fileKey = `${id}:${idx}`;
  const serverContent = fileQ.data ?? "";

  useEffect(() => {
    if (fileQ.isSuccess && syncedFor !== fileKey) {
      setDraft(serverContent);
      setSyncedFor(fileKey);
    }
  }, [fileQ.isSuccess, fileKey, syncedFor, serverContent]);

  const dirty = syncedFor === fileKey && draft !== serverContent;

  const save = useMutation({
    mutationFn: () => api.put(`/installs/${seg(id)}/configs/${idx}`, { content: draft }),
    onSuccess: () => {
      toast.success(`Saved ${active.label}`);
      qc.setQueryData(["install", id, "config", idx], draft);
      void qc.invalidateQueries({ queryKey: ["install", id, "configs"] });
      void qc.invalidateQueries({ queryKey: ["install", id, "config", idx] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const saveAndRestart = useMutation({
    mutationFn: async () => {
      await api.put(`/installs/${seg(id)}/configs/${idx}`, { content: draft });
      qc.setQueryData(["install", id, "config", idx], draft);
      void qc.invalidateQueries({ queryKey: ["install", id, "configs"] });
      void qc.invalidateQueries({ queryKey: ["install", id, "config", idx] });
      await Promise.all(live.map((x) => api.post(`/instances/${instancePath(x.id)}/restart`)));
    },
    onSuccess: () => {
      toast.success(`Saved ${active.label} and restarting…`);
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const pickFile = (nextIdx: number) => {
    if (nextIdx === idx) return;
    if (dirty) {
      setPendingSwitchIdx(nextIdx);
      return;
    }
    setSelectedIdx(nextIdx);
  };

  if (!active) return null;
  const language = /\.(ya?ml)$/i.test(active.path || active.label) ? "yaml" : "text";
  const savingAny = save.isPending || saveAndRestart.isPending;

  return (
    <div className="space-y-4">
      {configs.length > 1 ? (
        <div className="flex flex-wrap gap-1.5" role="group" aria-label="Config files">
          {configs.map((c) => {
            const on = c.index === idx;
            return (
              <button
                key={c.index}
                type="button"
                aria-pressed={on}
                onClick={() => pickFile(c.index)}
                className={cn(
                  "inline-flex h-8 items-center gap-1.5 rounded-[3px] border px-3 text-[13px] font-medium transition-colors",
                  on ? "border-accent bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:bg-raised hover:text-fg",
                )}
              >
                <FileCode2 className="size-3.5" />
                <span>{c.label}</span>
                {!c.exists ? <span className="text-[11px] opacity-75">(new)</span> : null}
              </button>
            );
          })}
        </div>
      ) : null}

      <Card>
        <CardHeader
          icon={<FileCode2 />}
          title={
            <span className="inline-flex flex-wrap items-center gap-2">
              <span>{active.label}</span>
              {dirty ? <Badge tone="warn">Unsaved changes</Badge> : null}
              {!active.exists ? <Badge tone="neutral">Not created yet</Badge> : <Badge tone="neutral">{formatBytes(active.size)}</Badge>}
            </span>
          }
          description={<code className="font-mono text-xs break-all">{active.path}</code>}
          actions={
            canManage ? (
              <>
                {dirty ? (
                  <Button size="sm" variant="ghost" disabled={savingAny} onClick={() => setDraft(serverContent)}>
                    <RotateCcw /> Discard
                  </Button>
                ) : null}
                <Button size="sm" variant="primary" disabled={!dirty || fileQ.isPending || saveAndRestart.isPending} loading={save.isPending} onClick={() => save.mutate()}>
                  <Save /> Save
                </Button>
                {live.length > 0 && canLoad ? (
                  <Button size="sm" variant="outline" disabled={!dirty || fileQ.isPending || save.isPending} loading={saveAndRestart.isPending} onClick={() => saveAndRestart.mutate()}>
                    <RotateCw /> Save &amp; Restart
                  </Button>
                ) : null}
              </>
            ) : null
          }
        />
        <CardBody className="space-y-2.5">
          {!canManage ? (
            <p className="text-xs text-muted">You can view this config file, but need permission to edit it.</p>
          ) : null}
          {fileQ.isPending ? (
            <Skeleton className="h-[360px]" />
          ) : fileQ.isError ? (
            <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(fileQ.error)}</p>
          ) : (
            <Suspense fallback={<Skeleton className="h-[360px]" />}>
              <LazyCodeEditor
                value={draft}
                onChange={setDraft}
                language={language}
                readOnly={!canManage}
                minHeight={360}
              />
            </Suspense>
          )}
          <p className="text-xs text-muted">Changes take effect after restarting the service.</p>
        </CardBody>
      </Card>

      <Dialog open={pendingSwitchIdx !== null} onOpenChange={(o) => !o && setPendingSwitchIdx(null)}>
        <DialogContent
          title="Discard unsaved changes?"
          description={`You have unsaved changes in ${active.label}. Switching files will discard them.`}
          footer={
            <>
              <Button variant="ghost" onClick={() => setPendingSwitchIdx(null)}>
                Keep editing
              </Button>
              <Button
                variant="danger"
                onClick={() => {
                  if (pendingSwitchIdx !== null) setSelectedIdx(pendingSwitchIdx);
                  setPendingSwitchIdx(null);
                }}
              >
                Discard &amp; switch
              </Button>
            </>
          }
        />
      </Dialog>
    </div>
  );
}

// ---- logs ----

function LogsTab({ id }: { id: string }) {
  const canModels = useCan("models.read");
  const inst = useInstallInstances(id, canModels);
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

function validDate(iso: string | null | undefined): string | undefined {
  if (!iso) return undefined;
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime()) || d.getFullYear() < 2000) return undefined;
  return iso;
}

function InstallTab({ id }: { id: string }) {
  const q = useInstall(id);
  const i = q.data;
  if (!i) return <Skeleton className="h-40" />;
  const lock = i.lock;
  const inputs = Object.entries(i.inputs ?? {});
  const installedAt = validDate(lock?.at) ?? validDate(i.created_at);
  const updatedAt = validDate(i.updated_at);
  return (
    <div className="space-y-4">
      {i.error ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{i.error}</p> : null}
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
              <Row label="Recipe">
                {i.recipe_id} {i.recipe_version} (
                {i.recipe_source === "import"
                  ? "imported"
                  : i.recipe_source === "library"
                    ? "your recipe"
                    : i.recipe_source === "catalog"
                      ? "catalog"
                      : "built in"}
                )
              </Row>
              {lock?.git ? <Row label="Source">{lock.git.repo} @ {lock.git.ref}</Row> : null}
              {lock?.git?.commit ? <Row label="Commit"><code className="font-mono text-xs break-all">{lock.git.commit.slice(0, 12)}</code></Row> : null}
              {lock?.release ? <Row label="Release">{lock.release.repo} {lock.release.tag}</Row> : null}
              {lock?.binary ? <Row label="Program"><code className="font-mono text-xs break-all">{lock.binary}</code></Row> : null}
              <Row label="Folder"><code className="font-mono text-xs break-all">{i.dir}</code></Row>
              {installedAt ? <Row label="Installed">{formatDate(installedAt)}</Row> : null}
              {updatedAt ? <Row label="Last changed">{formatDate(updatedAt)}</Row> : null}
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
