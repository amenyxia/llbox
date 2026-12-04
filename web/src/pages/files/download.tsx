import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, CheckCircle2, Download, ExternalLink, FolderOpen, Heart, KeyRound, Plus, Search, TerminalSquare, XCircle } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useTasks } from "@/lib/queries";
import type { Task } from "@/lib/types";
import { cn, formatBytes, formatNumber, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Field, Input } from "@/components/ui/input";
import { Empty, Progress, Skeleton } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";
import type { AddModelInitial } from "@/pages/models/add-dialog";

type HFStatus = { cli: string; cli_found: boolean; token_set: boolean; models_dir: string };
type Repo = { id: string; downloads: number; likes: number; tags: string[]; gated: boolean; last_modified: string };
type RepoFile = { path: string; size: number };
type Quant = { name: string; files: RepoFile[]; size: number; fits_vram: boolean | null };
type RepoFiles = { repo: string; vram: number; files: { quants: Quant[]; mmproj: RepoFile[]; other: RepoFile[] } };
type DownloadJob = { taskId: string; repo: string; dest: string; include: string[] };

const repoRe = /^[\w.-]+\/[\w.-]+$/;

/** Follow one task (live via the task events, with a slow poll as backup). */
function useTask(id: string | undefined) {
  return useQuery({
    queryKey: ["task", id],
    enabled: !!id,
    queryFn: () => api.get<Task>(`/tasks/${seg(id!)}`),
    refetchInterval: (q) => (q.state.data?.status === "running" ? 3000 : false),
  });
}

function TaskProgress({ task }: { task: Task }) {
  const tone = task.status === "failed" ? "bad" : task.status === "done" ? "ok" : "accent";
  return (
    <div className="space-y-1.5">
      <Progress value={task.status === "done" ? 1 : task.progress} tone={tone} />
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
        <span>
          {task.status === "running"
            ? task.progress != null
              ? `${Math.round(task.progress * 100)}%${task.step ? ` · ${task.step}` : ""}`
              : task.step || "Working…"
            : task.status === "done"
              ? "Finished"
              : task.status === "failed"
                ? "Failed"
                : task.status === "canceled"
                  ? "Canceled"
                  : "Interrupted"}
        </span>
        <span>{timeAgo(task.started)}</span>
      </div>
      {task.error ? <p className="text-[13px] text-bad">{task.error}</p> : null}
    </div>
  );
}

