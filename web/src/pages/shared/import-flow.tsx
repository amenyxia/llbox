import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { ArrowRight, FileUp, Search, Share2 } from "lucide-react";
import { ApiError, api, errorMessage } from "@/lib/api";
import { toast } from "sonner";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Textarea } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { InstallDialog, type RecipeRef } from "../catalog/install-dialog";
import { Notes } from "./copy";
import { ModelImportPanel, type Bundle } from "./model-import";
import { useSaveRecipe, yamlField } from "../catalog/library";

type Resolved = { bundle: Bundle; notes: string[]; preview: { name: string; version: string; kind: string } | null; preview_error?: string; origin?: string };

/**
 * Import anything someone shared: a code, YAML, a web address or a share link.
 * `engineId` preselects the engine that model settings are added to.
 */
export function ImportFlow({ open, onOpenChange, engineId, initialInput }: { open: boolean; onOpenChange: (o: boolean) => void; engineId?: string; initialInput?: string }) {
  const [install, setInstall] = useState<RecipeRef | null>(null);
  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        {open ? (
          <Body
            engineId={engineId}
            initialInput={initialInput}
            onClose={() => onOpenChange(false)}
            onInstall={(r) => {
              onOpenChange(false);
              setInstall(r);
            }}
          />
        ) : null}
      </Dialog>
      <InstallDialog recipe={install} onClose={() => setInstall(null)} />
    </>
  );
}

function Body({ engineId, initialInput, onClose, onInstall }: { engineId?: string; initialInput?: string; onClose: () => void; onInstall: (r: RecipeRef) => void }) {
  const [input, setInput] = useState(initialInput ?? "");
  const fileRef = useRef<HTMLInputElement>(null);
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(canInstalls).data;
  const engines = useMemo(() => (installs ?? []).filter((i) => i.kind === "runner" && i.status === "ready"), [installs]);
  const [engine, setEngine] = useState(engineId ?? "");
  const [fromFile, setFromFile] = useState(false);
  const canManage = useCan("installs.manage");
  const keep = useSaveRecipe();
  const engineSel = engine || (engines.length === 1 ? engines[0].id : "");
  const resolve = useMutation({ mutationFn: () => api.post<Resolved>("/import/resolve", { input: input.trim() }) });
  const r = resolve.data;
  const hasModels = (r?.bundle.models?.length ?? 0) > 0;
  const recipeId = r?.bundle.recipe ? yamlField(r.bundle.recipe, "id") : "";
  const exists = keep.error instanceof ApiError && keep.error.status === 409;
  const addToLibrary = () => {
    if (!r?.bundle.recipe) return;
    const origin = r.origin && /^https?:\/\//.test(r.origin) ? r.origin : undefined;
    keep.mutate(
      { id: exists ? recipeId : undefined, yaml: r.bundle.recipe, source: origin ? "url" : fromFile ? "file" : "written", origin },
      { onSuccess: () => toast.success("Added to your recipes", { description: "It's now on all your computers. Find it on the Catalog page." }) },
    );
  };

  useEffect(() => {
    resolve.reset();
    keep.reset();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [input]);

  return (
    <DialogContent
      wide
      title="Import"
      description="Paste a code, a recipe or settings file, a web address, or a share link someone sent you. Nothing is installed until you review it."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>{r && !r.bundle.recipe ? "Close" : "Cancel"}</Button>
          {r?.bundle.recipe && canManage && !keep.isSuccess ? (
            <Button variant="outline" loading={keep.isPending} onClick={addToLibrary}>
              <Share2 /> {exists ? "Replace the one you have" : "Add to your recipes"}
            </Button>
          ) : null}
          {r?.bundle.recipe ? (
            <Button variant="primary" onClick={() => onInstall({ source: r.bundle.recipe, bundle: r.bundle })}>
              Review and install <ArrowRight />
            </Button>
          ) : r ? null : (
            <Button variant="primary" loading={resolve.isPending} disabled={!input.trim()} onClick={() => resolve.mutate()}>
              <Search /> Check
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-4">
        <Field label="What you were sent" htmlFor="import-input">
          <Textarea
            id="import-input"
            rows={5}
            value={input}
            spellCheck={false}
            autoComplete="off"
            placeholder="Paste here…"
            className="font-mono text-[12.5px] break-all"
            onChange={(e) => setInput(e.target.value)}
          />
        </Field>
        <div>
          <Button size="sm" variant="outline" onClick={() => fileRef.current?.click()}>
            <FileUp /> Load from a file
          </Button>
          <input
            ref={fileRef}
            type="file"
            className="hidden"
            aria-label="File to import"
            onChange={async (e) => {
              const f = e.target.files?.[0];
              if (f) {
                setInput(await f.text());
                setFromFile(true);
              }
              e.target.value = "";
            }}
          />
        </div>
        {keep.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words whitespace-pre-wrap text-bad">
            {exists ? `You already have a recipe called "${recipeId}" in your recipes. Replace it with this one?` : errorMessage(keep.error)}
          </p>
        ) : null}
        {keep.isSuccess ? <p className="rounded-[3px] bg-ok-soft px-3 py-2 text-[13px] text-ok">Added to your recipes on all your computers.</p> : null}
        {resolve.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(resolve.error)}</p> : null}
        {r ? (
          <div className="space-y-3 animate-in">
            <div className="flex flex-wrap items-center gap-1.5 text-[13px]">
              <span className="font-medium">This contains:</span>
              {r.bundle.recipe ? <Badge tone="accent">An engine{r.preview ? `: ${r.preview.name} ${r.preview.version}` : ""}</Badge> : null}
              {hasModels ? <Badge tone="accent">{r.bundle.models?.length} model {r.bundle.models?.length === 1 ? "setting" : "settings"}</Badge> : null}
            </div>
            {r.origin ? <p className="text-xs break-all text-muted">From {r.origin}</p> : null}
            {r.bundle.note ? <p className="text-[13px] text-muted">{r.bundle.note}</p> : null}
            {r.preview_error ? <p className="rounded-[3px] bg-warn-soft px-3 py-2 text-[13px] break-words text-warn">The engine part can't be installed here: {r.preview_error}</p> : null}
            <Notes notes={r.notes} title="Removed for safety" />
            {r.bundle.recipe ? <p className="text-xs text-muted">Installing shows you exactly what will run on this computer and asks you to confirm first.</p> : null}
            {hasModels ? (
              <div className="space-y-2">
                {r.bundle.recipe ? <p className="text-[13px] font-medium">Or add just the model settings to an engine you already have</p> : null}
                {engines.length ? (
                  <>
                    <Field label="Engine" htmlFor="import-engine" help="The model settings are added to this engine.">
                      <Select id="import-engine" value={engineSel} onChange={setEngine} options={engines.map((e) => ({ value: e.id, label: e.name }))} placeholder="Choose an engine…" />
                    </Field>
                    {engineSel ? <ModelImportPanel installId={engineSel} bundle={r.bundle} engineName={engines.find((e) => e.id === engineSel)?.name} /> : null}
                  </>
                ) : (
                  <p className="text-[13px] text-muted">You don't have an engine yet. Install one from the Catalog first, then import these.</p>
                )}
              </div>
            ) : null}
          </div>
        ) : null}
      </div>
    </DialogContent>
  );
}
