import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Eye, EyeOff, Pencil, Plus, RotateCcw, Save, Search, SlidersHorizontal, Star, Trash2, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import type { Param, ParamCatalog } from "@/lib/types";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Field, Input, Textarea } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";

export type ParamType = "int" | "float" | "bool" | "string" | "path" | "choice";

export type CustomParam = {
  key: string;
  label?: string;
  help?: string;
  type?: ParamType;
  group?: string;
  default?: string;
  unit?: string;
  options?: string[];
  min?: number;
  max?: number;
  step?: number;
  basic?: boolean;
  hidden?: boolean;
};

type SchemaFilter = "all" | "basic" | "advanced" | "customized" | "hidden";

type SchemaRow = {
  key: string;
  aliases?: string[];
  label: string;
  help?: string;
  type: ParamType;
  group: string;
  defaultVal: string;
  unit?: string;
  options: string[];
  min?: number;
  max?: number;
  step?: number;
  basic: boolean;
  hidden: boolean;
  discovered?: boolean;
  isCustomized: boolean;
  isNewCustom: boolean;
  override?: CustomParam;
};

const PARAM_TYPE_OPTIONS: { value: ParamType; label: string }[] = [
  { value: "string", label: "string" },
  { value: "int", label: "int" },
  { value: "float", label: "float" },
  { value: "bool", label: "bool" },
  { value: "path", label: "path" },
  { value: "choice", label: "choice" },
];

const FILTER_OPTIONS: { value: SchemaFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "basic", label: "Basic" },
  { value: "advanced", label: "Advanced" },
  { value: "customized", label: "Customized" },
  { value: "hidden", label: "Hidden" },
];

function matchKey(target: string, key: string, aliases?: string[]): boolean {
  const t = target.trim().toLowerCase();
  if (!t) return false;
  if (key.toLowerCase() === t) return true;
  return (aliases ?? []).some((a) => a.toLowerCase() === t);
}

function findOverride(overrides: CustomParam[], key: string, aliases?: string[]): CustomParam | undefined {
  return overrides.find((o) => matchKey(o.key, key, aliases));
}

function pruneOverride(o: CustomParam): CustomParam | null {
  const key = o.key.trim();
  if (!key) return null;
  const cleaned: CustomParam = { key };
  if (o.label?.trim()) cleaned.label = o.label.trim();
  if (o.help?.trim()) cleaned.help = o.help.trim();
  if (o.type) cleaned.type = o.type;
  if (o.group?.trim()) cleaned.group = o.group.trim();
  if (o.default !== undefined && o.default !== "") cleaned.default = o.default;
  if (o.unit?.trim()) cleaned.unit = o.unit.trim();
  if (o.options && o.options.length > 0) cleaned.options = o.options;
  if (o.min !== undefined && Number.isFinite(o.min)) cleaned.min = o.min;
  if (o.max !== undefined && Number.isFinite(o.max)) cleaned.max = o.max;
  if (o.step !== undefined && Number.isFinite(o.step)) cleaned.step = o.step;
  if (o.basic !== undefined) cleaned.basic = o.basic;
  if (o.hidden) cleaned.hidden = true;

  const hasEffect =
    cleaned.label !== undefined ||
    cleaned.help !== undefined ||
    cleaned.type !== undefined ||
    cleaned.group !== undefined ||
    cleaned.default !== undefined ||
    cleaned.unit !== undefined ||
    cleaned.options !== undefined ||
    cleaned.min !== undefined ||
    cleaned.max !== undefined ||
    cleaned.step !== undefined ||
    cleaned.basic !== undefined ||
    cleaned.hidden === true;

  return hasEffect ? cleaned : null;
}

function normalizeOverrides(list: CustomParam[]): CustomParam[] {
  return [...list]
    .map(pruneOverride)
    .filter((x): x is CustomParam => x !== null)
    .sort((a, b) => a.key.localeCompare(b.key));
}

function overridesEqual(a: CustomParam[], b: CustomParam[]): boolean {
  return JSON.stringify(normalizeOverrides(a)) === JSON.stringify(normalizeOverrides(b));
}

function paramDefaultStr(v: unknown): string {
  if (v === undefined || v === null) return "";
  return String(v);
}

