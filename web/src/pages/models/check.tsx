import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, CloudDownload, Info, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useTasks } from "@/lib/queries";
import type { Model, ModelCheck, Problem } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { TaskProgress } from "../engines/shared";

/** The folder a hf:// source downloads into (org/repo[@rev]), or "". */
export function sourceDir(source?: string): string {
  const m = /^hf:\/\/([^/]+\/[^/]+)\//.exec(source ?? "");
  return m ? m[1] : "";
}

/** Running downloads for a model's files. */
export function useModelDownloads(model: Model | undefined) {
  const canInstalls = useCan("installs.read");
  const dirs = new Set((model?.files ?? []).map((f) => sourceDir(f.source)).filter(Boolean));
  const tasks = useTasks({ kind: "download", status: "running" }, dirs.size > 0 && canInstalls);
  return (tasks.data ?? []).filter((t) => dirs.has(t.target));
}

export function useModelCheck(id: string, downloading: boolean) {
  const canRead = useCan("models.read");
  return useQuery({
    queryKey: ["models", "check", id],
    enabled: canRead,
    queryFn: () => api.get<ModelCheck>(`/models/${seg(id)}/check`),
    refetchInterval: downloading ? 3000 : false,
  });
}

/** "Not downloaded yet" with a Download button and live progress. */
export function DownloadBanner({ model, check, downloads }: { model: Model; check?: ModelCheck; downloads: ReturnType<typeof useModelDownloads> }) {
  const qc = useQueryClient();
  const canLoad = useCan("models.load");
  const start = useMutation({
    mutationFn: () => api.post<{ started: boolean }>(`/models/${seg(model.id)}/download`),
    onSuccess: () => {
      toast.success("Downloading", { description: "Progress shows here and under Activity." });
      setTimeout(() => qc.invalidateQueries({ queryKey: ["tasks"] }), 800);
    },
    onError: (e) => toast.error("Couldn't start the download", { description: errorMessage(e) }),
  });
  if (!check?.download && downloads.length === 0) return null;
  const missing = check?.files.filter((f) => !f.present && f.source) ?? [];
  const repos = [...new Set(missing.map((f) => sourceDir(f.source)))];
  return (
    <div className="mb-4 space-y-2 rounded-[3px] border border-line bg-surface p-3">
      <div className="flex flex-wrap items-center gap-3">
        <CloudDownload className="size-5 shrink-0 text-accent" />
        <div className="min-w-0 flex-1 text-[13px]">
          {downloads.length ? (
            <span className="font-medium">Downloading this model's files…</span>
          ) : (
            <>
              <span className="font-medium">Not downloaded yet.</span>{" "}
              <span className="text-muted">
                {missing.length} file{missing.length === 1 ? "" : "s"} from {repos.join(", ")} on Hugging Face. They download
                when you load the model, or now.
              </span>
            </>
          )}
        </div>
        {canLoad && !downloads.length ? (
          <Button size="sm" variant="primary" loading={start.isPending} onClick={() => start.mutate()}>
            <CloudDownload /> Download
          </Button>
        ) : null}
      </div>
      {downloads.map((t) => (
        <TaskProgress key={t.id} taskId={t.id} fallbackLabel="Downloading…" />
      ))}
    </div>
  );
}

const icon = {
  error: <AlertCircle className="mt-0.5 size-4 shrink-0 text-bad" />,
  warning: <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warn" />,
  info: <Info className="mt-0.5 size-4 shrink-0 text-muted" />,
};

/** Problems that would stop the model loading, or make it non-portable. */
export function ProblemList({ problems }: { problems: Problem[] }) {
  // Download state has its own banner.
  const list = problems.filter((p) => !(p.level === "info" && p.file));
  if (!list.length) return null;
  const order = { error: 0, warning: 1, info: 2 };
  list.sort((a, b) => order[a.level] - order[b.level]);
  return (
    <ul className="mb-4 space-y-1.5 rounded-[3px] border border-line bg-surface p-3" aria-label="Problems">
      {list.map((p, i) => (
        <li key={i} className="flex items-start gap-2 text-[13px]">
          {icon[p.level]}
          <span className="min-w-0">
            {p.setting ? <code className="mr-1.5 rounded-[2px] bg-raised px-1 font-mono text-[12px]">{p.setting}</code> : null}
            {p.file ? <code className="mr-1.5 rounded-[2px] bg-raised px-1 font-mono text-[12px] break-all">{p.file}</code> : null}
            {p.message}
          </span>
        </li>
      ))}
    </ul>
  );
}
