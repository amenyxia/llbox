import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import type { Recipe } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { CheckedEditor } from "@/components/checked-editor";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/misc";

/** A recipe in the shared recipe book, as the library returns it. */
export type LibraryRecipe = { id: string; name: string; version: string; yaml: string; source: string; origin?: string; updated_by: string; updated_at: number };

const idOk = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const BLANK_RUNNER = "__blank_runner__";
const BLANK_SERVICE = "__blank_service__";

const BLANK_RUNNER_YAML = `recipe: 1
id: ""
name: "My Runner"
version: "1.0.0"
kind: runner
description: "Custom model runner"

provides:
  - protocol: openai
    features: [chat]

launch:
  run: ["my-runner", "--host", "127.0.0.1", "--port", "\${{ port }}", "--model", "\${{ model.path }}"]
  health:
    http: "http://127.0.0.1:\${{ port }}/health"
`;

const BLANK_SERVICE_YAML = `recipe: 1
id: ""
name: "My Service"
version: "1.0.0"
kind: service
description: "Custom web service"

launch:
  run: ["my-service", "--host", "127.0.0.1", "--port", "\${{ port }}"]
  health:
    http: "http://127.0.0.1:\${{ port }}/"

mount:
  path: my-service
  ui: prefix
`;

/** A top-level `key: value` line of a recipe's YAML ("" when there is none). */
export function yamlField(text: string, key: string): string {
  const m = new RegExp(`^${key}:[ \\t]*(.*)$`, "m").exec(text);
  if (!m) return "";
  const v = m[1].trim();
  try {
    return typeof JSON.parse(v) === "string" ? JSON.parse(v) : v;
  } catch {
    return v.replace(/^'(.*)'$/, "$1");
  }
}

function setYamlField(text: string, key: string, value: string): string {
  const line = `${key}: ${JSON.stringify(value)}`;
  const re = new RegExp(`^${key}:.*$`, "m");
  return re.test(text) ? text.replace(re, () => line) : `${line}\n${text}`;
}

/** Add a recipe to the shared book, or replace the one with this id. */
export function useSaveRecipe() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: { id?: string; yaml: string; source?: string; origin?: string }) =>
      v.id
        ? api.put<LibraryRecipe>(`/library/recipes/${seg(v.id)}`, { yaml: v.yaml, source: v.source, origin: v.origin })
        : api.post<LibraryRecipe>("/library/recipes", { yaml: v.yaml, source: v.source, origin: v.origin }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["library"] });
      void qc.invalidateQueries({ queryKey: ["recipes"] });
    },
  });
}