function StatusCard({ canManage }: { canManage: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["hf", "status"], queryFn: () => api.get<HFStatus>("/hf/status") });
  const [installId, setInstallId] = useState<string>();
  const install = useTask(installId);
  const [token, setToken] = useState("");
  const [editing, setEditing] = useState(false);

  useEffect(() => {
    if (install.data && install.data.status !== "running") qc.invalidateQueries({ queryKey: ["hf", "status"] });
  }, [install.data, qc]);

  const startInstall = useMutation({
    mutationFn: () => api.post<{ task: Task }>("/hf/cli/install"),
    onSuccess: (r) => setInstallId(r.task.id),
    onError: (e) => toast.error("Couldn't start the install", { description: errorMessage(e) }),
  });
  const saveToken = useMutation({
    mutationFn: (t: string) => api.put("/hf/token", { token: t }),
    onSuccess: (_, t) => {
      toast.success(t ? "Token saved" : "Token removed");
      setToken("");
      setEditing(false);
      qc.invalidateQueries({ queryKey: ["hf"] });
    },
    onError: (e) => toast.error("Couldn't save the token", { description: errorMessage(e) }),
  });

  if (q.isLoading) return <Skeleton className="h-28" />;
  if (!q.data) return null;
  const s = q.data;
  return (
    <Card>
      <CardHeader title="Hugging Face" description="Where most models are downloaded from. You need the download tool; a token is only needed for private or restricted models." />
      <CardBody className="grid gap-4 md:grid-cols-2">
        <div className="space-y-2">
          <div className="flex items-center gap-2 text-[13px] font-medium">
            <TerminalSquare className="size-4 text-muted" /> Download tool (hf)
            {s.cli_found ? <Badge tone="ok">installed</Badge> : <Badge tone="warn">not installed</Badge>}
          </div>
          {s.cli_found ? (
            <p className="truncate font-mono text-xs text-muted" title={s.cli}>
              {s.cli}
            </p>
          ) : (
            <>
              <p className="text-[13px] text-muted">llbox needs Hugging Face&rsquo;s small command-line tool to download files. It can install it for you.</p>
              {install.data ? <TaskProgress task={install.data} /> : null}
              {canManage ? (
                <Button size="sm" variant="primary" loading={startInstall.isPending || install.data?.status === "running"} onClick={() => startInstall.mutate()}>
                  <Download /> Install the tool
                </Button>
              ) : null}
            </>
          )}
        </div>
        <div className="space-y-2">
          <div className="flex items-center gap-2 text-[13px] font-medium">
            <KeyRound className="size-4 text-muted" /> Access token
            {s.token_set ? <Badge tone="ok">set</Badge> : <Badge>not set</Badge>}
          </div>
          {!canManage ? (
            <p className="text-xs text-muted">You need file-management permission to set or replace the Hugging Face token.</p>
          ) : editing || !s.token_set ? (
            <form
              className="flex flex-wrap gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (token.trim()) saveToken.mutate(token.trim());
              }}
            >
              <Input type="password" autoComplete="off" aria-label="Hugging Face token" placeholder="hf_…" value={token} onChange={(e) => setToken(e.target.value)} className="min-w-0 flex-1 basis-40" />
              <Button type="submit" size="md" variant="outline" loading={saveToken.isPending} disabled={!token.trim()}>
                Save token
              </Button>
            </form>
          ) : (
            <div className="flex gap-2">
              <Button size="sm" variant="outline" onClick={() => setEditing(true)}>
                Replace
              </Button>
              <Button size="sm" variant="ghost" loading={saveToken.isPending} onClick={() => saveToken.mutate("")}>
                Remove
              </Button>
            </div>
          )}
          <p className="text-xs text-muted">
            Create one at huggingface.co/settings/tokens (read access is enough). It&rsquo;s stored encrypted and never shown again.
          </p>
        </div>
      </CardBody>
    </Card>
  );
}

function quantNote(name: string): string {
  const n = name.toUpperCase();
  if (/^(BF16|F16|FP16|F32|FP32)$/.test(n)) return "Full quality, very large";
  if (/Q8/.test(n)) return "Near-original quality";
  if (/Q6/.test(n)) return "Very high quality";
  if (/Q5/.test(n)) return "High quality";
  if (/Q4/.test(n)) return "Good balance";
  if (/Q3|IQ3/.test(n)) return "Smaller, some quality loss";
  if (/Q2|IQ2|IQ1/.test(n)) return "Tiny, noticeable quality loss";
  return "";
}

