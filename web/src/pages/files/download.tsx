import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Download,
  ExternalLink,
  FolderOpen,
  Heart,
  KeyRound,
  Plus,
  Search,
  SlidersHorizontal,
  TerminalSquare,
  X,
  XCircle,
} from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useHardware, useTasks } from "@/lib/queries";
import type { Task } from "@/lib/types";
import { cn, formatBytes, formatNumber, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Field, Input } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";
import type { AddModelInitial } from "@/pages/models/add-dialog";
import type { PickedFile } from "@/pages/models/file-picker";
import { TaskProgress, useTask } from "../engines/shared";

type HFStatus = { cli: string; cli_found: boolean; token_set: boolean; models_dir: string };
export type Repo = { id: string; downloads: number; likes: number; tags: string[]; gated: boolean; last_modified: string };
type RepoFile = { path: string; size: number };
type Quant = { name: string; files: RepoFile[]; size: number; fits_vram: boolean | null };
type RepoFiles = { repo: string; vram: number; files: { quants: Quant[]; mmproj: RepoFile[]; other: RepoFile[] } };
export type DownloadJob = { taskId: string; repo: string; revision?: string; dest: string; include: string[] };

export type ParsedHfInput = {
  repo: string;
  revision?: string;
  file?: string;
};

export type RepoFormat = "GGUF" | "MLX" | "safetensors";
type SearchSort = "downloads" | "likes" | "recent";
type SearchFilter = "all" | "gguf" | "non-gguf";

const REPO_RE = /^[A-Za-z0-9][A-Za-z0-9._-]*\/[A-Za-z0-9][A-Za-z0-9._-]*$/;
const NON_MODEL_HF_PREFIXES = new Set(["datasets", "spaces", "docs", "blog", "settings", "organizations", "models"]);