export function useDeleteRecipe() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.del(`/library/recipes/${seg(id)}`),
    onSuccess: () => {
      toast.success("Removed from your recipes");
      void qc.invalidateQueries({ queryKey: ["library"] });
      void qc.invalidateQueries({ queryKey: ["recipes"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
}

/**
 * Write a new recipe (starting from a copy of one that exists) or edit one of
 * your shared recipes. `id` null = new. It is saved for every computer.
 */
export function RecipeEditor({
  open,
  id,
  starters,
  initialStarterId,
  initialStarterCatalog,
  initialSuggestedId,
  onClose,
}: {
  open: boolean;
  id: string | null;
  starters: Recipe[];
  initialStarterId?: string;
  initialStarterCatalog?: string;
  initialSuggestedId?: string;
  onClose: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      {open ? (
        <Editor
          id={id}
          starters={starters}
          initialStarterId={initialStarterId}
          initialStarterCatalog={initialStarterCatalog}
          initialSuggestedId={initialSuggestedId}
          onClose={onClose}
        />
      ) : null}
    </Dialog>
  );
}

function Editor({
  id,
  starters,
  initialStarterId,
  initialStarterCatalog,
  initialSuggestedId,
  onClose,
}: {
  id: string | null;
  starters: Recipe[];
  initialStarterId?: string;
  initialStarterCatalog?: string;
  initialSuggestedId?: string;
  onClose: () => void;
}) {
  const editing = id !== null;
  const existing = useQuery({
    queryKey: ["library", "recipe", id],
    queryFn: () => api.get<LibraryRecipe>(`/library/recipes/${seg(id!)}`),
    enabled: editing,
    staleTime: 0,
  });
  const [start, setStart] = useState(
    initialStarterId ?? starters.find((r) => r.id === "llama.cpp")?.id ?? starters[0]?.id ?? BLANK_RUNNER,
  );
  const [text, setText] = useState("");
  const [ready, setReady] = useState(false);
  const isBlank = start === BLANK_RUNNER || start === BLANK_SERVICE;
  const starterRecipe = useMemo(() => {
    if (isBlank) return undefined;
    if (initialStarterCatalog && start === initialStarterId) {
      return starters.find((r) => r.id === start && r.catalog_url === initialStarterCatalog) ?? starters.find((r) => r.id === start);
    }
    return starters.find((r) => r.id === start);
  }, [isBlank, starters, start, initialStarterId, initialStarterCatalog]);
  const starterCatalog = starterRecipe?.catalog_url;
  const starterOptions = useMemo(() => {
    const seen = new Set<string>();
    const list: { value: string; label: string; hint?: string }[] = [];
    const ordered =
      initialStarterId && initialStarterCatalog
        ? [
            ...starters.filter((r) => r.id === initialStarterId && r.catalog_url === initialStarterCatalog),
            ...starters.filter((r) => !(r.id === initialStarterId && r.catalog_url === initialStarterCatalog)),
          ]
        : starters;
    for (const r of ordered) {
      if (seen.has(r.id)) continue;
      seen.add(r.id);
      list.push({
        value: r.id,
        label: r.source === "builtin" ? r.name : `${r.name} (${r.source})`,
      });
    }
    list.push(
      { value: BLANK_RUNNER, label: "Blank runner", hint: "Minimal YAML scaffold for a model runner" },
      { value: BLANK_SERVICE, label: "Blank service", hint: "Minimal YAML scaffold for a web service" },
    );
    return list;
  }, [starters, initialStarterId, initialStarterCatalog]);
  const base = useQuery({
    queryKey: ["recipe-yaml", start, starterCatalog ?? ""],
    queryFn: () =>
      api.get<{ yaml: string }>(
        `/recipes/${seg(start)}${starterCatalog ? `?catalog=${encodeURIComponent(starterCatalog)}` : ""}`,
      ),
    enabled: !editing && !!start && !isBlank,
  });
  const save = useSaveRecipe();
  const [broken, setBroken] = useState(false);

  // Fill the editor from the recipe being edited, or from the selected starter/blank scaffold.
  useEffect(() => {
    if (editing && existing.data && !ready) {
      setText(existing.data.yaml);
      setReady(true);
    }
  }, [editing, existing.data, ready]);
  useEffect(() => {
    if (editing) return;
    if (start === BLANK_RUNNER) {
      setText(BLANK_RUNNER_YAML);
      setReady(true);
    } else if (start === BLANK_SERVICE) {
      setText(BLANK_SERVICE_YAML);
      setReady(true);
    }
  }, [editing, start]);
  useEffect(() => {
    if (!editing && !isBlank && base.data) {
      const forked = !!initialStarterId && start === initialStarterId;
      const nextId = forked ? (initialSuggestedId ?? `${initialStarterId}-custom`) : "";
      const baseName = yamlField(base.data.yaml, "name") || starterRecipe?.name || start;
      const nextName = forked ? `${baseName} (Custom)` : `My ${baseName}`;
      setText(setYamlField(setYamlField(base.data.yaml, "id", nextId), "name", nextName));
      setReady(true);
    }
  }, [editing, isBlank, base.data, start, initialStarterId, initialSuggestedId, starterRecipe?.name]);

  const recipeId = yamlField(text, "id");
  const idProblem = !editing && recipeId !== "" && !idOk.test(recipeId) ? "Use lowercase letters, digits, '.', '_' and '-'." : undefined;
  const canSave = ready && recipeId !== "" && !idProblem && text.trim() !== "" && !broken;
  const loadError = editing ? existing.error : !isBlank ? base.error : null;

  return (
    <DialogContent
      wide
      title={editing ? `Edit ${existing.data?.name ?? id}` : initialStarterId ? `Fork ${starterRecipe?.name ?? initialStarterId}` : "New recipe"}
      description={
        editing
          ? "Saved for all your computers at once. Engines already installed from it keep working as they are; you choose when to update them."
          : "A recipe tells llbox how to install and run an engine. Start from an existing recipe or a blank scaffold, then customize it. It's saved for all your computers."
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            loading={save.isPending}
            disabled={!canSave}
            onClick={() =>
              save.mutate(
                { id: editing ? id! : undefined, yaml: text, source: existing.data?.source ?? "written", origin: existing.data?.origin },
                {
                  onSuccess: () => {
                    toast.success(editing ? "Recipe saved" : "Recipe added", { description: "It's now on all your computers." });
                    onClose();
                  },
                },
              )
            }
          >
            {editing ? "Save" : "Add recipe"}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {!editing ? (
          <Field label="Start from" htmlFor="recipe-start" help="Copy an existing recipe or start from a blank scaffold.">
            <Select id="recipe-start" aria-label="Start from" value={start} onChange={(v) => { setReady(false); setStart(v); }} options={starterOptions} />
          </Field>
        ) : null}
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Name" htmlFor="recipe-name" help="What people see in the catalog.">
            <Input id="recipe-name" value={yamlField(text, "name")} onChange={(e) => setText(setYamlField(text, "name", e.target.value))} disabled={!ready} />
          </Field>
          <Field label="ID" htmlFor="recipe-id" error={idProblem} help={editing ? "A recipe keeps its id." : "A short name without spaces. It can't be changed later."}>
            <Input
              id="recipe-id"
              className="font-mono"
              value={recipeId}
              onChange={(e) => setText(setYamlField(text, "id", e.target.value.trim()))}
              disabled={editing || !ready}
              placeholder="my-engine"
              autoComplete="off"
              spellCheck={false}
            />
          </Field>
        </div>
        {loadError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(loadError)}</p>
        ) : !ready ? (
          <Skeleton className="h-64" />
        ) : (
          <div className="space-y-1.5">
            <span className="text-[13px] font-medium">Recipe</span>
            <CheckedEditor
              kind="recipe"
              language="yaml"
              value={text}
              onChange={setText}
              minHeight={280}
              extra={editing ? { id } : { new: true }}
              okMessage="No problems found."
              onChecked={setBroken}
            />
          </div>
        )}
        {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words whitespace-pre-wrap text-bad">{errorMessage(save.error)}</p> : null}
      </div>
    </DialogContent>
  );
}
