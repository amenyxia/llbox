import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { FileUp } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import { cn } from "@/lib/utils";
import { nameOk, useLibraryIni } from "./library";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CheckedEditor } from "@/components/checked-editor";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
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

/**
 * Import a models.ini on this computer. `initial` opens it with a file from the
 * shared library ready to go; otherwise the text can be pasted or loaded, and
 * a copy can be kept in the shared library.
 */
export function ImportDialog({
  open,
  onOpenChange,
  initial,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  initial?: { name: string; text: string } | null;
}) {
  const canRead = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(open && canInstalls);
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);
  const qc = useQueryClient();
  const [install, setInstall] = useState("");
  const [text, setText] = useState("");
  const [broken, setBroken] = useState(false);
  const [replace, setReplace] = useState(false);
  const [keep, setKeep] = useState(true);
  const [libName, setLibName] = useState("models");
  const [nameTouched, setNameTouched] = useState(false);
  const [result, setResult] = useState<ImportResult | null>(null);
  const library = useLibraryIni(open && canRead);
  const taken = (library.data ?? []).some((f) => f.name === libName);
  const fileRef = useRef<HTMLInputElement>(null);
  const installId = install || (runners.length === 1 ? runners[0].id : "");

  useEffect(() => {
    if (open) {
      setText(initial?.text ?? "");
      setResult(null);
      setReplace(false);
      setKeep(true);
      setLibName(initial?.name ?? "models");
      setNameTouched(false);
    }
  }, [open, initial]);

  const run = useMutation({
    mutationFn: () => api.post<ImportResult>(`/installs/${seg(installId)}/models.ini`, { ini: text, replace }),
    onSuccess: (r) => {
      setResult(r);
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success(`Imported: ${r.created.length} new, ${r.updated.length} updated`);
      if (keep && !initial) {
        api
          .put(`/library/ini/${seg(libName)}`, { text })
          .then(() => {
            toast.success("Kept in the shared library", { description: "Your other computers can import it too." });
            void qc.invalidateQueries({ queryKey: ["library"] });
          })
          .catch((e) => toast.error("Imported, but not saved to the shared library", { description: errorMessage(e) }));
      }
    },
    onError: (e) => toast.error("Import failed", { description: errorMessage(e) }),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        wide
        title={initial ? `Import ${initial.name}` : "Import models.ini"}
        description={
          initial
            ? "From the shared library. Each [section] becomes a model on this computer, with its settings. Files that are Hugging Face references aren't downloaded until you ask."
            : "Paste (or load) a llama.cpp router-mode models.ini. Each [section] becomes a model, with its settings. Files can be paths in your models folder or Hugging Face references (model = hf://org/repo/file.gguf, or hf-repo = org/repo:Q4_K_M); nothing is downloaded until you ask."
        }
        footer={
          <>
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              {result ? "Close" : "Cancel"}
            </Button>
            <Button variant="primary" loading={run.isPending} disabled={broken || !installId || !text.trim() || (keep && !initial && !nameOk(libName))} onClick={() => run.mutate()}>
              Import
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Field label="Engine" htmlFor="import-ini-engine" help="The imported models will run on this engine.">
            <Select id="import-ini-engine" aria-label="Engine" value={installId} onChange={setInstall} options={runners.map((r) => ({ value: r.id, label: r.name }))} placeholder="Choose an engine…" />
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
                  if (f) {
                    setText(await f.text());
                    const base = f.name.replace(/\.ini$/i, "");
                    if (!nameTouched && nameOk(base)) setLibName(base);
                  }
                  e.target.value = "";
                }}
              />
            </div>
            <CheckedEditor kind="ini" language="text" value={text} onChange={setText} onChecked={setBroken} minHeight={220} />
          </div>
          <fieldset className="space-y-1.5">
            <legend className="text-[13px] font-medium">Models that already exist on this computer</legend>
            <div role="group" className="inline-flex max-w-full flex-wrap rounded-[3px] border border-line bg-surface p-0.5">
              {[
                { v: false, label: "Keep them as they are" },
                { v: true, label: "Update them from this file" },
              ].map((o) => (
                <button
                  key={String(o.v)}
                  type="button"
                  aria-pressed={replace === o.v}
                  onClick={() => setReplace(o.v)}
                  className={cn("h-7 rounded-[2px] px-2.5 text-[13px] font-medium transition-colors", replace === o.v ? "bg-raised text-fg" : "text-muted hover:text-fg")}
                >
                  {o.label}
                </button>
              ))}
            </div>
            <p className="text-xs leading-relaxed text-muted">
              {replace
                ? "A model with the same name here gets this file's files and settings. Other models aren't touched."
                : "Only models that aren't here yet are added. The ones you already have are left alone."}
            </p>
          </fieldset>
          {!initial ? (
            <div className="space-y-2">
              <label className="flex items-start gap-3 text-[13px]">
                <Switch checked={keep} onChange={setKeep} label="Keep a copy in the shared library" />
                <span>
                  <span className="font-medium">Keep a copy in the shared library</span>
                  <span className="block text-muted">Your other computers can import it from the Models page. Editing it there changes it everywhere.</span>
                </span>
              </label>
              {keep ? (
                <Field
                  label="Name in the library"
                  htmlFor="library-name"
                  error={nameOk(libName) ? undefined : "Use letters, digits, spaces and . _ - ( ) +"}
                  help={taken ? "There's already a file with this name. Importing replaces it in the library." : undefined}
                >
                  <Input id="library-name" value={libName} onChange={(e) => { setLibName(e.target.value); setNameTouched(true); }} maxLength={80} autoComplete="off" />
                </Field>
              ) : null}
            </div>
          ) : null}
          {result ? (
            <div className="space-y-2 rounded-[3px] border border-line bg-raised/60 p-3 text-[13px] animate-in">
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