function decodeSafe(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

/**
 * Parses pasted or typed Hugging Face references:
 * - owner/repo or owner/repo@revision
 * - https://huggingface.co/owner/repo
 * - https://huggingface.co/owner/repo/tree/branch-name
 * - https://huggingface.co/owner/repo/blob/branch-name/path/to/file
 * - hf://owner/repo or hf://owner/repo/file.gguf
 */
export function parseHfInput(raw: string): ParsedHfInput | null {
  const s = raw.trim();
  if (!s || /\s/.test(s)) return null;

  if (s.startsWith("hf://")) {
    const rest = s.slice(5).replace(/[?#].*$/, "").replace(/\/+$/, "");
    const parts = rest.split("/");
    if (parts.length < 2 || !parts[0] || !parts[1]) return null;
    const owner = parts[0];
    let name = parts[1];
    let revision: string | undefined;
    const at = name.indexOf("@");
    if (at !== -1) {
      revision = name.slice(at + 1) || undefined;
      name = name.slice(0, at);
    }
    const repo = `${owner}/${name}`;
    if (!REPO_RE.test(repo)) return null;
    const file = parts.length > 2 ? parts.slice(2).join("/") : undefined;
    return { repo, ...(revision ? { revision } : {}), ...(file ? { file } : {}) };
  }

  const urlMatch = /^(?:https?:\/\/)?(?:www\.)?(?:huggingface\.co|hf\.co)\/(.+)$/i.exec(s);
  if (urlMatch) {
    const pathOnly = urlMatch[1].replace(/[?#].*$/, "").replace(/\/+$/, "");
    const parts = pathOnly.split("/").filter(Boolean);
    if (parts.length < 2) return null;
    if (NON_MODEL_HF_PREFIXES.has(parts[0].toLowerCase())) return null;
    const owner = decodeSafe(parts[0]);
    const name = decodeSafe(parts[1]);
    const repo = `${owner}/${name}`;
    if (!REPO_RE.test(repo)) return null;
    const kind = parts[2]?.toLowerCase();
    if (kind === "tree" && parts.length >= 4) {
      const revision = parts.slice(3).map(decodeSafe).join("/");
      return { repo, revision };
    }
    if ((kind === "blob" || kind === "resolve") && parts.length >= 4) {
      const revision = decodeSafe(parts[3]);
      const file = parts.length >= 5 ? parts.slice(4).map(decodeSafe).join("/") : undefined;
      return { repo, revision, ...(file ? { file } : {}) };
    }
    return { repo };
  }

  const cleaned = s.replace(/\/+$/, "");
  const at = cleaned.indexOf("@");
  if (at !== -1) {
    const repo = cleaned.slice(0, at);
    const revision = cleaned.slice(at + 1);
    if (REPO_RE.test(repo) && revision) return { repo, revision };
    return null;
  }
  if (REPO_RE.test(cleaned)) return { repo: cleaned };
  return null;
}

/** Derives format badges from a Hugging Face search hit's tags and repo id. */
export function detectRepoFormats(repo: Pick<Repo, "id" | "tags">): RepoFormat[] {
  const tags = new Set((repo.tags ?? []).map((t) => t.toLowerCase()));
  const idLower = repo.id.toLowerCase();
  const out: RepoFormat[] = [];
  if (tags.has("gguf") || /(?:^|[-_./])gguf(?:$|[-_./])/.test(idLower)) out.push("GGUF");
  if (tags.has("mlx") || idLower.startsWith("mlx-community/") || /(?:^|[-_./])mlx(?:$|[-_./])/.test(idLower)) out.push("MLX");
  if (tags.has("safetensors") || /safetensors/.test(idLower)) out.push("safetensors");
  return out;
}

const WEIGHT_EXT_RE = /\.(safetensors|bin|pt|pth|ckpt|onnx)$/i;
const CONFIG_EXT_RE = /\.(json|txt|model|tiktoken|jinja)$/i;
const DOC_NAME_RE = /^(readme|license|licence|notice|copying|changelog|authors|contributing)(\.|$)/i;

/** Returns true for model weights and runtime configs/tokenizers, excluding git metadata and docs. */
export function isModelWeightOrConfig(filePath: string): boolean {
  const lower = filePath.toLowerCase();
  const base = lower.split("/").pop() ?? "";
  if (!base || base.startsWith(".git")) return false;
  if (lower.startsWith("docs/") || lower.includes("/docs/")) return false;
  if (DOC_NAME_RE.test(base)) return false;
  return WEIGHT_EXT_RE.test(base) || CONFIG_EXT_RE.test(base);
}

/** Suggests a valid llbox model ID from a repository name (e.g. "Qwen/Qwen3-8B" -> "Qwen3-8B"). */
export function suggestRepoModelId(repo: string): string {
  const raw = repo.split("/").pop() ?? repo;
  return raw
    .replace(/[^A-Za-z0-9._:+-]/g, "-")
    .replace(/^[^A-Za-z0-9]+/, "")
    .slice(0, 128);
}

function toModelFilePath(job: DownloadJob, filePath: string): string {
  const rev = job.revision?.trim();
  const revPart = rev && rev !== "main" ? `@${rev}` : "";
  if (job.dest === job.repo && !revPart) return `hf://${job.repo}/${filePath}`;
  if (job.dest === `${job.repo}${revPart}`) return `hf://${job.repo}${revPart}/${filePath}`;
  return `${job.dest}/${filePath}`;
}

function pickPrimaryNonGgufFile(paths: string[]): string | undefined {
  const baseOf = (p: string) => (p.split("/").pop() ?? "").toLowerCase();
  return (
    paths.find((p) => baseOf(p) === "model.safetensors") ??
    paths.find((p) => /-00001-of-\d+\.safetensors$/i.test(p)) ??
    paths.find((p) => /\.safetensors$/i.test(p)) ??
    paths.find((p) => WEIGHT_EXT_RE.test(p)) ??
    paths.find((p) => !/\.json$/i.test(p) && !/\.txt$/i.test(p)) ??
    paths[0]
  );
}

/** Builds AddModelDialog initial payload for either GGUF or non-GGUF downloads. */
export function buildModelInitial(job: DownloadJob): AddModelInitial {
  const hasGguf = job.include.some((p) => /\.gguf$/i.test(p));
  if (hasGguf) {
    const shard = /-(\d{5})-of-\d{5}\.gguf$/i;
    let primaryAssigned = false;
    const files: PickedFile[] = job.include.map((p) => {
      const path = toModelFilePath(job, p);
      if (/mmproj/i.test(p)) return { path, role: "mmproj" };
      if (!/\.gguf$/i.test(p)) return { path, role: "other" };
      const s = shard.exec(p);
      if (s && s[1] !== "00001") return { path, role: "other" };
      if (!s && primaryAssigned) return { path, role: "other" };
      primaryAssigned = true;
      return { path, role: "model" };
    });
    return { files };
  }

  const primary = pickPrimaryNonGgufFile(job.include);
  const files: PickedFile[] = job.include.map((p) => {
    const path = toModelFilePath(job, p);
    if (/mmproj/i.test(p)) return { path, role: "mmproj" };
    return { path, role: p === primary ? "model" : "other" };
  });
  const id = suggestRepoModelId(job.repo);
  return { ...(id ? { id } : {}), files };
}

function StatusBar({ canManage }: { canManage: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["hf", "status"], queryFn: () => api.get<HFStatus>("/hf/status") });
  const [installId, setInstallId] = useState<string>();
  const install = useTask(installId);
  const [token, setToken] = useState("");
  const [editing, setEditing] = useState(false);
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);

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

  if (q.isLoading) return <Skeleton className="h-9" />;
  if (!q.data) return null;
  const s = q.data;
  const expanded = manualOpen ?? !s.cli_found;

  return (
    <div className="border-b border-line pb-3">
      <div className="flex flex-wrap items-center justify-between gap-3 text-[12.5px]">
        <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1.5">
          <span className="inline-flex items-center gap-1.5">
            <TerminalSquare className="size-3.5 text-muted" />
            <span className="text-muted">hf CLI</span>
            <Badge tone={s.cli_found ? "ok" : "warn"}>{s.cli_found ? "installed" : "not installed"}</Badge>
          </span>
          <span className="inline-flex items-center gap-1.5">
            <KeyRound className="size-3.5 text-muted" />
            <span className="text-muted">Token</span>
            <Badge tone={s.token_set ? "ok" : "neutral"}>{s.token_set ? "set" : "not set"}</Badge>
          </span>
          <span className="inline-flex min-w-0 items-center gap-1.5">
            <FolderOpen className="size-3.5 shrink-0 text-muted" />
            <span className="truncate font-mono text-[12px] text-fg" title={s.models_dir}>
              {s.models_dir}
            </span>
          </span>
        </div>
        <Button
          size="sm"
          variant="ghost"
          onClick={() => setManualOpen(!expanded)}
          aria-expanded={expanded}
        >
          <SlidersHorizontal className="size-3.5" />
          Configure
          {expanded ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
        </Button>
      </div>

      {expanded ? (
        <div className="mt-3 grid gap-4 border-t border-line pt-3 md:grid-cols-2">
          <div className="space-y-2">
            <div className="flex items-center gap-2 text-[12.5px] font-medium">
              <TerminalSquare className="size-3.5 text-muted" /> Download tool (hf CLI)
            </div>
            {s.cli_found ? (
              <p className="truncate font-mono text-[12px] text-muted" title={s.cli}>
                {s.cli}
              </p>
            ) : (
              <>
                <p className="text-[12.5px] text-muted">Install the hf CLI to download models from Hugging Face.</p>
                {install.data ? <TaskProgress task={install.data} /> : null}
                {canManage ? (
                  <Button
                    size="sm"
                    variant="primary"
                    loading={startInstall.isPending || install.data?.status === "running"}
                    onClick={() => startInstall.mutate()}
                  >
                    <Download /> Install hf CLI
                  </Button>
                ) : (
                  <p className="text-xs text-muted">Requires file-management permission to install.</p>
                )}
              </>
            )}
          </div>
          <div className="space-y-2">
            <div className="flex items-center gap-2 text-[12.5px] font-medium">
              <KeyRound className="size-3.5 text-muted" /> Access token
            </div>
            {!canManage ? (
              <p className="text-xs text-muted">Requires file-management permission.</p>
            ) : editing || !s.token_set ? (
              <form
                className="flex flex-wrap gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (token.trim()) saveToken.mutate(token.trim());
                }}
              >
                <Input
                  type="password"
                  autoComplete="off"
                  aria-label="Hugging Face token"
                  placeholder="hf_…"
                  value={token}
                  onChange={(e) => setToken(e.target.value)}
                  className="h-8 min-w-0 flex-1 basis-40 font-mono text-[12px]"
                />
                <Button type="submit" size="sm" variant="outline" loading={saveToken.isPending} disabled={!token.trim()}>
                  Save token
                </Button>
                {s.token_set ? (
                  <Button type="button" size="sm" variant="ghost" onClick={() => setEditing(false)}>
                    Cancel
                  </Button>
                ) : null}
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
            <p className="text-xs text-muted">Read-only token from huggingface.co/settings/tokens (stored encrypted).</p>
          </div>
        </div>
      ) : null}
    </div>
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
  repo,
  initialRevision,
  preselectFile,
  canManage,
  onStarted,
}: {
  repo: string;
  initialRevision: string;
  preselectFile?: string;
  canManage: boolean;
  onStarted: (j: DownloadJob) => void;
}) {
  const canSystem = useCan("system.read");
  const hw = useHardware(canSystem);
  const diskFree = hw.data?.disk_free ?? 0;

  const [revInput, setRevInput] = useState(initialRevision || "main");
  const [revision, setRevision] = useState(initialRevision || "main");
  const [quant, setQuant] = useState("");
  const [mm, setMm] = useState<Set<string>>(new Set());
  const [otherExtra, setOtherExtra] = useState<Set<string>>(new Set());
  const [otherOpen, setOtherOpen] = useState(false);
  const [selectedFiles, setSelectedFiles] = useState<Set<string>>(new Set());
  const [fileFilter, setFileFilter] = useState("");
  const [dest, setDest] = useState(repo);
  const [highPerf, setHighPerf] = useState(false);
  const initializedKey = useRef("");

  useEffect(() => {
    const rev = initialRevision || "main";
    setRevInput(rev);
    setRevision(rev);
    setDest(repo);
    setFileFilter("");
  }, [repo, initialRevision]);

  useEffect(() => {
    const trimmed = revInput.trim() || "main";
    if (trimmed === revision) return;
    const t = setTimeout(() => setRevision(trimmed), 400);
    return () => clearTimeout(t);
  }, [revInput, revision]);

  useEffect(() => {
    setQuant("");
    setMm(new Set());
    setOtherExtra(new Set());
    setOtherOpen(false);
    setSelectedFiles(new Set());
    initializedKey.current = "";
  }, [repo, revision, preselectFile]);

  const q = useQuery({
    queryKey: ["hf", "files", repo, revision],
    queryFn: () => api.get<RepoFiles>("/hf/files", { repo, revision }),
    retry: false,
  });

  const quants = useMemo(() => q.data?.files.quants ?? [], [q.data]);
  const mmproj = useMemo(() => q.data?.files.mmproj ?? [], [q.data]);
  const other = useMemo(() => q.data?.files.other ?? [], [q.data]);
  const allNonGguf = useMemo(() => [...mmproj, ...other], [mmproj, other]);

  useEffect(() => {
    if (!q.data) return;
    const key = `${repo}@${revision}:${preselectFile ?? ""}`;
    if (initializedKey.current === key) return;
    initializedKey.current = key;

    if (quants.length > 0) {
      let pickedQuant = "";
      if (preselectFile) {
        const qMatch = quants.find((x) => x.files.some((f) => f.path === preselectFile));
        if (qMatch) pickedQuant = qMatch.name;
        else if (mmproj.some((f) => f.path === preselectFile)) setMm(new Set([preselectFile]));
        else if (other.some((f) => f.path === preselectFile)) {
          setOtherExtra(new Set([preselectFile]));
          setOtherOpen(true);
        }
      }
      if (!pickedQuant) {
        const rec = quants.find((x) => /^(UD-)?Q4_K_M$/.test(x.name)) ?? quants.find((x) => /Q4/.test(x.name)) ?? quants[0];
        pickedQuant = rec.name;
      }
      setQuant(pickedQuant);
    } else if (allNonGguf.length > 0) {
      if (preselectFile && allNonGguf.some((f) => f.path === preselectFile)) {
        setSelectedFiles(new Set([preselectFile]));
      } else {
        setSelectedFiles(new Set(allNonGguf.filter((f) => isModelWeightOrConfig(f.path)).map((f) => f.path)));
      }
    }
  }, [q.data, repo, revision, preselectFile, quants, mmproj, other, allNonGguf]);

  const chosen = quants.find((x) => x.name === quant);
  const isGgufRepo = quants.length > 0;

  const include = useMemo(() => {
    if (isGgufRepo) {
      return [...new Set([...(chosen?.files.map((f) => f.path) ?? []), ...mm, ...otherExtra])];
    }
    return allNonGguf.filter((f) => selectedFiles.has(f.path)).map((f) => f.path);
  }, [isGgufRepo, chosen, mm, otherExtra, allNonGguf, selectedFiles]);

  const total = useMemo(() => {
    if (isGgufRepo) {
      return (
        (chosen?.size ?? 0) +
        mmproj.filter((f) => mm.has(f.path)).reduce((a, f) => a + f.size, 0) +
        other.filter((f) => otherExtra.has(f.path)).reduce((a, f) => a + f.size, 0)
      );
    }
    return allNonGguf.filter((f) => selectedFiles.has(f.path)).reduce((a, f) => a + f.size, 0);
  }, [isGgufRepo, chosen, mmproj, mm, other, otherExtra, allNonGguf, selectedFiles]);

  const filteredFiles = useMemo(() => {
    const needle = fileFilter.trim().toLowerCase();
    if (!needle) return allNonGguf;
    return allNonGguf.filter((f) => f.path.toLowerCase().includes(needle));
  }, [allNonGguf, fileFilter]);

  const exceedsDisk = diskFree > 0 && total > diskFree;

  const start = useMutation({
    mutationFn: () =>
      api.post<{ task: Task; dest: string }>("/hf/download", {
        repo,
        revision,
        include,
        dest: dest.trim() || undefined,
        high_perf: highPerf,
      }),
    onSuccess: (r) => {
      toast.success("Download started");
      onStarted({ taskId: r.task.id, repo, revision, dest: r.dest, include });
    },
    onError: (e) => toast.error("Couldn't start the download", { description: errorMessage(e) }),
  });

  const toggleSet = (setter: React.Dispatch<React.SetStateAction<Set<string>>>, path: string, checked: boolean) => {
    setter((prev) => {
      const next = new Set(prev);
      if (checked) next.add(path);
      else next.delete(path);
      return next;
    });
  };

  return (
    <Card className="animate-in">
      <CardHeader
        title={<span className="font-mono">{repo}</span>}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex items-center gap-1.5">
              <label htmlFor="hf-revision" className="text-xs text-muted">
                Revision
              </label>
              <Input
                id="hf-revision"
                value={revInput}
                onChange={(e) => setRevInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    setRevision(revInput.trim() || "main");
                  }
                }}
                onBlur={() => setRevision(revInput.trim() || "main")}
                placeholder="main"
                aria-label="Revision or branch"
                className="h-7 w-32 px-2 font-mono text-[12px]"
              />
            </div>
            <a
              href={`https://huggingface.co/${repo}${revision && revision !== "main" ? `/tree/${encodeURIComponent(revision)}` : ""}`}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-xs text-muted hover:text-fg"
            >
              Hugging Face <ExternalLink className="size-3" />
            </a>
          </div>
        }
      />
      <CardBody className="space-y-4">
        {q.isLoading ? (
          <Skeleton className="h-40" />
        ) : q.isError ? (
          <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : !isGgufRepo && allNonGguf.length === 0 ? (
          <Empty title="No files in this repository">Check the repository name or revision.</Empty>
        ) : (
          <>
            {isGgufRepo ? (
              <>
                <div role="radiogroup" aria-label="Quantization" className="overflow-hidden rounded-[3px] border border-line">
                  {quants.map((x) => {
                    const on = x.name === quant;
                    return (
                      <button
                        key={x.name}
                        type="button"
                        role="radio"
                        aria-checked={on}
                        onClick={() => setQuant(x.name)}
                        className={cn(
                          "flex w-full flex-wrap items-center gap-x-3 gap-y-1 border-t border-line px-3 py-2 text-left first:border-t-0 hover:bg-raised/60",
                          on && "bg-accent-soft/60",
                        )}
                      >
                        <span
                          className={cn(
                            "grid size-4 shrink-0 place-items-center rounded-[2px] border",
                            on ? "border-accent bg-accent text-accent-fg" : "border-line-strong",
                          )}
                        >
                          {on ? <Check className="size-3" /> : null}
                        </span>
                        <span className="w-28 shrink-0 font-mono text-[13px] font-medium">{x.name}</span>
                        <span className="w-20 shrink-0 font-mono text-[12.5px] tabular">{formatBytes(x.size)}</span>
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
                    <p className="text-xs text-muted">Multimodal projector for image inputs.</p>
                    <div className="divide-y divide-line overflow-hidden rounded-[3px] border border-line">
                      {mmproj.map((f) => (
                        <label key={f.path} className="flex cursor-pointer items-center gap-2.5 px-3 py-1.5 text-[12.5px] hover:bg-raised/60">
                          <input
                            type="checkbox"
                            className="size-3.5 accent-[var(--color-accent)]"
                            checked={mm.has(f.path)}
                            onChange={(e) => toggleSet(setMm, f.path, e.target.checked)}
                          />
                          <span className="min-w-0 flex-1 truncate font-mono text-[12px]" title={f.path}>
                            {f.path}
                          </span>
                          <span className="shrink-0 font-mono text-xs text-muted tabular">{formatBytes(f.size)}</span>
                        </label>
                      ))}
                    </div>
                  </div>
                ) : null}

                {other.length > 0 ? (
                  <div className="rounded-[3px] border border-line">
                    <button
                      type="button"
                      onClick={() => setOtherOpen((v) => !v)}
                      aria-expanded={otherOpen}
                      className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-[12.5px] hover:bg-raised/50"
                    >
                      <span className="flex items-center gap-1.5 font-medium">
                        {otherOpen ? <ChevronDown className="size-3.5 text-muted" /> : <ChevronRight className="size-3.5 text-muted" />}
                        Other files (<span className="font-mono tabular">{other.length}</span>)
                      </span>
                      {otherExtra.size > 0 ? (
                        <span className="font-mono text-xs text-accent tabular">{otherExtra.size} selected</span>
                      ) : (
                        <span className="text-xs text-muted">configs, tokenizers, extra files</span>
                      )}
                    </button>
                    {otherOpen ? (
                      <div className="border-t border-line">
                        <div className="max-h-60 divide-y divide-line overflow-auto">
                          {other.map((f) => (
                            <label key={f.path} className="flex cursor-pointer items-center gap-2.5 px-3 py-1.5 text-[12.5px] hover:bg-raised/60">
                              <input
                                type="checkbox"
                                className="size-3.5 accent-[var(--color-accent)]"
                                checked={otherExtra.has(f.path)}
                                onChange={(e) => toggleSet(setOtherExtra, f.path, e.target.checked)}
                              />
                              <span className="min-w-0 flex-1 truncate font-mono text-[12px]" title={f.path}>
                                {f.path}
                              </span>
                              <span className="shrink-0 font-mono text-xs text-muted tabular">{formatBytes(f.size)}</span>
                            </label>
                          ))}
                        </div>
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </>
            ) : (
              <div className="space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => setSelectedFiles(new Set(allNonGguf.filter((f) => isModelWeightOrConfig(f.path)).map((f) => f.path)))}
                    >
                      All model files
                    </Button>
                    <Button size="sm" variant="outline" onClick={() => setSelectedFiles(new Set(allNonGguf.map((f) => f.path)))}>
                      Select all
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setSelectedFiles(new Set())} disabled={selectedFiles.size === 0}>
                      Clear
                    </Button>
                    <span className="pl-1 font-mono text-xs text-muted tabular">
                      {selectedFiles.size} / {allNonGguf.length} selected
                    </span>
                  </div>
                  <div className="relative min-w-0 basis-52">
                    <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint" />
                    <Input
                      value={fileFilter}
                      onChange={(e) => setFileFilter(e.target.value)}
                      placeholder="Filter files…"
                      aria-label="Filter repository files"
                      className="h-8 pl-8 pr-7 font-mono text-[12px]"
                    />
                    {fileFilter ? (
                      <button
                        type="button"
                        aria-label="Clear file filter"
                        onClick={() => setFileFilter("")}
                        className="absolute top-1/2 right-2 -translate-y-1/2 text-faint hover:text-fg"
                      >
                        <X className="size-3.5" />
                      </button>
                    ) : null}
                  </div>
                </div>

                <div className="max-h-80 divide-y divide-line overflow-auto rounded-[3px] border border-line">
                  {filteredFiles.length === 0 ? (
                    <p className="px-3 py-4 text-[12.5px] text-muted">No files match &ldquo;{fileFilter}&rdquo;.</p>
                  ) : (
                    filteredFiles.map((f) => (
                      <label key={f.path} className="flex cursor-pointer items-center gap-2.5 px-3 py-1.5 text-[12.5px] hover:bg-raised/60">
                        <input
                          type="checkbox"
                          className="size-3.5 accent-[var(--color-accent)]"
                          checked={selectedFiles.has(f.path)}
                          onChange={(e) => toggleSet(setSelectedFiles, f.path, e.target.checked)}
                        />
                        <span className="min-w-0 flex-1 truncate font-mono text-[12px]" title={f.path}>
                          {f.path}
                        </span>
                        <span className="shrink-0 font-mono text-xs text-muted tabular">{formatBytes(f.size)}</span>
                      </label>
                    ))
                  )}
                </div>
              </div>
            )}

            <div className="grid gap-4 sm:grid-cols-[1fr_auto] sm:items-end">
              <Field label="Save into folder" htmlFor="dl-dest" help="Relative to models folder.">
                <Input id="dl-dest" value={dest} onChange={(e) => setDest(e.target.value)} className="font-mono text-[12px]" />
              </Field>
              <label className="flex items-center gap-2.5 pb-1 text-[13px]">
                <Switch checked={highPerf} onChange={setHighPerf} label="High-performance mode" />
                <Tooltip content="Uses all your connection and CPU for the fastest possible download. Great on a fast line; may slow other things down while it runs.">
                  <span className="cursor-help underline decoration-dotted underline-offset-2">High-performance</span>
                </Tooltip>
              </label>
            </div>

            <div className="flex flex-wrap items-center justify-end gap-x-4 gap-y-2 border-t border-line pt-3">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px]">
                <span className="text-muted">
                  Download size: <span className="font-mono font-medium text-fg tabular">{formatBytes(total)}</span>
                </span>
                {diskFree > 0 ? (
                  <span className={cn("font-mono tabular", exceedsDisk ? "font-medium text-bad" : "text-muted")}>
                    {formatBytes(diskFree)} free on disk{exceedsDisk ? " — Exceeds free disk space" : ""}
                  </span>
                ) : null}
              </div>
              <Button variant="primary" loading={start.isPending} disabled={!canManage || include.length === 0} onClick={() => start.mutate()}>
                <Download /> Download
              </Button>
            </div>
          </>
        )}
      </CardBody>
    </Card>
  );
}

function ActiveDownload({
  job,
  canManage,
  onAddModel,
  onOpenFolder,
  onClose,
}: {
  job: DownloadJob;
  canManage: boolean;
  onAddModel: (i: AddModelInitial) => void;
  onOpenFolder: (p: string) => void;
  onClose: () => void;
}) {
  const t = useTask(job.taskId);
  const done = t.data?.status === "done";
  const running = t.data?.status === "running";
  const qc = useQueryClient();

  useEffect(() => {
    if (done) qc.invalidateQueries({ queryKey: ["files"] });
  }, [done, qc]);

  const cancel = useMutation({
    mutationFn: () => api.post(`/tasks/${seg(job.taskId)}/cancel`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["task", job.taskId] });
      qc.invalidateQueries({ queryKey: ["tasks"] });
    },
    onError: (e) => toast.error("Couldn't cancel", { description: errorMessage(e) }),
  });

  return (
    <Card className="animate-in">
      <CardHeader
        title={t.data?.title ?? `Download ${job.repo}`}
        description={
          <span>
            Saving into <span className="font-mono text-[12px] text-fg">{job.dest}</span>
            {job.revision && job.revision !== "main" ? (
              <span className="ml-2 font-mono text-[12px] text-muted">@{job.revision}</span>
            ) : null}
          </span>
        }
        icon={done ? <CheckCircle2 className="text-ok" /> : t.data?.status === "failed" ? <XCircle className="text-bad" /> : <Download />}
        actions={
          running && canManage ? (
            <Button size="sm" variant="outline" loading={cancel.isPending} onClick={() => cancel.mutate()}>
              Cancel
            </Button>
          ) : t.data && !running ? (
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
            <Button variant="primary" onClick={() => onAddModel(buildModelInitial(job))}>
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
                {t.status === "running" ? (
                  <TaskProgress task={t} />
                ) : (
                  <p className="text-xs text-muted">{t.error ? <span className="text-bad">{t.error}</span> : timeAgo(t.started)}</p>
                )}
              </li>
            ))}
          </ul>
        )}
      </CardBody>
    </Card>
  );
}

const SORT_OPTIONS: { value: SearchSort; label: string }[] = [
  { value: "downloads", label: "Downloads" },
  { value: "likes", label: "Likes" },
  { value: "recent", label: "Recent" },
];

const FILTER_OPTIONS: { value: SearchFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "gguf", label: "GGUF" },
  { value: "non-gguf", label: "Non-GGUF" },
];

