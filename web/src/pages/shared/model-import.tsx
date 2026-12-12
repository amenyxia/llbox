import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, ListPlus } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";

export type ModelConfig = { id: string; name?: string; family?: string };
export type Bundle = { version: number; kind: string; recipe?: string; models?: ModelConfig[]; profiles?: Record<string, Record<string, string>>; note?: string };
type Result = { created: string[]; skipped: string[]; renamed: { from: string; to: string }[]; profiles_created: string[]; warnings: string[] };

/** Offers to add the model settings from a shared bundle to an engine, and shows what happened. */
export function ModelImportPanel({ installId, bundle, engineName }: { installId: string; bundle: Bundle; engineName?: string }) {
  const n = bundle.models?.length ?? 0;
  const can = useCan("models.edit");
  const qc = useQueryClient();
  const [result, setResult] = useState<Result | null>(null);
  const run = useMutation({
    mutationFn: () => api.post<Result>("/import/models", { install_id: installId, bundle, on_conflict: "rename" }),
    onSuccess: (r) => {
      setResult(r);
      void qc.invalidateQueries({ queryKey: ["models"] });
    },
  });
  if (!n || !can) return null;
  if (result)
    return (
      <div className="space-y-2 rounded-[3px] border border-line bg-raised/60 p-3 text-[13px] animate-in">
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge tone="ok"><Check /> {result.created.length} added</Badge>
          {result.skipped.length ? <Badge>{result.skipped.length} skipped</Badge> : null}
          {result.profiles_created.length ? <Badge tone="accent">{result.profiles_created.length} shared setting sets</Badge> : null}
        </div>
        {result.renamed.length ? (
          <p className="text-muted">Renamed because the name was taken: {result.renamed.map((r) => `${r.from} → ${r.to}`).join(", ")}</p>
        ) : null}
        {result.skipped.length ? <p className="text-muted">Already there, left alone: {result.skipped.join(", ")}</p> : null}
        {result.warnings.map((w, i) => (
          <p key={i} className="text-warn break-words">{w}</p>
        ))}
      </div>
    );
  return (
    <div className="space-y-2 rounded-[3px] border border-line p-3">
      <p className="text-[13px] font-medium">{n} model {n === 1 ? "setting" : "settings"} came with this</p>
      <p className="text-xs text-muted">
        {(bundle.models ?? []).map((m) => m.name || m.id).slice(0, 6).join(", ")}
        {n > 6 ? ` and ${n - 6} more` : ""}. The model files themselves are not included. You'll need to download those.
      </p>
      {run.isError ? <p className="text-[13px] break-words text-bad">{errorMessage(run.error)}</p> : null}
      <Button size="sm" variant="primary" loading={run.isPending} onClick={() => run.mutate()}>
        <ListPlus /> Add these {n} model {n === 1 ? "setting" : "settings"}{engineName ? ` to ${engineName}` : ""}
      </Button>
    </div>
  );
}
