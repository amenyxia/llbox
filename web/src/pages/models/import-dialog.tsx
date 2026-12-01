import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { FileUp } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useInstalls } from "@/lib/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CodeEditor } from "@/components/code-editor";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";

type ImportResult = { created: string[]; updated: string[]; warnings: string[]; needs_download?: string[] };

/** Offer to download the files of imported models now. */
function DownloadAll({ ids }: { ids: string[] }) {
  const qc = useQueryClient();
  const go = useMutation({
    mutationFn: () => Promise.all(ids.map((id) => api.post(`/models/${seg(id)}/download`))),
    onSuccess: () => {
      toast.success("Downloading", { description: "Progress shows on each model's page and under Activity." });
      setTimeout(() => qc.invalidateQueries({ queryKey: ["tasks"] }), 800);
    },
    onError: (e) => toast.error("Couldn't start the downloads", { description: errorMessage(e) }),
  });
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span className="text-muted">
        Not downloaded yet: {ids.join(", ")}. They download when first loaded, or now:
      </span>
      <Button size="sm" variant="outline" loading={go.isPending} disabled={go.isSuccess} onClick={() => go.mutate()}>
        {go.isSuccess ? "Downloading" : "Download all"}
      </Button>
    </div>
  );
}

export function ImportDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const installs = useInstalls();
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);
  const qc = useQueryClient();
  const [install, setInstall] = useState("");
  const [text, setText] = useState("");
  const [replace, setReplace] = useState(false);
  const [result, setResult] = useState<ImportResult | null>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const installId = install || (runners.length === 1 ? runners[0].id : "");

  useEffect(() => {
    if (open) {
      setText("");
      setResult(null);
      setReplace(false);
    }
  }, [open]);

  const run = useMutation({
    mutationFn: () => api.post<ImportResult>(`/installs/${seg(installId)}/models.ini`, { ini: text, replace }),
    onSuccess: (r) => {
      setResult(r);
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success(`Imported: ${r.created.length} new, ${r.updated.length} updated`);
    },
    onError: (e) => toast.error("Import failed", { description: errorMessage(e) }),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        wide
        title="Import models.ini"
        description="Paste (or load) a llama.cpp router-mode models.ini. Each [section] becomes a model, with its settings. Files can be paths in your models folder or Hugging Face references (model = hf://org/repo/file.gguf, or hf-repo = org/repo:Q4_K_M); nothing is downloaded until you ask."
        footer={
          <>
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              {result ? "Close" : "Cancel"}
            </Button>
            <Button variant="primary" loading={run.isPending} disabled={!installId || !text.trim()} onClick={() => run.mutate()}>
              Import
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Field label="Engine" help="The imported models will run on this engine.">
            <Select value={installId} onChange={setInstall} options={runners.map((r) => ({ value: r.id, label: r.name }))} placeholder="Choose an engine…" />
          </Field>
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <span className="text-[13px] font-medium">models.ini</span>
              <Button size="sm" variant="outline" onClick={() => fileRef.current?.click()}>
                <FileUp /> Load from file
              </Button>
              <input
                ref={fileRef}
                type="file"
                className="hidden"
                aria-label="models.ini file"
                onChange={async (e) => {
                  const f = e.target.files?.[0];
                  if (f) setText(await f.text());
                  e.target.value = "";
                }}
              />
            </div>
            <CodeEditor language="text" value={text} onChange={setText} minHeight={220} />
          </div>
          <label className="flex items-start gap-3 text-[13px]">
            <Switch checked={replace} onChange={setReplace} label="Replace existing models" />
            <span>
              <span className="font-medium">Replace existing models</span>
              <span className="block text-muted">Off: models that already exist are left as they are and only new ones are added. On: existing models with the same name are overwritten by the file.</span>
            </span>
          </label>
          {result ? (
            <div className="space-y-2 rounded-xl border border-line bg-raised/60 p-3 text-[13px] animate-in">
              <div className="flex flex-wrap gap-1.5">
                <Badge tone="ok">{result.created.length} created</Badge>
                <Badge tone="accent">{result.updated.length} updated</Badge>
                {result.warnings.length ? <Badge tone="warn">{result.warnings.length} warnings</Badge> : null}
              </div>
              {result.created.length ? <p className="text-muted">New: {result.created.join(", ")}</p> : null}
              {result.updated.length ? <p className="text-muted">Updated: {result.updated.join(", ")}</p> : null}
              {result.needs_download?.length ? <DownloadAll ids={result.needs_download} /> : null}
              {result.warnings.map((w, i) => (
                <p key={i} className="text-warn">
                  {w}
                </p>
              ))}
            </div>
          ) : null}
        </div>
      </DialogContent>
    </Dialog>
  );
}