export function Downloader({
  canManage,
  onOpenFolder,
  onAddModel,
}: {
  canManage: boolean;
  onOpenFolder: (p: string) => void;
  onAddModel: (i: AddModelInitial) => void;
}) {
  const [text, setText] = useState("");
  const [term, setTerm] = useState("");
  const [repo, setRepo] = useState("");
  const [revision, setRevision] = useState("main");
  const [preselectFile, setPreselectFile] = useState<string | undefined>();
  const [sort, setSort] = useState<SearchSort>("downloads");
  const [filter, setFilter] = useState<SearchFilter>("all");
  const [job, setJob] = useState<DownloadJob | null>(null);

  const search = useQuery({
    queryKey: ["hf", "search", term],
    enabled: term.length > 0,
    queryFn: async () => (await api.get<{ repos: Repo[] }>("/hf/search", { q: term })).repos,
    retry: false,
  });

  const parsed = useMemo(() => parseHfInput(text), [text]);

  const openParsed = (p: ParsedHfInput) => {
    setRepo(p.repo);
    setRevision(p.revision ?? "main");
    setPreselectFile(p.file);
    setText(p.repo);
  };

  const results = useMemo(() => {
    const raw = search.data ?? [];
    const filtered = raw.filter((r) => {
      if (filter === "all") return true;
      const isGguf = detectRepoFormats(r).includes("GGUF");
      return filter === "gguf" ? isGguf : !isGguf;
    });
    return [...filtered].sort((a, b) => {
      if (sort === "likes") return b.likes - a.likes;
      if (sort === "recent") return new Date(b.last_modified).getTime() - new Date(a.last_modified).getTime();
      return b.downloads - a.downloads;
    });
  }, [search.data, filter, sort]);

  return (
    <div className="space-y-4">
      <StatusBar canManage={canManage} />

      {job ? (
        <ActiveDownload
          job={job}
          canManage={canManage}
          onAddModel={onAddModel}
          onOpenFolder={onOpenFolder}
          onClose={() => setJob(null)}
        />
      ) : null}

      <Card>
        <CardHeader title="Find a model" />
        <CardBody className="space-y-3">
          <form
            className="flex flex-wrap gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (parsed) openParsed(parsed);
              else setTerm(text.trim());
            }}
          >
            <div className="relative min-w-0 flex-1 basis-64">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
              <Input
                value={text}
                onChange={(e) => setText(e.target.value)}
                onPaste={(e) => {
                  const pasted = e.clipboardData.getData("text");
                  const p = parseHfInput(pasted);
                  if (p) {
                    e.preventDefault();
                    openParsed(p);
                  }
                }}
                placeholder="Search (e.g. qwen3, mlx, vllm) or paste owner/repo, HF URL, hf://…"
                aria-label="Search Hugging Face"
                className="pl-8 pr-8"
              />
              {text ? (
                <button
                  type="button"
                  aria-label="Clear search"
                  onClick={() => setText("")}
                  className="absolute top-1/2 right-2.5 -translate-y-1/2 text-faint hover:text-fg"
                >
                  <X className="size-3.5" />
                </button>
              ) : null}
            </div>
            <Button type="submit" variant="primary" disabled={!text.trim()} loading={search.isFetching}>
              {parsed ? "Open repository" : "Search"}
            </Button>
          </form>

          {parsed?.revision || parsed?.file ? (
            <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
              <span className="font-mono text-fg">{parsed.repo}</span>
              {parsed.revision ? <Badge tone="accent">@{parsed.revision}</Badge> : null}
              {parsed.file ? <span className="truncate font-mono">{parsed.file}</span> : null}
            </div>
          ) : null}

          {search.isError ? <p className="text-[13px] text-bad">{errorMessage(search.error)}</p> : null}
          {search.data && search.data.length === 0 ? <p className="text-[13px] text-muted">No repositories found. Try different words.</p> : null}

          {search.data && search.data.length > 0 ? (
            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-3">
                  <div className="inline-flex items-center rounded-[3px] border border-line bg-surface p-0.5" role="group" aria-label="Filter by format">
                    {FILTER_OPTIONS.map((o) => (
                      <button
                        key={o.value}
                        type="button"
                        onClick={() => setFilter(o.value)}
                        className={cn(
                          "rounded-[2px] px-2 py-0.5 text-[12px] font-medium transition-colors",
                          filter === o.value ? "bg-raised text-fg" : "text-muted hover:text-fg",
                        )}
                      >
                        {o.label}
                      </button>
                    ))}
                  </div>
                  <div className="inline-flex items-center rounded-[3px] border border-line bg-surface p-0.5" role="group" aria-label="Sort results">
                    {SORT_OPTIONS.map((o) => (
                      <button
                        key={o.value}
                        type="button"
                        onClick={() => setSort(o.value)}
                        className={cn(
                          "rounded-[2px] px-2 py-0.5 text-[12px] font-medium transition-colors",
                          sort === o.value ? "bg-raised text-fg" : "text-muted hover:text-fg",
                        )}
                      >
                        {o.label}
                      </button>
                    ))}
                  </div>
                </div>
                <span className="font-mono text-xs text-muted tabular">
                  {results.length === search.data.length
                    ? `${results.length} results`
                    : `${results.length} / ${search.data.length} results`}
                </span>
              </div>

              {results.length === 0 ? (
                <div className="flex items-center justify-between rounded-[3px] border border-line px-3 py-2.5 text-[13px] text-muted">
                  <span>No matching repositories for this filter.</span>
                  <Button size="sm" variant="ghost" onClick={() => setFilter("all")}>
                    Show all
                  </Button>
                </div>
              ) : (
                <ul className="divide-y divide-line overflow-hidden rounded-[3px] border border-line">
                  {results.map((r) => {
                    const formats = detectRepoFormats(r);
                    return (
                      <li key={r.id}>
                        <button
                          type="button"
                          onClick={() => {
                            setRepo(r.id);
                            setRevision("main");
                            setPreselectFile(undefined);
                          }}
                          className={cn(
                            "flex w-full flex-wrap items-center gap-x-2.5 gap-y-1 px-3 py-2 text-left hover:bg-raised/60",
                            repo === r.id && "bg-accent-soft/60",
                          )}
                        >
                          <span className="min-w-0 flex-1 basis-56 truncate font-mono text-[12.5px] font-medium">{r.id}</span>
                          {formats.map((fmt) => (
                            <Badge key={fmt} tone={fmt === "GGUF" ? "accent" : "neutral"}>
                              {fmt}
                            </Badge>
                          ))}
                          {r.gated ? (
                            <Tooltip content="You need to accept the model's terms on Hugging Face and set an access token.">
                              <Badge tone="warn">gated</Badge>
                            </Tooltip>
                          ) : null}
                          <span className="flex items-center gap-1 font-mono text-xs text-muted tabular">
                            <Download className="size-3" /> {formatNumber(r.downloads, 0)}
                          </span>
                          <span className="flex items-center gap-1 font-mono text-xs text-muted tabular">
                            <Heart className="size-3" /> {formatNumber(r.likes, 0)}
                          </span>
                          <span className="font-mono text-xs text-faint tabular">{timeAgo(r.last_modified)}</span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          ) : null}
        </CardBody>
      </Card>

      {repo ? (
        <RepoPicker
          repo={repo}
          initialRevision={revision}
          preselectFile={preselectFile}
          canManage={canManage}
          onStarted={setJob}
        />
      ) : null}

      <RecentDownloads onOpenFolder={onOpenFolder} canManage={canManage} skip={job?.taskId} />
    </div>
  );
}
