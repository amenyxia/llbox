import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ArrowRight, Check, ChevronDown, Plus } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useHardware, useInstalls } from "@/lib/queries";
import { useDebounced } from "@/lib/use-debounced";
import { cn, formatBytes } from "@/lib/utils";
import { Button, buttonClass } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";
import { ModelImportPanel, type Bundle } from "../shared/model-import";
import { TaskLog, TaskProgress, useTask } from "../engines/shared";

type InputView = {
  name: string;
  type: string;
  label: string;
  help?: string;
  value: unknown;
  default: unknown;
  options?: { value: unknown; label: string; available: boolean }[];
  min?: number;
  max?: number;
  step?: number;
  advanced: boolean;
  visible: boolean;
};

type Step = { name: string; argv: string[]; shell?: boolean };
type Preview = {
  recipe_id: string;
  name: string;
  version: string;
  kind: "runner" | "service";
  recipe_hash: string;
  recipe_source: string;
  inputs: InputView[];
  plan: {
    unmet: { check: string; fix: string }[] | null;
    source: { git?: { repo: string; ref: string }; release?: { repo: string; tag?: string } } | null;
    install: Step[] | null;
    warnings: string[] | null;
  };
  needs_confirm: boolean;
};

/** What to install: a built-in recipe id, a recipe from a remote catalog, one of your shared recipes (library), or imported YAML (with the bundle it came in, if any). */
export type RecipeRef = { recipeId?: string; source?: string; catalog?: string; library?: string; bundle?: Bundle };

const idOk = /^[a-z0-9][a-z0-9._-]*$/;

/** Preview a recipe on this machine, adjust its options, install it, and follow the task. */
export function InstallDialog({ recipe, onClose }: { recipe: RecipeRef | null; onClose: () => void }) {
  return (
    <Dialog open={!!recipe} onOpenChange={(o) => !o && onClose()}>
      {recipe ? <Flow recipe={recipe} onClose={onClose} /> : null}
    </Dialog>
  );
}