function mergeSchemaRows(baseParams: Param[], serverOverrides: CustomParam[], activeOverrides: CustomParam[]): SchemaRow[] {
  const rows: SchemaRow[] = [];
  const usedOverrideKeys = new Set<string>();

  for (const p of baseParams) {
    const ov = findOverride(activeOverrides, p.key, p.aliases);
    if (ov) usedOverrideKeys.add(ov.key.toLowerCase());
    rows.push({
      key: p.key,
      aliases: p.aliases,
      label: ov?.label || p.label || p.key,
      help: ov?.help ?? p.help,
      type: ov?.type || p.type,
      group: ov?.group || p.group || "Other",
      defaultVal: ov?.default !== undefined ? ov.default : paramDefaultStr(p.default),
      unit: ov?.unit ?? p.unit,
      options: ov?.options?.length ? ov.options : (p.options ?? []).map((o) => o.value),
      min: ov?.min !== undefined ? ov.min : p.min,
      max: ov?.max !== undefined ? ov.max : p.max,
      step: ov?.step !== undefined ? ov.step : p.step,
      basic: ov?.basic !== undefined ? ov.basic : Boolean(p.basic),
      hidden: Boolean(ov?.hidden),
      discovered: p.discovered,
      isCustomized: Boolean(ov),
      isNewCustom: false,
      override: ov,
    });
  }

  for (const sOv of serverOverrides) {
    if (baseParams.some((p) => matchKey(sOv.key, p.key, p.aliases))) continue;
    const ov = findOverride(activeOverrides, sOv.key);
    if (ov) usedOverrideKeys.add(ov.key.toLowerCase());
    const src = ov ?? sOv;
    rows.push({
      key: src.key,
      label: src.label || src.key,
      help: src.help,
      type: src.type || "string",
      group: src.group || "Custom",
      defaultVal: src.default ?? "",
      unit: src.unit,
      options: src.options ?? [],
      min: src.min,
      max: src.max,
      step: src.step,
      basic: src.basic ?? false,
      hidden: ov ? Boolean(ov.hidden) : false,
      isCustomized: Boolean(ov),
      isNewCustom: false,
      override: ov,
    });
  }

  for (const ov of activeOverrides) {
    if (usedOverrideKeys.has(ov.key.toLowerCase())) continue;
    rows.push({
      key: ov.key,
      label: ov.label || ov.key,
      help: ov.help,
      type: ov.type || "string",
      group: ov.group || "Custom",
      defaultVal: ov.default ?? "",
      unit: ov.unit,
      options: ov.options ?? [],
      min: ov.min,
      max: ov.max,
      step: ov.step,
      basic: ov.basic ?? true,
      hidden: Boolean(ov.hidden),
      isCustomized: true,
      isNewCustom: true,
      override: ov,
    });
  }

  return rows;
}

