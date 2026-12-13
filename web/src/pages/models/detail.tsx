import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { ArrowLeft, Copy, FileText, FlaskConical, FolderSearch, ListChecks, RefreshCw, Settings2, StickyNote, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { ApiError, api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useInstalls } from "@/lib/queries";
import type { Model, ModelCheck, Plan } from "@/lib/types";
import { formatBytes, formatDate } from "@/lib/utils";
import { PromptTester } from "@/components/prompt-tester";
import { ModelCostLine } from "@/components/estimate-line";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm, Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input, Textarea } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ShareButton } from "../shared/share-dialog";
import { DownloadBanner, ProblemList, useModelCheck, useModelDownloads } from "./check";
import { LoadButton, StateBadge, useModelRun } from "./common";
import { FilePicker, guessRole, roleOptions, type FileRole, type PickedFile } from "./file-picker";
import { ParamsEditor } from "./params-editor";
import { PlanView } from "./plan-view";

function PlanTab({ id }: { id: string }) {
  const q = useQuery({
    queryKey: ["scheduler", "plan", id],
    queryFn: () => api.post<Plan>("/scheduler/plan", { model_id: id }),
  });
  return (
    <Card>
      <CardHeader
        title="What happens if this model is loaded now?"
        description="A dry run: nothing is started or stopped. llbox checks what's in memory and what this model needs."
        actions={
          <Button size="sm" variant="outline" loading={q.isFetching} onClick={() => q.refetch()}>
            <RefreshCw /> Check again
          </Button>
        }
      />
      <CardBody>
        {q.isLoading ? <Skeleton className="h-40" /> : q.isError ? <p className="text-[13px] text-bad">{errorMessage(q.error)}</p> : q.data ? <PlanView plan={q.data} /> : null}
      </CardBody>
    </Card>
  );
}

function FileStatus({ check, path }: { check?: ModelCheck; path: string }) {
  const f = check?.files.find((x) => x.path === path);
  if (!f) return null;
  if (f.present) return <span className="text-xs text-muted tabular">{formatBytes(f.size)}</span>;
  if (f.source) return <Badge tone="accent">not downloaded</Badge>;
  return <Badge tone="warn">missing on disk</Badge>;
}