function Flow({ recipe, onClose }: { recipe: RecipeRef; onClose: () => void }) {
  const qc = useQueryClient();
  const installs = useInstalls().data ?? [];
  const [given, setGiven] = useState<Record<string, unknown>>({});
  const [name, setName] = useState<string | null>(null);
  // The exact text that was reviewed: if the recipe changes, the tick goes away.
  const [reviewedHash, setReviewedHash] = useState("");
  const [showAdv, setShowAdv] = useState(false);
  const [started, setStarted] = useState<{ id: string; task?: string } | null>(null);
  const debounced = useDebounced(given, 350);

  const q = useQuery({
    queryKey: ["recipe-preview", recipe.recipeId ?? "", recipe.catalog ?? "", recipe.library ?? "", recipe.source ?? "", debounced],
    queryFn: () => api.post<Preview>("/recipes/preview", { recipe_id: recipe.recipeId, catalog: recipe.catalog, library: recipe.library, source: recipe.source, inputs: debounced }),
    placeholderData: keepPreviousData,
    retry: false,
  });
  const p = q.data;
  const reviewed = !!p && reviewedHash === p.recipe_hash;
  const setReviewed = (on: boolean) => setReviewedHash(on && p ? p.recipe_hash : "");
  const recipeId = p?.recipe_id ?? recipe.recipeId ?? "";
  const suggested = useMemo(() => {
    if (!recipeId) return "";
    const taken = new Set(installs.map((i) => i.id));
    let id = recipeId;
    for (let n = 2; taken.has(id); n++) id = `${recipeId}-${n}`;
    return id;
  }, [recipeId, installs]);
  const id = name ?? suggested;
  const clash = installs.find((i) => i.id === id && i.status !== "failed");
  const unmet = p?.plan.unmet ?? [];
  const warnings = p?.plan.warnings ?? [];

  const install = useMutation({
    mutationFn: () =>
      api.post<{ install: { id: string }; task?: { id: string } }>("/installs", {
        recipe_id: recipe.recipeId,
        catalog: recipe.catalog,
        library: recipe.library,
        source: recipe.source,
        inputs: given,
        id,
        confirm: reviewed,
        reviewed_hash: p?.recipe_hash,
      }),
    onSuccess: (r) => {
      setStarted({ id: r.install.id, task: r.task?.id });
      void qc.invalidateQueries({ queryKey: ["installs"] });
      void qc.invalidateQueries({ queryKey: ["tasks"] });
    },
    onError: (e) => {
      toast.error(errorMessage(e));
      void q.refetch(); // the recipe may have changed: show what it is now
    },
  });

  if (started) return <Progress started={started} title={p?.name ?? recipeId} kind={p?.kind} bundle={recipe.bundle} onClose={onClose} />;

  const visible = (p?.inputs ?? []).filter((i) => i.visible);
  const basic = visible.filter((i) => !i.advanced);
  const adv = visible.filter((i) => i.advanced);
  const setInput = (k: string, v: unknown) => setGiven((g) => ({ ...g, [k]: v }));
  const blocked = unmet.length > 0 || !idOk.test(id) || !!clash || (p?.needs_confirm && !reviewed);

  return (
    <DialogContent
      wide
      title={p ? `Install ${p.name}` : `Install ${recipeId}`}
      description={p ? `Version ${p.version} · ${p.kind === "service" ? "a service with its own web page" : "a runner for your models"}` : q.isError ? "This recipe couldn't be loaded." : "Checking this machine…"}
      footer={
        <div className="flex w-full flex-col gap-3">
          {p?.needs_confirm ? (
            <label
              className={cn(
                "flex cursor-pointer items-start gap-2.5 rounded-[3px] border px-3 py-2.5 text-[13px] transition-colors",
                reviewed ? "border-line bg-raised/40" : "border-accent/40 bg-accent-soft/50",
              )}
            >
              <input
                type="checkbox"
                checked={reviewed}
                onChange={(e) => setReviewed(e.target.checked)}
                className="mt-0.5 size-4 shrink-0 accent-[var(--color-accent)]"
              />
              <span className="min-w-0">
                <span className="font-medium text-fg">I reviewed this recipe</span>
                <span className="block text-xs text-muted">
                  {p.recipe_source === "builtin"
                    ? "The steps above run commands on this computer."
                    : "Imported recipes run commands on this computer. Only install ones you trust."}
                </span>
              </span>
            </label>
          ) : null}
          <div className="flex items-center justify-end gap-2">
            <Button variant="ghost" onClick={onClose}>Cancel</Button>
            <Button variant="primary" loading={install.isPending} disabled={!p || blocked || q.isFetching} onClick={() => install.mutate()}>
              Install
            </Button>
          </div>
        </div>
      }
    >
      {q.isError && !p ? (
        <div className="flex items-start gap-2 rounded-[3px] bg-bad-soft px-3 py-2.5 text-[13px] break-words text-bad">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{errorMessage(q.error)}</span>
        </div>
      ) : !p ? (
        <div className="space-y-3">
          <Skeleton className="h-16" />
          <Skeleton className="h-16" />
          <Skeleton className="h-28" />
        </div>
      ) : (
        <div className={cn("space-y-5 transition-opacity", q.isFetching && "opacity-70")}>
          {q.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(q.error)}</p> : null}
          {basic.length ? (
            <div className="space-y-4">
              {basic.map((i) => <InputField key={i.name} input={i} given={given} onChange={setInput} />)}
            </div>
          ) : null}
          {adv.length ? (
            <div>
              <button type="button" className="flex items-center gap-1.5 text-[13px] font-medium text-muted hover:text-fg" onClick={() => setShowAdv(!showAdv)} aria-expanded={showAdv}>
                <ChevronDown className={cn("size-4 transition-transform", !showAdv && "-rotate-90")} /> Advanced options ({adv.length})
              </button>
              {showAdv ? <div className="mt-3 space-y-4">{adv.map((i) => <InputField key={i.name} input={i} given={given} onChange={setInput} />)}</div> : null}
            </div>
          ) : null}

          <Field
            label="Name for this install"
            htmlFor="install-id"
            help="Lowercase letters, digits, dots, dashes. Pick a different name if you want two copies side by side."
            error={!idOk.test(id) ? "Use lowercase letters, digits, '.', '_' or '-'." : clash ? "You already have an install with this name." : undefined}
          >
            <Input id="install-id" value={id} onChange={(e) => setName(e.target.value.trim())} spellCheck={false} />
          </Field>

          <PlanView plan={p.plan} />

          {unmet.length ? (
            <div className="space-y-2 rounded-[3px] border border-bad/30 bg-bad-soft p-3 text-[13px] text-bad">
              <p className="font-medium">This machine can't install this yet</p>
              <ul className="space-y-1.5">
                {unmet.map((u, k) => (
                  <li key={k} className="break-words">{u.fix || u.check}</li>
                ))}
              </ul>
            </div>
          ) : null}
          {warnings.length ? (
            <div className="space-y-1.5 rounded-[3px] border border-warn/30 bg-warn-soft p-3 text-[13px] text-warn">
              <p className="flex items-center gap-1.5 font-medium"><AlertTriangle className="size-4" /> Worth a look</p>
              <ul className="list-disc space-y-1 pl-5">
                {warnings.map((w, k) => <li key={k} className="break-words">{w}</li>)}
              </ul>
            </div>
          ) : null}
        </div>
      )}
    </DialogContent>
  );
}