function RepoPicker({
  repo, canManage, onStarted,
}: {
  repo: string;
  canManage: boolean;
  onStarted: (j: DownloadJob) => void;
}) {
  const q = useQuery({ queryKey: ["hf", "files", repo], queryFn: () => api.get<RepoFiles>("/hf/files", { repo }), retry: false });
  const [quant, setQuant] = useState("");
  const [mm, setMm] = useState<Set<string>>(new Set());
  const [dest, setDest] = useState(repo);
  const [highPerf, setHighPerf] = useState(false);
  useEffect(() => {
    setQuant("");
    setMm(new Set());
    setDest(repo);
  }, [repo]);

  const quants = q.data?.files.quants ?? [];
  const mmproj = q.data?.files.mmproj ?? [];
  const chosen = quants.find((x) => x.name === quant);
  useEffect(() => {
    if (!quant && quants.length) {
      const rec = quants.find((x) => /^(UD-)?Q4_K_M$/.test(x.name)) ?? quants.find((x) => /Q4/.test(x.name)) ?? quants[0];
      setQuant(rec.name);
    }
  }, [quants, quant]);

  const include = useMemo(() => [...(chosen?.files.map((f) => f.path) ?? []), ...mm], [chosen, mm]);
  const total = (chosen?.size ?? 0) + mmproj.filter((f) => mm.has(f.path)).reduce((a, f) => a + f.size, 0);
  const start = useMutation({
    mutationFn: () => api.post<{ task: Task; dest: string }>("/hf/download", { repo, include, dest: dest.trim() || undefined, high_perf: highPerf }),
    onSuccess: (r) => {
      toast.success("Download started");
      onStarted({ taskId: r.task.id, repo, dest: r.dest, include });
    },
    onError: (e) => toast.error("Couldn't start the download", { description: errorMessage(e) }),
  });

  return (
    <Card className="animate-in">
      <CardHeader
        title={repo}
        description="Pick one version to download."
        actions={
          <a href={`https://huggingface.co/${repo}`} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-xs text-muted hover:text-fg">
            View on Hugging Face <ExternalLink className="size-3" />
          </a>
        }
      />
      <CardBody className="space-y-4">
        {q.isLoading ? (
          <Skeleton className="h-40" />
        ) : q.isError ? (
          <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : quants.length === 0 ? (
          <Empty title="No GGUF files in this repository">llbox runs GGUF models. Try a repository whose name ends in &ldquo;-GGUF&rdquo;.</Empty>
        ) : (
          <>
            <p className="rounded-xl bg-raised/60 px-3 py-2 text-[13px] leading-relaxed text-muted">
              Each row is the same model squeezed to a different size (a &ldquo;quantization&rdquo;). <b className="text-fg">Smaller</b> files load faster and need less memory;{" "}
              <b className="text-fg">larger</b> ones stay closer to the original quality. Q4 is a good starting point.
            </p>
            <div role="radiogroup" aria-label="Quantization" className="overflow-hidden rounded-xl border border-line">
              {quants.map((x) => {
                const on = x.name === quant;
                return (
                  <button
                    key={x.name}
                    type="button"
                    role="radio"
                    aria-checked={on}
                    onClick={() => setQuant(x.name)}
                    className={cn("flex w-full flex-wrap items-center gap-x-3 gap-y-1 border-t border-line px-3 py-2.5 text-left first:border-t-0 hover:bg-raised/60", on && "bg-accent-soft/60")}
                  >
                    <span className={cn("grid size-4 shrink-0 place-items-center rounded-full border", on ? "border-accent bg-accent text-accent-fg" : "border-line-strong")}>
                      {on ? <Check className="size-3" /> : null}
                    </span>
                    <span className="w-28 shrink-0 font-mono text-[13px] font-medium">{x.name}</span>
                    <span className="w-20 shrink-0 text-[13px] tabular">{formatBytes(x.size)}</span>
                    <span className="min-w-0 flex-1 basis-40 text-xs text-muted">{quantNote(x.name)}</span>
                    {x.files.length > 1 ? <Badge>{x.files.length} parts</Badge> : null}
                    {x.fits_vram === true ? (
                      <Tooltip content="Should fit in your graphics card memory, which is the fastest way to run it.">
                        <Badge tone="ok">fits GPU</Badge>
                      </Tooltip>
                    ) : x.fits_vram === false ? (
                      <Tooltip content="Too big for your graphics card memory. It can still run using system memory, but slower.">
                        <Badge tone="warn">too big for GPU</Badge>
                      </Tooltip>
                    ) : null}
                  </button>
                );
              })}
            </div>

            {mmproj.length > 0 ? (
              <div className="space-y-1.5">
                <div className="text-[13px] font-medium">Vision files (optional)</div>
                <p className="text-xs text-muted">Only needed if you want the model to understand images. Pick one that matches your version if there are several.</p>
                {mmproj.map((f) => (
                  <label key={f.path} className="flex cursor-pointer items-center gap-2.5 rounded-lg px-2 py-1.5 text-[13px] hover:bg-raised/60">
                    <input
                      type="checkbox"
                      className="size-4 accent-[var(--color-accent)]"
                      checked={mm.has(f.path)}
                      onChange={(e) =>
                        setMm((s) => {
                          const n = new Set(s);
                          if (e.target.checked) n.add(f.path);
                          else n.delete(f.path);
                          return n;
                        })
                      }
                    />
                    <span className="min-w-0 flex-1 truncate font-mono text-[12px]" title={f.path}>
                      {f.path}
                    </span>
                    <span className="text-xs text-muted tabular">{formatBytes(f.size)}</span>
                  </label>
                ))}
              </div>
            ) : null}

            <div className="grid gap-4 sm:grid-cols-[1fr_auto] sm:items-end">
              <Field label="Save into folder" htmlFor="dl-dest" help="Inside your models folder. Created if needed.">
                <Input id="dl-dest" value={dest} onChange={(e) => setDest(e.target.value)} className="font-mono text-[12px]" />
              </Field>
              <label className="flex items-center gap-2.5 pb-1 text-[13px]">
                <Switch checked={highPerf} onChange={setHighPerf} label="High-performance mode" />
                <Tooltip content="Uses all your connection and CPU for the fastest possible download. Great on a fast line; may slow other things down while it runs.">
                  <span className="cursor-help underline decoration-dotted underline-offset-2">High-performance</span>
                </Tooltip>
              </label>
            </div>
            <div className="flex flex-wrap items-center justify-end gap-3">
              <span className="text-[13px] text-muted">Download size: {formatBytes(total)}</span>
              <Button variant="primary" loading={start.isPending} disabled={!canManage || !chosen} onClick={() => start.mutate()}>
                <Download /> Download
              </Button>
            </div>
          </>
        )}
      </CardBody>
    </Card>
  );
}

function ActiveDownload({ job, onAddModel, onOpenFolder, onClose }: { job: DownloadJob; onAddModel: (i: AddModelInitial) => void; onOpenFolder: (p: string) => void; onClose: () => void }) {
  const t = useTask(job.taskId);
  const done = t.data?.status === "done";
  const qc = useQueryClient();
  useEffect(() => {
    if (done) qc.invalidateQueries({ queryKey: ["files"] });
  }, [done, qc]);
  const addModel = () => {
    const shard = /-(\d{5})-of-\d{5}\.gguf$/i;
    onAddModel({
      files: job.include.map((p) => {
        const s = shard.exec(p);
        // Saved where hf:// references point: keep the source, so the model's
        // settings work on other computers (which download it themselves).
        const path = job.dest === job.repo ? `hf://${job.repo}/${p}` : `${job.dest}/${p}`;
        return { path, role: /mmproj/i.test(p) ? "mmproj" : s && s[1] !== "00001" ? "other" : "model" };
      }),
    });
  };
  return (
    <Card className="animate-in">
      <CardHeader
        title={t.data?.title ?? `Download ${job.repo}`}
        description={`Saving into ${job.dest}`}
        icon={done ? <CheckCircle2 className="text-ok" /> : t.data?.status === "failed" ? <XCircle className="text-bad" /> : <Download />}
        actions={
          t.data && t.data.status !== "running" ? (
            <Button size="sm" variant="ghost" onClick={onClose}>
              Dismiss
            </Button>
          ) : undefined
        }
      />
      <CardBody className="space-y-3">
        {t.data ? <TaskProgress task={t.data} /> : <Skeleton className="h-8" />}
        {done ? (
          <div className="flex flex-wrap gap-2">
            <Button variant="primary" onClick={addModel}>
              <Plus /> Add as model
            </Button>
            <Button variant="outline" onClick={() => onOpenFolder(job.dest)}>
              <FolderOpen /> Show in files
            </Button>
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}

function RecentDownloads({ onOpenFolder, canManage, skip }: { onOpenFolder: (p: string) => void; canManage: boolean; skip?: string }) {
  const q = useTasks({ kind: "download", limit: 10 });
  const qc = useQueryClient();
  const cancel = useMutation({
    mutationFn: (id: string) => api.post(`/tasks/${seg(id)}/cancel`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["tasks"] }),
    onError: (e) => toast.error("Couldn't cancel", { description: errorMessage(e) }),
  });
  const list = (q.data ?? []).filter((t) => t.id !== skip);
  return (
    <Card>
      <CardHeader title="Recent downloads" />
      <CardBody>
        {q.isLoading ? (
          <Skeleton className="h-16" />
        ) : list.length === 0 ? (
          <p className="text-[13px] text-muted">Nothing downloaded yet.</p>
        ) : (
          <ul className="divide-y divide-line">
            {list.map((t) => (
              <li key={t.id} className="space-y-1.5 py-2.5 first:pt-0 last:pb-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{t.title}</span>
                  <Badge tone={t.status === "done" ? "ok" : t.status === "running" ? "accent" : t.status === "failed" ? "bad" : "neutral"}>{t.status}</Badge>
                  {t.target ? (
                    <Button size="sm" variant="ghost" onClick={() => onOpenFolder(t.target)}>
                      <FolderOpen /> Open
                    </Button>
                  ) : null}
                  {t.status === "running" && canManage ? (
                    <Button size="sm" variant="ghost" loading={cancel.isPending && cancel.variables === t.id} onClick={() => cancel.mutate(t.id)}>
                      Cancel
                    </Button>
                  ) : null}
                </div>
                {t.status === "running" ? <TaskProgress task={t} /> : <p className="text-xs text-muted">{t.error ? <span className="text-bad">{t.error}</span> : timeAgo(t.started)}</p>}
              </li>
            ))}
          </ul>
        )}
      </CardBody>
    </Card>
  );
}

export function Downloader({ canManage, onOpenFolder, onAddModel }: { canManage: boolean; onOpenFolder: (p: string) => void; onAddModel: (i: AddModelInitial) => void }) {
  const [text, setText] = useState("");
  const [term, setTerm] = useState("");
  const [repo, setRepo] = useState("");
  const [job, setJob] = useState<DownloadJob | null>(null);
  const search = useQuery({
    queryKey: ["hf", "search", term],
    enabled: term.length > 0,
    queryFn: async () => (await api.get<{ repos: Repo[] }>("/hf/search", { q: term })).repos,
    retry: false,
  });
  const direct = repoRe.test(text.trim());
  return (
    <div className="space-y-4">
      <StatusCard canManage={canManage} />

      {job ? <ActiveDownload job={job} onAddModel={onAddModel} onOpenFolder={onOpenFolder} onClose={() => setJob(null)} /> : null}

      <Card>
        <CardHeader title="Find a model" description="Search Hugging Face. Adding “GGUF” to your search finds files llbox can run." />
        <CardBody className="space-y-3">
          <form
            className="flex flex-wrap gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (direct) setRepo(text.trim());
              else setTerm(text.trim());
            }}
          >
            <div className="relative min-w-0 flex-1 basis-56">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
              <Input value={text} onChange={(e) => setText(e.target.value)} placeholder="e.g. qwen3 gguf, or owner/name" aria-label="Search Hugging Face" className="pl-8" />
            </div>
            <Button type="submit" variant="primary" disabled={!text.trim()} loading={search.isFetching}>
              {direct ? "Open repository" : "Search"}
            </Button>
          </form>
          {search.isError ? <p className="text-[13px] text-bad">{errorMessage(search.error)}</p> : null}
          {search.data && search.data.length === 0 ? <p className="text-[13px] text-muted">No repositories found. Try different words.</p> : null}
          {search.data && search.data.length > 0 ? (
            <ul className="overflow-hidden rounded-xl border border-line">
              {search.data.map((r) => (
                <li key={r.id} className="border-t border-line first:border-t-0">
                  <button
                    type="button"
                    onClick={() => setRepo(r.id)}
                    className={cn("flex w-full flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 text-left hover:bg-raised/60", repo === r.id && "bg-accent-soft/60")}
                  >
                    <span className="min-w-0 flex-1 basis-56 truncate text-[13px] font-medium">{r.id}</span>
                    {r.gated ? (
                      <Tooltip content="You need to accept the model's terms on Hugging Face and set an access token.">
                        <Badge tone="warn">gated</Badge>
                      </Tooltip>
                    ) : null}
                    <span className="flex items-center gap-1 text-xs text-muted tabular">
                      <Download className="size-3" /> {formatNumber(r.downloads, 0)}
                    </span>
                    <span className="flex items-center gap-1 text-xs text-muted tabular">
                      <Heart className="size-3" /> {formatNumber(r.likes, 0)}
                    </span>
                    <span className="text-xs text-faint">{timeAgo(r.last_modified)}</span>
                  </button>
                </li>
              ))}
            </ul>
          ) : null}
        </CardBody>
      </Card>

      {repo ? <RepoPicker repo={repo} canManage={canManage} onStarted={setJob} /> : null}

      <RecentDownloads onOpenFolder={onOpenFolder} canManage={canManage} skip={job?.taskId} />
    </div>
  );
}