function FilesTab({ model, check }: { model: Model; check?: ModelCheck }) {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");
  const [files, setFiles] = useState<PickedFile[]>(model.files);
  const [browse, setBrowse] = useState(false);
  useEffect(() => {
    setFiles(model.files);
    // Only reset unsaved edits when switching models or when the saved model updates on disk.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [model.id, model.updated_at]);
  const dirty = JSON.stringify(files) !== JSON.stringify(model.files);
  const save = useMutation({
    mutationFn: () => api.patch(`/models/${seg(model.id)}`, { files }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["models"] });
      qc.invalidateQueries({ queryKey: ["files"] });
      toast.success("Files saved", { description: "They apply the next time the model loads." });
    },
    onError: (e) => toast.error("Couldn't save the files", { description: errorMessage(e) }),
  });
  return (
    <Card>
      <CardHeader
        title="Model files"
        description="The main file is the model itself. A vision file (mmproj) lets it understand images. Paths are relative to your models folder; an hf://org/repo/file path downloads from Hugging Face when needed."
        actions={
          canEdit ? (
            <Button size="sm" variant="outline" onClick={() => setBrowse((b) => !b)}>
              <FolderSearch /> {browse ? "Hide browser" : "Browse files"}
            </Button>
          ) : undefined
        }
      />
      <CardBody className="space-y-2">
        {files.length === 0 ? <p className="text-[13px] text-muted">This model has no files yet.</p> : null}
        {files.map((f, i) => (
          <div key={i} className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line px-2.5 py-2">
            <Input
              aria-label="File path"
              value={f.source ?? f.path}
              title={f.source ? `Saved as ${f.path} in your models folder` : undefined}
              disabled={!canEdit}
              onChange={(e) => {
                const val = e.target.value;
                setFiles((fs) =>
                  fs.map((x, j) => {
                    if (j !== i) return x;
                    if (val.startsWith("hf://")) return { ...x, path: val, source: val };
                    return { role: x.role, path: val };
                  }),
                );
              }}
              className="h-8 min-w-0 flex-1 basis-56 font-mono text-[12px]"
            />
            {JSON.stringify(f) === JSON.stringify(model.files[i]) ? <FileStatus check={check} path={f.path} /> : null}
            <div className="w-44">
              <Select
                aria-label={`Role for ${f.path || `file ${i + 1}`}`}
                value={f.role}
                disabled={!canEdit}
                onChange={(v) => setFiles((fs) => fs.map((x, j) => (j === i ? { ...x, role: v as FileRole } : x)))}
                options={roleOptions.map((r) => ({ value: r.value, label: r.label, hint: r.hint }))}
              />
            </div>
            {canEdit ? (
              <Button size="icon-sm" variant="ghost" aria-label={`Remove ${f.path}`} onClick={() => setFiles((fs) => fs.filter((_, j) => j !== i))}>
                <Trash2 />
              </Button>
            ) : null}
          </div>
        ))}
        {browse ? <FilePicker picked={files.map((f) => f.path)} onPick={(path) => setFiles((fs) => [...fs, { path, role: guessRole(path) }])} /> : null}
        {canEdit ? (
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" disabled={!dirty} onClick={() => setFiles(model.files)}>
              Discard
            </Button>
            <Button variant="primary" loading={save.isPending} disabled={!dirty || files.some((f) => !f.path.trim())} onClick={() => save.mutate()}>
              Save files
            </Button>
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}

function DetailsTab({ model }: { model: Model }) {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");
  const [name, setName] = useState(model.name);
  const [tags, setTags] = useState(model.tags.join(", "));
  const [notes, setNotes] = useState(model.notes);
  useEffect(() => {
    setName(model.name);
    setTags(model.tags.join(", "));
    setNotes(model.notes);
    // Only reset unsaved edits when switching models or when the saved model updates on disk.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [model.id, model.updated_at]);
  const tagList = tags.split(",").map((t) => t.trim()).filter(Boolean);
  const dirty = name !== model.name || notes !== model.notes || tagList.join(",") !== model.tags.join(",");
  const save = useMutation({
    mutationFn: () => api.patch(`/models/${seg(model.id)}`, { name, tags: tagList, notes }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success("Details saved");
    },
    onError: (e) => toast.error("Couldn't save", { description: errorMessage(e) }),
  });
  return (
    <Card>
      <CardHeader title="Details" description="How this model is described in lists. These don't change how it runs." />
      <CardBody className="space-y-4">
        <Field label="Display name" htmlFor="md-name">
          <Input id="md-name" value={name} onChange={(e) => setName(e.target.value)} disabled={!canEdit} />
        </Field>
        <Field label="Tags" htmlFor="md-tags" help="Comma-separated, e.g. vision, coding, small.">
          <Input id="md-tags" value={tags} onChange={(e) => setTags(e.target.value)} disabled={!canEdit} />
        </Field>
        <Field label="Notes" htmlFor="md-notes" help="Anything worth remembering: where it came from, what it's good at.">
          <Textarea id="md-notes" value={notes} onChange={(e) => setNotes(e.target.value)} rows={4} disabled={!canEdit} />
        </Field>
        <dl className="grid gap-x-6 gap-y-1 text-xs text-muted sm:grid-cols-2">
          <div>Model ID: <span className="font-mono break-all text-fg">{model.id}</span></div>
          <div>Engine: <span className="text-fg">{model.install_id}</span></div>
          <div>Created: {formatDate(model.created_at)}</div>
          <div>Updated: {formatDate(model.updated_at)}</div>
        </dl>
        {canEdit ? (
          <div className="flex justify-end">
            <Button variant="primary" loading={save.isPending} disabled={!dirty || !name.trim()} onClick={() => save.mutate()}>
              Save details
            </Button>
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}

export function ModelDetailPage({ id }: { id: string }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const canRead = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const canEdit = useCan("models.edit");
  const canLoad = useCan("models.load");
  const rawOn = useFeature("raw_flags");
  const opsOn = useFeature("ops");
  const run = useModelRun(id, canRead);
  const installs = useInstalls(canInstalls);
  const m = useQuery({ queryKey: ["models", "one", id], enabled: canRead, queryFn: () => api.get<Model>(`/models/${seg(id)}`), retry: false });
  const downloads = useModelDownloads(m.data);
  const check = useModelCheck(id, downloads.length > 0);
  // Refresh the file states once downloads finish.
  const downloading = downloads.length > 0;
  useEffect(() => {
    if (!downloading) qc.invalidateQueries({ queryKey: ["models", "check", id] });
  }, [downloading, qc, id]);

  const [tab, setTab] = useState("settings");
  const activeTab = (tab === "plan" && !opsOn) || (tab === "test" && !canLoad) ? "settings" : tab;
  const [dupOpen, setDupOpen] = useState(false);
  const [dupId, setDupId] = useState("");
  const dupValid = /^[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}$/.test(dupId) && dupId !== id;
  const duplicate = useMutation({
    mutationFn: () => {
      const src = m.data!;
      return api.post<Model>("/models", {
        id: dupId,
        install_id: src.install_id,
        tags: src.tags,
        files: src.files,
        params: src.params,
      });
    },
    onSuccess: (created) => {
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success(`Duplicated as ${created.id}`);
      setDupOpen(false);
      navigate({ to: "/models/$id", params: { id: created.id } });
    },
    onError: (e) => toast.error("Couldn't duplicate the model", { description: errorMessage(e) }),
  });
  const del = useMutation({
    mutationFn: () => api.del(`/models/${seg(id)}`),
    onSuccess: () => {
      navigate({ to: "/models" });
      qc.removeQueries({ queryKey: ["models", "one", id] });
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success(`Deleted ${id}`);
    },
    onError: (e) => toast.error("Couldn't delete the model", { description: errorMessage(e) }),
  });
  const reload = useMutation({
    mutationFn: async () => {
      if (run.instance) await api.post(`/instances/${run.instance.id.split("/").map(seg).join("/")}/stop`);
      await api.post(`/models/${seg(id)}/start`);
    },
    onSuccess: () => {
      toast.success("Reloading with the new settings");
      qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => toast.error("Couldn't reload", { description: errorMessage(e) }),
  });

  if (!canRead) {
    return (
      <Card>
        <Empty
          title="Permission required"
          action={
            <Link to="/models" className="text-[13px] font-medium text-accent hover:underline">
              Back to models
            </Link>
          }
        >
          You don&apos;t have permission to view models.
        </Empty>
      </Card>
    );
  }
  if (m.isLoading) return <Skeleton className="h-64" />;
  if (m.isError || !m.data) {
    const notFound = m.error instanceof ApiError && m.error.status === 404;
    return (
      <Card>
        <Empty
          title={notFound ? "That model doesn't exist" : "Couldn't load the model"}
          action={
            <Link to="/models" className="text-[13px] font-medium text-accent hover:underline">
              Back to models
            </Link>
          }
        >
          {notFound ? "It may have been deleted." : errorMessage(m.error)}
        </Empty>
      </Card>
    );
  }
  const model = m.data;
  const live = run.state === "loaded" || run.state === "idle";
  return (
    <div>
      <Link to="/models" className="mb-3 inline-flex items-center gap-1 text-[13px] text-muted hover:text-fg">
        <ArrowLeft className="size-3.5" /> Models
      </Link>
      <div className="mb-5 flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="flex flex-wrap items-center gap-2.5 text-xl font-semibold tracking-tight">
            <span className="truncate">{model.name}</span>
            <StateBadge state={run.state} />
          </h1>
          <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-muted">
            {model.name !== model.id ? <span className="font-mono break-all">{model.id}</span> : null}
            <Badge>{model.install_id}</Badge>
            {model.tags.map((t) => (
              <Badge key={t}>{t}</Badge>
            ))}
          </div>
          {run.state === "failed" && run.instance?.error ? (
            <div className="mt-2 max-w-3xl space-y-1">
              <p className="text-[13px] text-bad">{run.instance.error}</p>
              {run.instance.output ? (
                <details className="text-xs text-muted">
                  <summary className="cursor-pointer select-none">Show the engine's output</summary>
                  <pre className="mt-1 max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-[3px] bg-raised p-2 font-mono text-[11px] text-fg">{run.instance.output}</pre>
                </details>
              ) : null}
            </div>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <LoadButton modelId={id} size="md" />
          {opsOn ? <ShareButton kind="model" modelId={id} /> : null}
          {canEdit ? (
            <>
              {rawOn ? (
                <Button
                  variant="outline"
                  onClick={() => {
                    setDupId(`${model.id}-copy`);
                    setDupOpen(true);
                  }}
                >
                  <Copy /> Duplicate
                </Button>
              ) : null}
              <Confirm
                danger
                title={`Delete ${model.name}?`}
                description="This removes the model entry and its settings. The downloaded files stay on disk. Apps using this model name will stop working."
                confirmLabel="Delete model"
                onConfirm={() => del.mutateAsync()}
                trigger={
                  <Button variant="outline" aria-label="Delete model">
                    <Trash2 /> Delete
                  </Button>
                }
              />
            </>
          ) : null}
        </div>
      </div>

      <div className="mb-4 empty:hidden">
        <ModelCostLine model={id} />
      </div>
      {installs.data && !installs.data.some((i) => i.id === model.install_id) ? (
        <div className="mb-4 rounded-[3px] bg-bad-soft px-4 py-3 text-[13px] text-bad">
          <p className="font-medium">This model needs an engine</p>
          <p>
            Its engine, {model.install_id}, isn&rsquo;t installed any more. Install it again from the <Link to="/catalog" className="underline">catalog</Link> (name the install{" "}
            <span className="font-mono">{model.install_id}</span>) and the model works as before.
          </p>
        </div>
      ) : null}
      <DownloadBanner model={model} check={check.data} downloads={downloads} />
      {check.data ? <ProblemList problems={check.data.problems} /> : null}

      <Tabs value={activeTab} onValueChange={setTab}>
        <TabsList className="mb-4">
          <TabsTrigger value="settings">
            <Settings2 /> Settings
          </TabsTrigger>
          {canLoad ? (
            <TabsTrigger value="test">
              <FlaskConical /> Test
            </TabsTrigger>
          ) : null}
          <TabsTrigger value="files">
            <FileText /> Files
          </TabsTrigger>
          {opsOn ? (
            <TabsTrigger value="plan">
              <ListChecks /> Plan
            </TabsTrigger>
          ) : null}
          <TabsTrigger value="details">
            <StickyNote /> Details
          </TabsTrigger>
        </TabsList>
        <TabsContent value="settings">
          <ParamsEditor model={model} reload={{ loaded: live, run: () => reload.mutate(), busy: reload.isPending }} />
        </TabsContent>
        <TabsContent value="test">
          <Card>
            <CardHeader title="Try it out" description="Send a prompt to this model. If it isn't loaded yet, llbox loads it first (this can take a moment)." />
            <CardBody>
              <PromptTester models={[id]} defaultModel={id} />
            </CardBody>
          </Card>
        </TabsContent>
        <TabsContent value="files">
          <FilesTab model={model} check={check.data} />
        </TabsContent>
        {opsOn ? (
          <TabsContent value="plan">
            <PlanTab id={id} />
          </TabsContent>
        ) : null}
        <TabsContent value="details">
          <DetailsTab model={model} />
        </TabsContent>
      </Tabs>

      <Dialog open={dupOpen} onOpenChange={setDupOpen}>
        <DialogContent
          title={`Duplicate ${model.name}`}
          description="Creates a new model with the same engine, tags, files, and settings."
          footer={
            <>
              <Button variant="ghost" onClick={() => setDupOpen(false)}>
                Cancel
              </Button>
              <Button
                variant="primary"
                loading={duplicate.isPending}
                disabled={!dupValid}
                onClick={() => duplicate.mutate()}
              >
                Create duplicate
              </Button>
            </>
          }
        >
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (dupValid && !duplicate.isPending) duplicate.mutate();
            }}
          >
            <Field
              label="New model ID"
              htmlFor="dup-model-id"
              help="Letters, digits, and . _ : + - (must differ from the original)."
              error={dupId && !dupValid ? (dupId === id ? "Choose a different ID from the original model." : "Use letters, digits, and . _ : + - starting with a letter or digit.") : undefined}
            >
              <Input
                id="dup-model-id"
                value={dupId}
                onChange={(e) => setDupId(e.target.value)}
                autoFocus
                autoComplete="off"
                className="font-mono text-[13px]"
              />
            </Field>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