function PlanView({ plan }: { plan: Preview["plan"] }) {
  const steps = plan.install ?? [];
  const src = plan.source;
  const from = src?.git ? `Source code from ${src.git.repo.replace(/^https?:\/\//, "")} (${src.git.ref})` : src?.release ? `Ready-made download from ${src.release.repo}${src.release.tag ? ` (${src.release.tag})` : ""}` : null;
  return (
    <div className="space-y-2 rounded-[3px] border border-line bg-raised/50 p-3">
      <p className="text-[13px] font-medium">What will happen</p>
      {from ? <p className="text-[13px] text-muted break-words">{from}</p> : null}
      {steps.length ? (
        <ol className="space-y-1 text-[13px]">
          {steps.map((s, k) => (
            <li key={k} className="flex gap-2">
              <span className="w-5 shrink-0 text-right text-faint tabular">{k + 1}.</span>
              <span className="min-w-0 break-words">{s.name}</span>
            </li>
          ))}
        </ol>
      ) : (
        <p className="text-[13px] text-muted">No extra steps. It's ready once downloaded.</p>
      )}
      {steps.length ? (
        <details className="text-xs text-muted">
          <summary className="cursor-pointer select-none">Show exact commands</summary>
          <div className="mt-1.5 space-y-1 font-mono text-[11.5px] break-all">
            {steps.map((s, k) => <div key={k}>{s.shell ? s.argv[0] : s.argv.join(" ")}</div>)}
          </div>
        </details>
      ) : null}
    </div>
  );
}