export function EngineParamsTab({ installId, canEdit }: { installId: string; canEdit: boolean }) {
  const qc = useQueryClient();

  const paramsQ = useQuery({
    queryKey: ["installs", installId, "params"],
    queryFn: () => api.get<ParamCatalog>(`/installs/${seg(installId)}/params`),
  });

  const customQ = useQuery({
    queryKey: ["installs", installId, "params-custom"],
    queryFn: () => api.get<{ overrides?: CustomParam[] }>(`/installs/${seg(installId)}/params/custom`),
  });

  const serverOverrides = useMemo(() => customQ.data?.overrides ?? [], [customQ.data]);
  const [draftOverrides, setDraftOverrides] = useState<CustomParam[] | null>(null);
  const activeOverrides = draftOverrides ?? serverOverrides;

  const rows = useMemo(
    () => mergeSchemaRows(paramsQ.data?.params ?? [], serverOverrides, activeOverrides),
    [paramsQ.data, serverOverrides, activeOverrides],
  );

  const knownKeys = useMemo(() => rows.map((r) => r.key), [rows]);
  const existingGroups = useMemo(() => [...new Set(rows.map((r) => r.group).filter(Boolean))].sort(), [rows]);

  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<SchemaFilter>("all");
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [addingNew, setAddingNew] = useState(false);

  const dirty = draftOverrides !== null && !overridesEqual(draftOverrides, serverOverrides);

  const updateOverride = (key: string, aliases: string[] | undefined, updater: (prev: CustomParam) => CustomParam | null) => {
    const base = draftOverrides ?? serverOverrides;
    const idx = base.findIndex((o) => matchKey(o.key, key, aliases));
    const current: CustomParam = idx >= 0 ? { ...base[idx] } : { key };
    const next = updater(current);
    const cleaned = next ? pruneOverride(next) : null;
    const updated = [...base];
    if (idx >= 0) {
      if (cleaned) updated[idx] = cleaned;
      else updated.splice(idx, 1);
    } else if (cleaned) {
      updated.push(cleaned);
    }
    setDraftOverrides(updated);
  };

  const saveSchema = useMutation({
    mutationFn: (overrides: CustomParam[]) =>
      api.put<{ overrides: CustomParam[] }>(`/installs/${seg(installId)}/params/custom`, {
        overrides: normalizeOverrides(overrides),
      }),
    onSuccess: () => {
      setDraftOverrides(null);
      setEditingKey(null);
      void qc.invalidateQueries({ queryKey: ["installs", installId, "params"] });
      void qc.invalidateQueries({ queryKey: ["installs", installId, "params-custom"] });
      void qc.invalidateQueries({ queryKey: ["models", "catalog", installId] });
      toast.success("Parameter schema saved");
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const resetOverrides = useMutation({
    mutationFn: () => api.put<{ overrides: CustomParam[] }>(`/installs/${seg(installId)}/params/custom`, { overrides: [] }),
    onSuccess: () => {
      setDraftOverrides(null);
      setEditingKey(null);
      setAddingNew(false);
      void qc.invalidateQueries({ queryKey: ["installs", installId, "params"] });
      void qc.invalidateQueries({ queryKey: ["installs", installId, "params-custom"] });
      void qc.invalidateQueries({ queryKey: ["models", "catalog", installId] });
      toast.success("Parameter overrides reset");
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const needle = search.trim().toLowerCase();
  const filteredRows = useMemo(
    () =>
      rows.filter((r) => {
        if (filter === "basic" && (r.hidden || !r.basic)) return false;
        if (filter === "advanced" && (r.hidden || r.basic)) return false;
        if (filter === "customized" && !r.isCustomized) return false;
        if (filter === "hidden" && !r.hidden) return false;
        if (!needle) return true;
        return [r.key, r.label, r.group, r.help ?? "", ...(r.aliases ?? [])].some((s) => s.toLowerCase().includes(needle));
      }),
    [rows, filter, needle],
  );

  return (
    <div className="space-y-6">
      <EngineDefaultsCard installId={installId} canEdit={canEdit} knownKeys={knownKeys} />

      <Card>
        <CardHeader
          icon={<SlidersHorizontal />}
          title="Parameters schema"
          description="Promote flags to Basic, hide noisy options, customize labels and defaults, or add custom flags for models on this engine."
          actions={
            canEdit ? (
              <div className="flex flex-wrap items-center gap-2">
                {serverOverrides.length > 0 && !dirty ? (
                  <Confirm
                    trigger={
                      <Button size="sm" variant="ghost" loading={resetOverrides.isPending}>
                        <RotateCcw /> Reset overrides
                      </Button>
                    }
                    title="Reset all parameter overrides?"
                    description="This removes all custom flags, visibility toggles, and label or default customizations for this engine."
                    confirmLabel="Reset overrides"
                    danger
                    onConfirm={() => resetOverrides.mutateAsync().catch(() => undefined)}
                  />
                ) : null}
                <Button size="sm" variant="outline" onClick={() => setAddingNew((v) => !v)} aria-expanded={addingNew}>
                  <Plus /> Add custom parameter
                </Button>
              </div>
            ) : null
          }
        />
        <CardBody className="space-y-3">
          {!canEdit ? (
            <p className="text-xs text-muted">You can inspect this engine&apos;s parameter schema, but need permission to edit it.</p>
          ) : null}

          {addingNew && canEdit ? (
            <AddCustomParamForm
              existingKeys={knownKeys}
              existingGroups={existingGroups}
              onCancel={() => setAddingNew(false)}
              onAdd={(item) => {
                const base = draftOverrides ?? serverOverrides;
                setDraftOverrides([...base, item]);
                setAddingNew(false);
                toast.success(`Added ${item.key} to draft`);
              }}
            />
          ) : null}

          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-48 flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Search flags, labels, groups…"
                aria-label="Search parameter schema"
                className="pr-8 pl-8"
              />
              {search ? (
                <button
                  type="button"
                  aria-label="Clear search"
                  onClick={() => setSearch("")}
                  className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
                >
                  <X className="size-3.5" />
                </button>
              ) : null}
            </div>
            <SegmentedControl value={filter} onChange={setFilter} options={FILTER_OPTIONS} label="Filter parameters" />
            <span className="ml-auto text-xs text-muted tabular">
              {filteredRows.length} of {rows.length}
            </span>
          </div>

          {paramsQ.isPending || customQ.isPending ? (
            <Skeleton className="h-56" />
          ) : paramsQ.isError || customQ.isError ? (
            <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">
              {errorMessage(paramsQ.error ?? customQ.error)}
            </p>
          ) : filteredRows.length === 0 ? (
            <Empty icon={<SlidersHorizontal />} title={rows.length === 0 ? "No parameters discovered" : "No matching parameters"}>
              {rows.length === 0
                ? "Add a custom parameter to define flags for models using this engine."
                : "Try clearing the search query or choosing a different filter."}
            </Empty>
          ) : (
            <div className="divide-y divide-line rounded-[3px] border border-line bg-surface">
              {filteredRows.map((row) => {
                const isEditing = editingKey === row.key;
                return (
                  <div key={row.key} className={cn("px-3.5 py-2.5", row.hidden && "bg-raised/40")}>
                    <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
                      <div className={cn("min-w-0 flex-1 basis-64", row.hidden && "opacity-65")}>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <code className="rounded-[2px] border border-line bg-raised px-1.5 py-0.5 font-mono text-[12px] text-fg">
                            {row.key}
                          </code>
                          <span className="text-[13px] font-medium">{row.label}</span>
                          <Badge>{row.type}</Badge>
                          <Badge tone="neutral">{row.group}</Badge>
                          {row.basic && !row.hidden ? <Badge tone="accent">Basic</Badge> : null}
                          {row.hidden ? <Badge tone="warn">Hidden</Badge> : null}
                          {row.isCustomized ? <Badge tone="ok">Customized</Badge> : null}
                          {row.discovered ? <Badge>discovered</Badge> : null}
                        </div>
                        {row.help ? <p className="mt-1 line-clamp-2 text-xs leading-relaxed text-muted">{row.help}</p> : null}
                        {row.defaultVal || row.unit || row.options.length > 0 || row.min !== undefined || row.max !== undefined ? (
                          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-faint">
                            {row.defaultVal ? <span>default: <code className="font-mono">{row.defaultVal}</code></span> : null}
                            {row.unit ? <span>unit: {row.unit}</span> : null}
                            {row.min !== undefined || row.max !== undefined ? (
                              <span className="tabular">
                                range: {row.min ?? "−∞"}..{row.max ?? "+∞"}
                                {row.step !== undefined ? ` (step ${row.step})` : ""}
                              </span>
                            ) : null}
                            {row.options.length > 0 ? <span className="truncate">options: {row.options.join(", ")}</span> : null}
                          </div>
                        ) : null}
                      </div>

                      {canEdit ? (
                        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                          <Button
                            size="sm"
                            variant={row.basic ? "secondary" : "outline"}
                            aria-pressed={row.basic}
                            disabled={row.hidden}
                            title={row.basic ? "Demote to Advanced" : "Promote to Basic"}
                            onClick={() =>
                              updateOverride(row.key, row.aliases, (prev) => ({
                                ...prev,
                                basic: !row.basic,
                              }))
                            }
                          >
                            <Star className={cn(row.basic && "text-accent")} />
                            {row.basic ? "Basic" : "Advanced"}
                          </Button>
                          <Button
                            size="sm"
                            variant={row.hidden ? "secondary" : "outline"}
                            aria-pressed={row.hidden}
                            title={row.hidden ? "Show in model editors" : "Hide from model editors"}
                            onClick={() => {
                              if (row.isNewCustom && !row.hidden) {
                                // New custom flags with hidden=true are ignored on save; remove directly or mark hidden?
                                updateOverride(row.key, row.aliases, (prev) => ({ ...prev, hidden: true }));
                                return;
                              }
                              updateOverride(row.key, row.aliases, (prev) => {
                                const nextHidden = !row.hidden;
                                const next: CustomParam = { ...prev };
                                if (nextHidden) next.hidden = true;
                                else delete next.hidden;
                                return next;
                              });
                            }}
                          >
                            {row.hidden ? <Eye /> : <EyeOff />}
                            {row.hidden ? "Show" : "Hide"}
                          </Button>
                          <Button
                            size="sm"
                            variant={isEditing ? "secondary" : "ghost"}
                            aria-expanded={isEditing}
                            onClick={() => setEditingKey(isEditing ? null : row.key)}
                          >
                            <Pencil /> Edit
                          </Button>
                          {row.isCustomized ? (
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`Revert ${row.key} override`}
                              title="Clear override for this parameter"
                              onClick={() => {
                                updateOverride(row.key, row.aliases, () => null);
                                if (isEditing) setEditingKey(null);
                              }}
                            >
                              <Trash2 />
                            </Button>
                          ) : null}
                        </div>
                      ) : null}
                    </div>

                    {isEditing && canEdit ? (
                      <InlineParamEditor
                        row={row}
                        existingGroups={existingGroups}
                        onCancel={() => setEditingKey(null)}
                        onApply={(patch) => {
                          updateOverride(row.key, row.aliases, (prev) => ({ ...prev, ...patch }));
                          setEditingKey(null);
                        }}
                      />
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </CardBody>
      </Card>

      {canEdit && (dirty || saveSchema.isPending) ? (
        <div className="sticky bottom-3 z-10 flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-surface px-3.5 py-2.5 shadow-pop">
          <span className="min-w-0 flex-1 text-[13px] text-muted">
            Unsaved schema changes ({normalizeOverrides(activeOverrides).length} override{normalizeOverrides(activeOverrides).length === 1 ? "" : "s"}).
          </span>
          <Button
            size="sm"
            variant="ghost"
            disabled={saveSchema.isPending || resetOverrides.isPending}
            onClick={() => {
              setDraftOverrides(null);
              setEditingKey(null);
            }}
          >
            Discard
          </Button>
          {(serverOverrides.length > 0 || activeOverrides.length > 0) ? (
            <Confirm
              trigger={
                <Button size="sm" variant="outline" disabled={saveSchema.isPending} loading={resetOverrides.isPending}>
                  <RotateCcw /> Reset overrides
                </Button>
              }
              title="Reset all parameter overrides?"
              description="This removes all custom flags, visibility toggles, and label or default customizations for this engine."
              confirmLabel="Reset overrides"
              danger
              onConfirm={() => resetOverrides.mutateAsync().catch(() => undefined)}
            />
          ) : null}
          <Button
            size="sm"
            variant="primary"
            loading={saveSchema.isPending}
            disabled={resetOverrides.isPending}
            onClick={() => saveSchema.mutate(activeOverrides)}
          >
            <Save /> Save schema
          </Button>
        </div>
      ) : null}
    </div>
  );
}

// ---- Engine Shared Defaults (`install:<id>` layer) ----

type DefaultEntry = { id: number; key: string; value: string };

const INVALID_LAYER_KEY_RE = /[=[\]#;\s]/;

function toDefaultEntries(params: Record<string, string>): DefaultEntry[] {
  return Object.entries(params)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value], idx) => ({ id: idx + 1, key, value }));
}

function entriesToMap(entries: DefaultEntry[]): { map: Record<string, string>; error: string | null } {
  const map: Record<string, string> = {};
  for (const e of entries) {
    const k = e.key.trim();
    if (!k && e.value === "") continue;
    if (!k) return { map, error: "Each default entry needs a flag key." };
    if (INVALID_LAYER_KEY_RE.test(k)) return { map, error: `Invalid flag key "${k}" (cannot contain spaces or = [ ] # ;).` };
    if (Object.prototype.hasOwnProperty.call(map, k)) return { map, error: `Duplicate flag key "${k}".` };
    if (/[\r\n]/.test(e.value)) return { map, error: `Value for "${k}" must be a single line.` };
    map[k] = e.value;
  }
  return { map, error: null };
}

function EngineDefaultsCard({ installId, canEdit, knownKeys }: { installId: string; canEdit: boolean; knownKeys: string[] }) {
  const qc = useQueryClient();
  const scope = `install:${installId}`;
  const layerQ = useQuery({
    queryKey: ["param-layers", scope],
    queryFn: () => api.get<{ scope: string; params?: Record<string, string> }>("/param-layers", { scope }),
  });

  const savedParams = useMemo(() => layerQ.data?.params ?? {}, [layerQ.data]);
  const [draftEntries, setDraftEntries] = useState<DefaultEntry[] | null>(null);
  const entries = useMemo(() => draftEntries ?? toDefaultEntries(savedParams), [draftEntries, savedParams]);
  const parsed = useMemo(() => entriesToMap(entries), [entries]);

  const dirty = useMemo(() => {
    if (draftEntries === null) return false;
    if (parsed.error) return true;
    const aKeys = Object.keys(parsed.map).sort();
    const bKeys = Object.keys(savedParams).sort();
    if (aKeys.length !== bKeys.length) return true;
    return aKeys.some((k, i) => k !== bKeys[i] || parsed.map[k] !== savedParams[k]);
  }, [draftEntries, parsed, savedParams]);

  const saveDefaults = useMutation({
    mutationFn: (params: Record<string, string>) => api.put("/param-layers", { params }, { scope }),
    onSuccess: () => {
      setDraftEntries(null);
      void qc.invalidateQueries({ queryKey: ["param-layers", scope] });
      void qc.invalidateQueries({ queryKey: ["models"] });
      toast.success("Engine defaults saved");
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const addEntry = () => {
    const base = draftEntries ?? toDefaultEntries(savedParams);
    const nextId = base.reduce((m, x) => Math.max(m, x.id), 0) + 1;
    setDraftEntries([...base, { id: nextId, key: "", value: "" }]);
  };

  const patchEntry = (id: number, patch: Partial<DefaultEntry>) => {
    const base = draftEntries ?? toDefaultEntries(savedParams);
    setDraftEntries(base.map((e) => (e.id === id ? { ...e, ...patch } : e)));
  };

  const removeEntry = (id: number) => {
    const base = draftEntries ?? toDefaultEntries(savedParams);
    setDraftEntries(base.filter((e) => e.id !== id));
  };

  const listId = `engine-default-keys-${installId}`;

  return (
    <Card>
      <CardHeader
        title={
          <span className="inline-flex items-center gap-2">
            <span>Engine shared defaults</span>
            <code className="rounded-[2px] border border-line bg-raised px-1.5 py-0.5 font-mono text-[11px] font-normal text-muted">[*]</code>
          </span>
        }
        description="Default flags inherited by every model on this engine unless overridden by a tag, profile, or model."
        actions={
          canEdit ? (
            <div className="flex flex-wrap items-center gap-1.5">
              {dirty ? (
                <>
                  <Button size="sm" variant="ghost" disabled={saveDefaults.isPending} onClick={() => setDraftEntries(null)}>
                    Discard
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    loading={saveDefaults.isPending}
                    disabled={!!parsed.error}
                    onClick={() => saveDefaults.mutate(parsed.map)}
                  >
                    <Save /> Save defaults
                  </Button>
                </>
              ) : null}
              <Button size="sm" variant="outline" onClick={addEntry}>
                <Plus /> Add default
              </Button>
            </div>
          ) : null
        }
      />
      <CardBody className="space-y-2.5">
        {layerQ.isPending ? (
          <Skeleton className="h-16" />
        ) : layerQ.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(layerQ.error)}</p>
        ) : entries.length === 0 ? (
          <p className="rounded-[3px] border border-dashed border-line bg-surface/60 px-3 py-4 text-[13px] text-muted">
            No shared defaults set for this engine.
          </p>
        ) : (
          <div className="space-y-1.5">
            {entries.map((entry) => (
              <div key={entry.id} className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <Input
                  aria-label="Default parameter key"
                  placeholder="flag-name (e.g. ctx-size)"
                  list={canEdit ? listId : undefined}
                  value={entry.key}
                  disabled={!canEdit}
                  onChange={(e) => patchEntry(entry.id, { key: e.target.value })}
                  className="h-8 font-mono text-[12px] sm:w-56 sm:shrink-0"
                />
                <Input
                  aria-label="Default parameter value"
                  placeholder="value"
                  value={entry.value}
                  disabled={!canEdit}
                  onChange={(e) => patchEntry(entry.id, { value: e.target.value })}
                  className="h-8 min-w-0 flex-1 font-mono text-[12px]"
                />
                {canEdit ? (
                  <Button size="icon-sm" variant="ghost" aria-label={`Remove ${entry.key || "default"}`} onClick={() => removeEntry(entry.id)}>
                    <X />
                  </Button>
                ) : null}
              </div>
            ))}
          </div>
        )}
        {canEdit && knownKeys.length > 0 ? (
          <datalist id={listId}>
            {knownKeys.map((k) => (
              <option key={k} value={k} />
            ))}
          </datalist>
        ) : null}
        {parsed.error && dirty ? <p className="text-xs text-bad">{parsed.error}</p> : null}
      </CardBody>
    </Card>
  );
}

// ---- Inline parameter override editor ----

function parseNum(v: string): number | undefined {
  const t = v.trim();
  if (!t) return undefined;
  const n = Number(t);
  return Number.isFinite(n) ? n : undefined;
}

function InlineParamEditor({
  row,
  existingGroups,
  onCancel,
  onApply,
}: {
  row: SchemaRow;
  existingGroups: string[];
  onCancel: () => void;
  onApply: (patch: Partial<CustomParam>) => void;
}) {
  const [label, setLabel] = useState(row.label);
  const [group, setGroup] = useState(row.group);
  const [type, setType] = useState<ParamType>(row.type);
  const [defaultVal, setDefaultVal] = useState(row.defaultVal);
  const [unit, setUnit] = useState(row.unit ?? "");
  const [minStr, setMinStr] = useState(row.min !== undefined ? String(row.min) : "");
  const [maxStr, setMaxStr] = useState(row.max !== undefined ? String(row.max) : "");
  const [stepStr, setStepStr] = useState(row.step !== undefined ? String(row.step) : "");
  const [optionsStr, setOptionsStr] = useState(row.options.join(", "));
  const [help, setHelp] = useState(row.help ?? "");

  const numeric = type === "int" || type === "float";
  const idBase = `edit-param-${row.key}`;
  const groupListId = `param-groups-${row.key}`;

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const patch: Partial<CustomParam> = {};
    const ov = row.override;

    if (label.trim() !== row.label || ov?.label !== undefined) patch.label = label.trim() || undefined;
    if (group.trim() !== row.group || ov?.group !== undefined) patch.group = group.trim() || undefined;
    if (type !== row.type || ov?.type !== undefined) patch.type = type;
    if (defaultVal !== row.defaultVal || ov?.default !== undefined) patch.default = defaultVal;
    if (unit.trim() !== (row.unit ?? "") || ov?.unit !== undefined) patch.unit = unit.trim() || undefined;
    if (help.trim() !== (row.help ?? "") || ov?.help !== undefined) patch.help = help.trim() || undefined;

    if (numeric) {
      const nextMin = parseNum(minStr);
      const nextMax = parseNum(maxStr);
      const nextStep = parseNum(stepStr);
      if (nextMin !== row.min || ov?.min !== undefined) patch.min = nextMin;
      if (nextMax !== row.max || ov?.max !== undefined) patch.max = nextMax;
      if (nextStep !== row.step || ov?.step !== undefined) patch.step = nextStep;
    }

    if (type === "choice") {
      const parsedOpts = optionsStr
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      if (parsedOpts.join(",") !== row.options.join(",") || ov?.options !== undefined) {
        patch.options = parsedOpts;
      }
    }

    onApply(patch);
  };

  return (
    <form onSubmit={submit} className="mt-3 rounded-[3px] border border-line bg-bg p-3 space-y-3">
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        <Field label="Label" htmlFor={`${idBase}-label`}>
          <Input id={`${idBase}-label`} value={label} onChange={(e) => setLabel(e.target.value)} className="h-8" />
        </Field>
        <Field label="Group" htmlFor={`${idBase}-group`}>
          <Input id={`${idBase}-group`} value={group} list={groupListId} onChange={(e) => setGroup(e.target.value)} className="h-8" />
          <datalist id={groupListId}>
            {existingGroups.map((g) => (
              <option key={g} value={g} />
            ))}
          </datalist>
        </Field>
        <Field label="Type" htmlFor={`${idBase}-type`}>
          <Select id={`${idBase}-type`} aria-label="Type" value={type} onChange={(v) => setType(v as ParamType)} options={PARAM_TYPE_OPTIONS} className="h-8" />
        </Field>
        <Field label="Default" htmlFor={`${idBase}-default`}>
          <Input id={`${idBase}-default`} value={defaultVal} onChange={(e) => setDefaultVal(e.target.value)} className="h-8 font-mono text-[12px]" />
        </Field>
        <Field label="Unit" htmlFor={`${idBase}-unit`}>
          <Input id={`${idBase}-unit`} value={unit} onChange={(e) => setUnit(e.target.value)} placeholder="e.g. tokens, MB, ms" className="h-8" />
        </Field>
        {type === "choice" ? (
          <Field label="Options (comma-separated)" htmlFor={`${idBase}-options`}>
            <Input id={`${idBase}-options`} value={optionsStr} onChange={(e) => setOptionsStr(e.target.value)} placeholder="auto, f16, q8_0, q4_0" className="h-8 font-mono text-[12px]" />
          </Field>
        ) : null}
        {numeric ? (
          <>
            <Field label="Min" htmlFor={`${idBase}-min`}>
              <Input id={`${idBase}-min`} type="number" step="any" value={minStr} onChange={(e) => setMinStr(e.target.value)} className="h-8 tabular" />
            </Field>
            <Field label="Max" htmlFor={`${idBase}-max`}>
              <Input id={`${idBase}-max`} type="number" step="any" value={maxStr} onChange={(e) => setMaxStr(e.target.value)} className="h-8 tabular" />
            </Field>
            <Field label="Step" htmlFor={`${idBase}-step`}>
              <Input id={`${idBase}-step`} type="number" step="any" value={stepStr} onChange={(e) => setStepStr(e.target.value)} className="h-8 tabular" />
            </Field>
          </>
        ) : null}
      </div>
      <Field label="Help text" htmlFor={`${idBase}-help`}>
        <Textarea id={`${idBase}-help`} value={help} onChange={(e) => setHelp(e.target.value)} rows={2} className="min-h-14 text-[13px]" />
      </Field>
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
        <Button size="sm" variant="primary" type="submit">
          Apply
        </Button>
      </div>
    </form>
  );
}

// ---- Add custom parameter form ----

function AddCustomParamForm({
  existingKeys,
  existingGroups,
  onCancel,
  onAdd,
}: {
  existingKeys: string[];
  existingGroups: string[];
  onCancel: () => void;
  onAdd: (item: CustomParam) => void;
}) {
  const [key, setKey] = useState("");
  const [label, setLabel] = useState("");
  const [type, setType] = useState<ParamType>("string");
  const [group, setGroup] = useState("Custom");
  const [defaultVal, setDefaultVal] = useState("");
  const [optionsStr, setOptionsStr] = useState("");
  const [basic, setBasic] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = key.trim();
    if (!trimmed) {
      setError("Flag key is required.");
      return;
    }
    if (INVALID_LAYER_KEY_RE.test(trimmed)) {
      setError("Flag key cannot contain spaces or = [ ] # ;.");
      return;
    }
    if (existingKeys.some((k) => k.toLowerCase() === trimmed.toLowerCase())) {
      setError(`Parameter "${trimmed}" already exists in the schema.`);
      return;
    }
    const item: CustomParam = {
      key: trimmed,
      label: label.trim() || undefined,
      type,
      group: group.trim() || "Custom",
      default: defaultVal !== "" ? defaultVal : undefined,
      basic,
    };
    if (type === "choice") {
      const opts = optionsStr
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      if (opts.length > 0) item.options = opts;
    }
    onAdd(item);
  };

  return (
    <form onSubmit={submit} className="rounded-[3px] border border-line bg-bg p-3.5 space-y-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[13px] font-semibold">New custom parameter</span>
        <Button size="icon-sm" variant="ghost" aria-label="Close new parameter form" onClick={onCancel}>
          <X />
        </Button>
      </div>
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        <Field label="Flag key" htmlFor="add-param-key" error={error}>
          <Input
            id="add-param-key"
            value={key}
            onChange={(e) => {
              setKey(e.target.value);
              if (error) setError(null);
            }}
            placeholder="e.g. cache-type-k"
            className="h-8 font-mono text-[12px]"
          />
        </Field>
        <Field label="Label" htmlFor="add-param-label">
          <Input id="add-param-label" value={label} onChange={(e) => setLabel(e.target.value)} placeholder="e.g. KV cache type (K)" className="h-8" />
        </Field>
        <Field label="Type" htmlFor="add-param-type">
          <Select id="add-param-type" aria-label="Type" value={type} onChange={(v) => setType(v as ParamType)} options={PARAM_TYPE_OPTIONS} className="h-8" />
        </Field>
        <Field label="Group" htmlFor="add-param-group">
          <Input id="add-param-group" value={group} list="add-param-groups" onChange={(e) => setGroup(e.target.value)} className="h-8" />
          <datalist id="add-param-groups">
            {existingGroups.map((g) => (
              <option key={g} value={g} />
            ))}
          </datalist>
        </Field>
        <Field label="Default" htmlFor="add-param-default">
          <Input id="add-param-default" value={defaultVal} onChange={(e) => setDefaultVal(e.target.value)} className="h-8 font-mono text-[12px]" />
        </Field>
        {type === "choice" ? (
          <Field label="Options (comma-separated)" htmlFor="add-param-options">
            <Input id="add-param-options" value={optionsStr} onChange={(e) => setOptionsStr(e.target.value)} placeholder="f16, q8_0, q4_0" className="h-8 font-mono text-[12px]" />
          </Field>
        ) : (
          <div className="flex items-end pb-1">
            <label className="flex items-center gap-2 text-[13px]">
              <Switch checked={basic} onChange={setBasic} label="Show in Basic view" />
              <span>Show in Basic view</span>
            </label>
          </div>
        )}
      </div>
      {type === "choice" ? (
        <label className="flex items-center gap-2 text-[13px]">
          <Switch checked={basic} onChange={setBasic} label="Show in Basic view" />
          <span>Show in Basic view</span>
        </label>
      ) : null}
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
        <Button size="sm" variant="primary" type="submit">
          <Plus /> Add parameter
        </Button>
      </div>
    </form>
  );
}
