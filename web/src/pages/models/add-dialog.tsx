import { useEffect, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { FolderSearch, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import type { Model } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input, Textarea } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { FilePicker, guessRole, roleOptions, type FileRole, type PickedFile } from "./file-picker";

export type AddModelInitial = { id?: string; files?: PickedFile[]; install?: string };

const suggestId = (files: PickedFile[]) => {
  const f = files.find((x) => x.role === "model") ?? files[0];
  if (!f) return "";
  const base = f.path.split("/").pop() ?? "";
  return base
    .replace(/\.gguf$/i, "")
    .replace(/-000\d+-of-000\d+$/i, "")
    .replace(/[^A-Za-z0-9._:+-]/g, "-")
    .replace(/^[^A-Za-z0-9]+/, "")
    .slice(0, 100);
};

function parseExtra(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const m = /^\s*([^=\s#;[\]]+)\s*=\s*(.*?)\s*$/.exec(line);
    if (m) out[m[1]] = m[2];
  }
  return out;
}

export function AddModelDialog({
  open,
  onOpenChange,
  initial,
  activeByInstall,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  initial?: AddModelInitial;
  activeByInstall?: Record<string, string>;
}) {
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(open && canInstalls);
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [id, setId] = useState("");
  const [idTouched, setIdTouched] = useState(false);
  const [install, setInstall] = useState("");
  const [files, setFiles] = useState<PickedFile[]>([]);
  const [ctx, setCtx] = useState("");
  const [extra, setExtra] = useState("");
  const [browse, setBrowse] = useState(false);

  useEffect(() => {
    if (!open) return;
    const f = initial?.files ?? [];
    setFiles(f);
    setId(initial?.id ?? suggestId(f));
    setIdTouched(!!initial?.id);
    setInstall(initial?.install ?? "");
    setCtx("");
    setExtra("");
    setBrowse(f.length === 0);
  }, [open, initial]);

  const installId = install || (runners.length === 1 ? runners[0].id : "");
  const runnerName = runners.find((r) => r.id === installId)?.name ?? installId;
  const activePresetName = installId ? activeByInstall?.[installId] : undefined;
  const idOk = /^[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}$/.test(id);
  const hasModelFile = files.some((f) => f.role === "model");

  const create = useMutation({
    mutationFn: () => {
      const params = parseExtra(extra);
      if (ctx.trim()) params["ctx-size"] = ctx.trim();
      return api.post<Model>("/models", { id, install_id: installId, files, params });
    },
    onSuccess: (m) => {
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success(`Added ${m.id}`);
      onOpenChange(false);
      navigate({ to: "/models/$id", params: { id: m.id } });
    },
    onError: (e) => toast.error("Couldn't add the model", { description: errorMessage(e) }),
  });

  const addFile = (path: string) => {
    setFiles((fs) => {
      const next = [...fs, { path, role: guessRole(path) }];
      if (!idTouched && !id) setId(suggestId(next));
      return next;
    });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        wide
        title="Add a model"
        description="A model entry tells llbox which file(s) to load and with which engine. Files must already be in your models folder (see Files & downloads)."
        footer={
          <>
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button variant="primary" loading={create.isPending} disabled={!idOk || !installId || !hasModelFile} onClick={() => create.mutate()}>
              Add model
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field
              label="Model name (id)"
              htmlFor="am-id"
              help="What apps will call it. Letters, numbers and . _ : + -"
              error={id && !idOk ? "Use letters, numbers and . _ : + - only, starting with a letter or number." : undefined}
            >
              <Input
                id="am-id"
                value={id}
                onChange={(e) => {
                  setId(e.target.value);
                  setIdTouched(true);
                }}
                placeholder="qwen3-0.6b"
              />
            </Field>
            <Field label="Engine" htmlFor="am-install" help="The engine install that will run this model.">
              <Select
                id="am-install"
                value={installId}
                onChange={setInstall}
                options={runners.map((r) => ({ value: r.id, label: r.name, hint: r.status !== "ready" ? r.status : undefined }))}
                placeholder={runners.length ? "Choose an engine…" : "No engines installed"}
              />
            </Field>
          </div>
          {installId ? (
            <p className="rounded-[3px] border border-line bg-raised/45 px-3 py-1.5 text-xs text-muted">
              Adds to <span className="font-medium text-fg">{runnerName}</span>{" "}
              {activePresetName ? (
                <>(active preset: <span className="font-medium text-fg">{activePresetName}</span>)</>
              ) : (
                "(live engine)"
              )}
            </p>
          ) : null}

          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[13px] font-medium">Files</span>
              <Button size="sm" variant="outline" onClick={() => setBrowse((b) => !b)}>
                <FolderSearch /> {browse ? "Hide file browser" : "Browse files"}
              </Button>
            </div>
            {files.length === 0 ? <p className="text-[13px] text-muted">No files yet. Browse your models folder and add the .gguf file.</p> : null}
            {files.map((f, i) => (
              <div key={f.path} className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line px-2.5 py-2">
                <span className="min-w-0 flex-1 basis-48 truncate font-mono text-[12px]" title={f.path}>
                  {f.path}
                </span>
                <div className="flex w-full items-center gap-2 sm:w-auto">
                  <div className="min-w-0 flex-1 sm:w-44 sm:flex-none">
                    <Select
                      aria-label={`Role for ${f.path}`}
                      value={f.role}
                      onChange={(v) => setFiles((fs) => fs.map((x, j) => (j === i ? { ...x, role: v as FileRole } : x)))}
                      options={roleOptions.map((r) => ({ value: r.value, label: r.label, hint: r.hint }))}
                    />
                  </div>
                  <Button size="icon-sm" variant="ghost" aria-label={`Remove ${f.path}`} onClick={() => setFiles((fs) => fs.filter((_, j) => j !== i))}>
                    <Trash2 />
                  </Button>
                </div>
              </div>
            ))}
            {browse ? <FilePicker onPick={addFile} picked={files.map((f) => f.path)} /> : null}
            {files.length > 0 && !hasModelFile ? <p className="text-xs text-warn">Give at least one file the role &ldquo;Model&rdquo;.</p> : null}
          </div>

          <details className="rounded-[3px] border border-line px-3 py-2">
            <summary className="cursor-pointer text-[13px] font-medium select-none">Starter settings (optional)</summary>
            <div className="mt-3 space-y-3">
              <Field label="Context size" htmlFor="am-ctx" help="How much text the model can keep in mind at once (in tokens). Leave empty to use the model's own default. Bigger uses more memory.">
                <Input id="am-ctx" inputMode="numeric" value={ctx} onChange={(e) => setCtx(e.target.value.replace(/[^0-9]/g, ""))} placeholder="e.g. 8192" />
              </Field>
              <Field label="Other settings" htmlFor="am-extra" help="One per line as name=value, e.g. n-gpu-layers=99. You can fine-tune everything later on the model's page.">
                <Textarea id="am-extra" value={extra} onChange={(e) => setExtra(e.target.value)} rows={3} className="font-mono text-[12px]" />
              </Field>
            </div>
          </details>
        </div>
      </DialogContent>
    </Dialog>
  );
}