function InputField({ input: i, given, onChange }: { input: InputView; given: Record<string, unknown>; onChange: (k: string, v: unknown) => void }) {
  const id = `in-${i.name}`;
  const value = i.name in given ? given[i.name] : i.value;
  if (i.type === "bool") {
    return (
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0">
          <label htmlFor={id} className="text-[13px] font-medium">{i.label}</label>
          {i.help ? <p className="text-xs leading-relaxed text-muted">{i.help}</p> : null}
        </div>
        <Switch id={id} checked={!!value} onChange={(v) => onChange(i.name, v)} />
      </div>
    );
  }
  if (i.type === "devices") return <Devices input={i} value={value} onChange={(v) => onChange(i.name, v)} />;
  return (
    <Field label={i.label} help={i.help} htmlFor={id}>
      {i.type === "choice" ? (
        <Select
          id={id}
          value={String(value ?? "")}
          onChange={(v) => onChange(i.name, i.options?.find((o) => String(o.value) === v)?.value ?? v)}
          options={(i.options ?? []).map((o) => ({
            value: String(o.value),
            label: o.label,
            hint: o.available ? undefined : "Not available on this computer",
            disabled: !o.available,
          }))}
        />
      ) : i.type === "number" ? (
        <Input
          id={id}
          type="number"
          inputMode="decimal"
          min={i.min}
          max={i.max}
          step={i.step ?? "any"}
          value={value == null ? "" : String(value)}
          onChange={(e) => onChange(i.name, e.target.value === "" ? "" : Number(e.target.value))}
        />
      ) : (
        <Input
          id={id}
          type={i.type === "secret" ? "password" : "text"}
          autoComplete="off"
          spellCheck={false}
          value={value == null ? "" : String(value)}
          onChange={(e) => onChange(i.name, e.target.value)}
        />
      )}
    </Field>
  );
}

function Devices({ input: i, value, onChange }: { input: InputView; value: unknown; onChange: (v: number[]) => void }) {
  const hw = useHardware().data;
  const gpus = hw?.gpus ?? [];
  const sel = new Set(
    (Array.isArray(value) ? value : []).map((x) => (typeof x === "object" && x ? Number((x as { index?: number }).index) : Number(x))),
  );
  const toggle = (idx: number) => {
    const n = new Set(sel);
    if (n.has(idx)) n.delete(idx);
    else n.add(idx);
    onChange([...n].sort((a, b) => a - b));
  };
  return (
    <Field label={i.label} help={i.help}>
      {gpus.length ? (
        <div className="space-y-1.5">
          {gpus.map((g) => (
            <label key={g.index} className="flex cursor-pointer items-center gap-2.5 rounded-[3px] border border-line px-3 py-2 text-[13px]">
              <input type="checkbox" checked={sel.has(g.index)} onChange={() => toggle(g.index)} className="size-4 accent-[var(--color-accent)]" />
              <span className="min-w-0 flex-1 truncate">{g.name}</span>
              <span className="shrink-0 font-mono text-xs text-muted tabular">
                {formatBytes(g.vram)}{g.unified ? " shared" : ""}
              </span>
            </label>
          ))}
        </div>
      ) : (
        <p className="text-[13px] text-muted">No graphics cards were found.</p>
      )}
    </Field>
  );
}

function Progress({
  started,
  title,
  kind,
  bundle,
  onClose,
}: {
  started: { id: string; task?: string };
  title: string;
  kind?: "runner" | "service";
  bundle?: Bundle;
  onClose: () => void;
}) {
  const task = useTask(started.task).data;
  const done = task?.status === "done";
  const failed = task && task.status !== "running" && task.status !== "done";
  return (
    <DialogContent
      wide
      title={done ? `${title} is installed` : failed ? "The install didn't finish" : `Installing ${title}…`}
      description={done ? "It's ready to use." : failed ? undefined : "This can take a while, especially when building from source. You can close this and come back. It keeps going."}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>{done ? "Close" : "Hide"}</Button>
          {done && kind === "runner" ? (
            <Link to="/models" onClick={onClose} className={buttonClass("outline")}>
              <Plus /> Add a model
            </Link>
          ) : null}
          <Link to="/engines/$id" params={{ id: started.id }} onClick={onClose} className={buttonClass("primary")}>
            {done ? <Check /> : null} Open engine <ArrowRight />
          </Link>
        </>
      }
    >
      <div className="space-y-4">
        {started.task ? <TaskProgress taskId={started.task} fallbackLabel="Starting…" /> : null}
        {failed && task?.error ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{task.error}</p> : null}
        {bundle?.models?.length ? <ModelImportPanel installId={started.id} bundle={bundle} /> : null}
        {started.task ? <TaskLog taskId={started.task} height="max-h-72" /> : null}
      </div>
    </DialogContent>
  );
}
