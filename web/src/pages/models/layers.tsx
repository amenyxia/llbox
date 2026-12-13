import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, Layers as LayersIcon, Plus, RotateCcw, Search, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstalls, useModels } from "@/lib/queries";
import type { Param, ParamCatalog } from "@/lib/types";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Input, Textarea } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { ParamControl, parseIniLines, serializeIniParams, validateParam, type Params } from "./params-editor";

type Layer = { scope: string; name?: string; params: Params };
type EditorMode = "form" | "raw";

const EDITOR_MODES: readonly { value: EditorMode; label: string }[] = [
  { value: "form", label: "Form" },
  { value: "raw", label: "Raw key = value" },
];

function scopeMeta(scope: string): { kind: "install" | "family" | "tag" | "profile"; title: string; iniTag: string } {
  if (scope.startsWith("install:")) {
    return { kind: "install", title: "Engine default", iniTag: "[*]" };
  }
  if (scope.startsWith("family:")) {
    const rest = scope.slice("family:".length);
    const slash = rest.indexOf("/");
    const fam = slash >= 0 ? rest.slice(slash + 1) : rest;
    return { kind: "family", title: fam, iniTag: `[family.${fam}]` };
  }
  if (scope.startsWith("tag:")) {
    const rest = scope.slice("tag:".length);
    const slash = rest.indexOf("/");
    const tag = slash >= 0 ? rest.slice(slash + 1) : rest;
    return { kind: "tag", title: tag, iniTag: `[tag.${tag}]` };
  }
  const name = scope.startsWith("profile:") ? scope.slice("profile:".length) : scope;
  return { kind: "profile", title: name, iniTag: `profile:${name}` };
}

function AddScopeInline({
  label,
  placeholder,
  suggestions,
  disabled,
  onAdd,
}: {
  label: string;
  placeholder: string;
  suggestions: string[];
  disabled?: boolean;
  onAdd: (name: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [val, setVal] = useState("");
  const listId = `suggest-${label.toLowerCase().replace(/\s+/g, "-")}`;

  const submit = (rawName: string) => {
    const name = rawName.trim();
    if (!name) return;
    if (/[/\r\n[\]]/.test(name)) {
      toast.error("Invalid name", { description: "Cannot contain /, brackets, or newlines." });
      return;
    }
    onAdd(name);
    setVal("");
    setOpen(false);
  };

  if (!open) {
    return (
      <div className="space-y-1.5 px-2 pt-1 pb-2">
        <button
          type="button"
          disabled={disabled}
          onClick={() => setOpen(true)}
          className="inline-flex items-center gap-1 rounded-[2px] px-1.5 py-1 text-xs font-medium text-muted hover:bg-raised hover:text-fg disabled:opacity-50"
        >
          <Plus className="size-3.5" /> {label}
        </button>
        {suggestions.length > 0 && !disabled ? (
          <div className="flex flex-wrap gap-1 px-1">
            {suggestions.slice(0, 6).map((s) => (
              <button
                key={s}
                type="button"
                onClick={() => onAdd(s)}
                title={`Create layer for ${s}`}
                className="inline-flex items-center gap-0.5 rounded-[2px] border border-dashed border-line px-1.5 py-0.5 text-[11px] text-muted hover:border-accent/50 hover:text-fg"
              >
                <Plus className="size-2.5" /> {s}
              </button>
            ))}
          </div>
        ) : null}
      </div>
    );
  }

  return (
    <form
      className="flex items-center gap-1 px-2 pt-1 pb-2"
      onSubmit={(e) => {
        e.preventDefault();
        submit(val);
      }}
    >
      <Input
        value={val}
        onChange={(e) => setVal(e.target.value)}
        placeholder={placeholder}
        list={suggestions.length ? listId : undefined}
        autoFocus
        className="h-7 min-w-0 flex-1 text-xs"
      />
      {suggestions.length ? (
        <datalist id={listId}>
          {suggestions.map((s) => (
            <option key={s} value={s} />
          ))}
        </datalist>
      ) : null}
      <Button size="sm" type="submit" variant="primary" className="h-7 px-2 text-xs" disabled={!val.trim()}>
        Add
      </Button>
      <Button size="sm" type="button" variant="ghost" className="h-7 px-2 text-xs" onClick={() => { setOpen(false); setVal(""); }}>
        Cancel
      </Button>
    </form>
  );
}

function ScopeItem({
  scope,
  label,
  count,
  active,
  unsaved,
  onSelect,
}: {
  scope: string;
  label: string;
  count: number;
  active: boolean;
  unsaved?: boolean;
  onSelect: (scope: string) => void;
}) {
  return (
    <button
      type="button"
      onClick={() => onSelect(scope)}
      className={cn(
        "flex w-full items-center gap-2 rounded-[2px] px-2.5 py-1.5 text-left text-[13px] transition-colors",
        active ? "bg-accent-soft font-medium text-accent" : "text-fg hover:bg-raised",
      )}
    >
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {unsaved ? (
        <span className="text-[11px] text-warn">new</span>
      ) : count > 0 ? (
        <span className={cn("font-mono text-[11px] tabular", active ? "text-accent" : "text-muted")}>{count}</span>
      ) : null}
    </button>
  );
}

export function LayersEditor() {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");
  const installs = useInstalls();
  const models = useModels();
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);

  const [installId, setInstallId] = useState("");
  const effectiveInstall = installId && runners.some((r) => r.id === installId) ? installId : (runners[0]?.id ?? "");

  const layersQuery = useQuery({
    queryKey: ["param-layers", "list"],
    queryFn: () => api.get<{ layers: Layer[] }>("/param-layers/list"),
  });

  const [pendingScopes, setPendingScopes] = useState<string[]>([]);
  const [selectedScope, setSelectedScope] = useState<string>("");

  const storedLayers = useMemo(() => layersQuery.data?.layers ?? [], [layersQuery.data]);
  const storedMap = useMemo(() => new Map(storedLayers.map((l) => [l.scope, l.params])), [storedLayers]);

  // Ensure a valid scope is selected once runners / layers load.
  useEffect(() => {
    if (!effectiveInstall) return;
    if (!selectedScope) {
      setSelectedScope(`install:${effectiveInstall}`);
      return;
    }
    // If switching engine while viewing another engine's scope, switch to the new engine's default.
    if (selectedScope.startsWith("install:") && selectedScope !== `install:${effectiveInstall}`) {
      setSelectedScope(`install:${effectiveInstall}`);
    } else if (selectedScope.startsWith("family:") && !selectedScope.startsWith(`family:${effectiveInstall}/`)) {
      setSelectedScope(`install:${effectiveInstall}`);
    } else if (selectedScope.startsWith("tag:") && !selectedScope.startsWith(`tag:${effectiveInstall}/`)) {
      setSelectedScope(`install:${effectiveInstall}`);
    }
  }, [effectiveInstall, selectedScope]);

  const familyPrefix = `family:${effectiveInstall}/`;
  const tagPrefix = `tag:${effectiveInstall}/`;

  const familyScopes = useMemo(() => {
    if (!effectiveInstall) return [];
    const set = new Set<string>();
    for (const l of storedLayers) if (l.scope.startsWith(familyPrefix)) set.add(l.scope);
    for (const s of pendingScopes) if (s.startsWith(familyPrefix)) set.add(s);
    return [...set].sort();
  }, [effectiveInstall, familyPrefix, storedLayers, pendingScopes]);

  const tagScopes = useMemo(() => {
    if (!effectiveInstall) return [];
    const set = new Set<string>();
    for (const l of storedLayers) if (l.scope.startsWith(tagPrefix)) set.add(l.scope);
    for (const s of pendingScopes) if (s.startsWith(tagPrefix)) set.add(s);
    return [...set].sort();
  }, [effectiveInstall, tagPrefix, storedLayers, pendingScopes]);

  const profileScopes = useMemo(() => {
    const set = new Set<string>();
    for (const l of storedLayers) if (l.scope.startsWith("profile:")) set.add(l.scope);
    for (const s of pendingScopes) if (s.startsWith("profile:")) set.add(s);
    return [...set].sort();
  }, [storedLayers, pendingScopes]);

  // Suggestions for families/tags already used on models of this engine without a layer yet.
  const suggestedFamilies = useMemo(() => {
    const used = new Set<string>();
    for (const m of models.data ?? []) {
      if (m.install_id === effectiveInstall && m.family) used.add(m.family);
    }
    for (const sc of familyScopes) used.delete(sc.slice(familyPrefix.length));
    return [...used].sort();
  }, [models.data, effectiveInstall, familyScopes, familyPrefix]);

  const suggestedTags = useMemo(() => {
    const used = new Set<string>();
    for (const m of models.data ?? []) {
      if (m.install_id === effectiveInstall) {
        for (const t of m.tags) if (t) used.add(t);
      }
    }
    for (const sc of tagScopes) used.delete(sc.slice(tagPrefix.length));
    return [...used].sort();
  }, [models.data, effectiveInstall, tagScopes, tagPrefix]);

  const activeScope = selectedScope || (effectiveInstall ? `install:${effectiveInstall}` : "");

  // Fetch the active scope directly too (returns { scope, params }).
  const activeLayerQuery = useQuery({
    queryKey: ["param-layers", "one", activeScope],
    enabled: !!activeScope,
    queryFn: () => api.get<{ scope: string; params: Params }>("/param-layers", { scope: activeScope }),
  });

  const catalogInstall = useMemo(() => {
    if (activeScope.startsWith("install:")) return activeScope.slice("install:".length);
    if (activeScope.startsWith("family:")) return activeScope.slice("family:".length).split("/")[0];
    if (activeScope.startsWith("tag:")) return activeScope.slice("tag:".length).split("/")[0];
    return effectiveInstall;
  }, [activeScope, effectiveInstall]);

  const catalogQuery = useQuery({
    queryKey: ["models", "catalog", catalogInstall],
    enabled: !!catalogInstall,
    queryFn: () => api.get<ParamCatalog>(`/installs/${seg(catalogInstall)}/params`),
    staleTime: 60_000,
  });

  const savedParams: Params = useMemo(
    () => activeLayerQuery.data?.params ?? storedMap.get(activeScope) ?? {},
    [activeLayerQuery.data, storedMap, activeScope],
  );

  const [draft, setDraft] = useState<Params>({});
  const [mode, setMode] = useState<EditorMode>("form");
  const [rawText, setRawText] = useState("");
  const [search, setSearch] = useState("");
  const [onlySet, setOnlySet] = useState(false);
  const [newKey, setNewKey] = useState("");
  const [newVal, setNewVal] = useState("");
  const [copied, setCopied] = useState(false);

  // Reset draft whenever active scope or saved params change.
  const savedKey = JSON.stringify(savedParams);
  useEffect(() => {
    setDraft(savedParams);
    setRawText(serializeIniParams(savedParams));
    setNewKey("");
    setNewVal("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeScope, savedKey]);

  const invalidateAll = () => {
    qc.invalidateQueries({ queryKey: ["models"] });
    qc.invalidateQueries({ queryKey: ["param-layers"] });
    qc.invalidateQueries({ queryKey: ["profiles"] });
  };

  const saveMutation = useMutation({
    mutationFn: () => api.put("/param-layers", { params: draft }, { scope: activeScope }),
    onSuccess: () => {
      setPendingScopes((ps) => ps.filter((s) => s !== activeScope));
      invalidateAll();
      toast.success(
        Object.keys(draft).length === 0 ? `Cleared ${scopeMeta(activeScope).title}` : `Saved ${scopeMeta(activeScope).title}`,
        { description: "Applies the next time affected models load." },
      );
    },
    onError: (e) => toast.error("Couldn't save layer", { description: errorMessage(e) }),
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.del(`/param-layers?scope=${encodeURIComponent(activeScope)}`),
    onSuccess: () => {
      setPendingScopes((ps) => ps.filter((s) => s !== activeScope));
      invalidateAll();
      toast.success(`Deleted ${scopeMeta(activeScope).title}`);
      if (!activeScope.startsWith("install:") && effectiveInstall) {
        setSelectedScope(`install:${effectiveInstall}`);
      }
    },
    onError: (e) => toast.error("Couldn't delete layer", { description: errorMessage(e) }),
  });

  const catalogParams = catalogQuery.data?.params ?? [];
  const knownKeys = useMemo(() => {
    const s = new Set<string>();
    for (const p of catalogParams) s.add(p.key);
    return s;
  }, [catalogParams]);

  const customKeys = useMemo(
    () => Object.keys(draft).filter((k) => !knownKeys.has(k)).sort((a, b) => a.localeCompare(b)),
    [draft, knownKeys],
  );

  const errors = catalogParams.filter((p) => draft[p.key] != null && validateParam(p, draft[p.key]));
  const dirty = useMemo(() => {
    const keys = new Set([...Object.keys(draft), ...Object.keys(savedParams)]);
    return [...keys].some((k) => draft[k] !== savedParams[k]);
  }, [draft, savedParams]);

  const setParam = (key: string, val: string) => {
    setDraft((d) => {
      const next = { ...d };
      const p = catalogParams.find((x) => x.key === key);
      if (val === "" && p && p.type !== "bool") delete next[key];
      else next[key] = val;
      return next;
    });
  };

  const removeParam = (key: string) => {
    setDraft((d) => {
      const next = { ...d };
      delete next[key];
      return next;
    });
  };

  const addKeyValue = () => {
    const k = newKey.trim();
    if (!k || /[\s=[\]#;\r\n]/.test(k)) {
      toast.error("Invalid parameter key", { description: "Keys cannot contain spaces, '=', '#', ';', or brackets." });
      return;
    }
    setDraft((d) => ({ ...d, [k]: newVal }));
    setNewKey("");
    setNewVal("");
  };

  const switchMode = (next: EditorMode) => {
    if (next === mode) return;
    if (next === "raw") {
      setRawText(serializeIniParams(draft));
    } else {
      setDraft(parseIniLines(rawText));
    }
    setMode(next);
  };

  const editRaw = (text: string) => {
    setRawText(text);
    setDraft(parseIniLines(text));
  };

  const addScope = (scope: string) => {
    setPendingScopes((ps) => (ps.includes(scope) || storedMap.has(scope) ? ps : [...ps, scope]));
    setSelectedScope(scope);
  };

  const needle = search.trim().toLowerCase();
  const filteredCatalog = useMemo(
    () =>
      catalogParams.filter((p: Param) => {
        if (onlySet && draft[p.key] == null) return false;
        if (needle) return [p.key, p.label, p.help ?? "", ...(p.aliases ?? [])].some((s) => s.toLowerCase().includes(needle));
        return true;
      }),
    [catalogParams, onlySet, draft, needle],
  );

  const meta = activeScope ? scopeMeta(activeScope) : null;
  const isStored = storedMap.has(activeScope);
  const setCount = Object.keys(draft).length;

  const copyRaw = async () => {
    try {
      await navigator.clipboard.writeText(mode === "raw" ? rawText : serializeIniParams(draft));
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Couldn't copy to clipboard");
    }
  };

  if (installs.isLoading || layersQuery.isLoading) {
    return (
      <div className="grid gap-4 md:grid-cols-[17rem_minmax(0,1fr)]">
        <Skeleton className="h-80" />
        <Skeleton className="h-96" />
      </div>
    );
  }

  if (runners.length === 0 && profileScopes.length === 0) {
    return (
      <Empty icon={<LayersIcon />} title="No runner engines installed">
        Install an engine first to configure engine, family, or tag parameter layers, or add a profile below.
      </Empty>
    );
  }

  return (
    <div className="grid gap-4 md:grid-cols-[17rem_minmax(0,1fr)]">
      {/* Left column: engine selector + scope list */}
      <Card variant="panel" className="h-fit overflow-hidden">
        {runners.length > 0 ? (
          <div className="border-b border-line p-3">
            <label htmlFor="layers-engine" className="mb-1.5 block text-xs font-medium text-muted">
              Engine
            </label>
            <Select
              id="layers-engine"
              aria-label="Engine"
              value={effectiveInstall}
              onChange={(v) => setInstallId(v)}
              options={runners.map((r) => ({ value: r.id, label: r.name }))}
            />
          </div>
        ) : null}

        <div className="divide-y divide-line">
          {effectiveInstall ? (
            <div className="p-1.5">
              <div className="px-2 py-1 text-[11px] font-semibold tracking-wider text-faint uppercase">Engine default [*]</div>
              <ScopeItem
                scope={`install:${effectiveInstall}`}
                label={`${runners.find((r) => r.id === effectiveInstall)?.name ?? effectiveInstall} [*]` }
                count={Object.keys(storedMap.get(`install:${effectiveInstall}`) ?? {}).length}
                active={activeScope === `install:${effectiveInstall}`}
                onSelect={setSelectedScope}
              />
            </div>
          ) : null}

          {effectiveInstall ? (
            <div className="p-1.5">
              <div className="px-2 py-1 text-[11px] font-semibold tracking-wider text-faint uppercase">Families [family.*]</div>
              {familyScopes.length === 0 ? (
                <p className="px-2.5 py-1 text-xs text-faint">None yet</p>
              ) : (
                familyScopes.map((sc) => (
                  <ScopeItem
                    key={sc}
                    scope={sc}
                    label={sc.slice(familyPrefix.length)}
                    count={Object.keys(storedMap.get(sc) ?? {}).length}
                    unsaved={!storedMap.has(sc)}
                    active={activeScope === sc}
                    onSelect={setSelectedScope}
                  />
                ))
              )}
              {canEdit ? (
                <AddScopeInline
                  label="Add family"
                  placeholder="e.g. qwen"
                  suggestions={suggestedFamilies}
                  onAdd={(name) => addScope(`${familyPrefix}${name}`)}
                />
              ) : null}
            </div>
          ) : null}

          {effectiveInstall ? (
            <div className="p-1.5">
              <div className="px-2 py-1 text-[11px] font-semibold tracking-wider text-faint uppercase">Tags [tag.*]</div>
              {tagScopes.length === 0 ? (
                <p className="px-2.5 py-1 text-xs text-faint">None yet</p>
              ) : (
                tagScopes.map((sc) => (
                  <ScopeItem
                    key={sc}
                    scope={sc}
                    label={sc.slice(tagPrefix.length)}
                    count={Object.keys(storedMap.get(sc) ?? {}).length}
                    unsaved={!storedMap.has(sc)}
                    active={activeScope === sc}
                    onSelect={setSelectedScope}
                  />
                ))
              )}
              {canEdit ? (
                <AddScopeInline
                  label="Add tag"
                  placeholder="e.g. coding"
                  suggestions={suggestedTags}
                  onAdd={(name) => addScope(`${tagPrefix}${name}`)}
                />
              ) : null}
            </div>
          ) : null}

          <div className="p-1.5">
            <div className="px-2 py-1 text-[11px] font-semibold tracking-wider text-faint uppercase">Profiles</div>
            {profileScopes.length === 0 ? (
              <p className="px-2.5 py-1 text-xs text-faint">None yet</p>
            ) : (
              profileScopes.map((sc) => (
                <ScopeItem
                  key={sc}
                  scope={sc}
                  label={sc.slice("profile:".length)}
                  count={Object.keys(storedMap.get(sc) ?? {}).length}
                  unsaved={!storedMap.has(sc)}
                  active={activeScope === sc}
                  onSelect={setSelectedScope}
                />
              ))
            )}
            {canEdit ? (
              <AddScopeInline
                label="Add profile"
                placeholder="e.g. fast"
                suggestions={[]}
                onAdd={(name) => addScope(`profile:${name}`)}
              />
            ) : null}
          </div>
        </div>
      </Card>

      {/* Right column: editor for selected scope */}
      <div className="min-w-0 space-y-4">
        {!activeScope || !meta ? (
          <Empty icon={<LayersIcon />} title="Select a layer">
            Choose an engine default, family, tag, or profile on the left to edit its parameters.
          </Empty>
        ) : (
          <Card variant="panel" className="overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line bg-raised/45 px-4 py-3">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="truncate text-[15px] font-semibold tracking-[-0.01em]">{meta.title}</h2>
                  <Badge className="font-mono">{meta.iniTag}</Badge>
                  <Badge tone={setCount > 0 ? "accent" : "neutral"}>
                    {setCount} {setCount === 1 ? "param" : "params"}
                  </Badge>
                  {dirty ? <Badge tone="warn">unsaved</Badge> : null}
                </div>
                <p className="mt-0.5 text-xs text-muted">
                  Scope: <code className="text-fg">{activeScope}</code>
                  {meta.kind === "install" ? " — inherited by every model on this engine." : null}
                  {meta.kind === "family" ? " — overrides engine defaults for models in this family." : null}
                  {meta.kind === "tag" ? " — applied to models carrying this tag (in tag order)." : null}
                  {meta.kind === "profile" ? " — applied on top of models when this profile is active." : null}
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <SegmentedControl label="Layer editor mode" value={mode} onChange={switchMode} options={EDITOR_MODES} />
                {canEdit && (isStored || pendingScopes.includes(activeScope)) ? (
                  isStored ? (
                    <Confirm
                      danger
                      title={`Delete ${meta.title}?`}
                      description={`Removes all parameters stored on ${activeScope}. Models will fall back to lower-priority layers.`}
                      confirmLabel="Delete layer"
                      onConfirm={() => deleteMutation.mutateAsync()}
                      trigger={
                        <Button size="sm" variant="outline" aria-label="Delete layer">
                          <Trash2 /> Delete
                        </Button>
                      }
                    />
                  ) : (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        setPendingScopes((ps) => ps.filter((s) => s !== activeScope));
                        if (effectiveInstall) setSelectedScope(`install:${effectiveInstall}`);
                      }}
                    >
                      Remove draft
                    </Button>
                  )
                ) : null}
              </div>
            </div>

            {activeLayerQuery.isLoading && !storedMap.has(activeScope) ? (
              <div className="p-4">
                <Skeleton className="h-48" />
              </div>
            ) : mode === "raw" ? (
              <div className="space-y-3 p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <p className="text-xs text-muted">
                    Edit <code className="text-fg">key = value</code> lines directly. Empty input clears all parameters on this layer.
                  </p>
                  <Button size="sm" variant="outline" onClick={copyRaw}>
                    {copied ? <Check className="text-ok" /> : <Copy />}
                    {copied ? "Copied" : "Copy"}
                  </Button>
                </div>
                <Textarea
                  aria-label="Raw layer parameters"
                  value={rawText}
                  onChange={(e) => editRaw(e.target.value)}
                  disabled={!canEdit}
                  rows={12}
                  spellCheck={false}
                  className="font-mono text-[12.5px] leading-relaxed"
                  placeholder={"ctx-size = 16384\nflash-attn = on"}
                />
              </div>
            ) : (
              <div>
                {/* Form toolbar + Add key=value */}
                <div className="flex flex-wrap items-center gap-2.5 border-b border-line px-4 py-3">
                  <div className="relative w-full max-w-xs">
                    <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
                    <Input
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                      placeholder="Search engine parameters…"
                      aria-label="Search layer parameters"
                      className="pl-8"
                    />
                  </div>
                  <button
                    type="button"
                    aria-pressed={onlySet}
                    onClick={() => setOnlySet((v) => !v)}
                    className={cn(
                      "inline-flex h-9 items-center gap-1.5 rounded-[3px] border px-2.5 text-[13px] font-medium transition-colors",
                      onlySet ? "border-accent/40 bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
                    )}
                  >
                    Only set
                    <span className="font-mono text-[11px] tabular">{setCount}</span>
                  </button>
                </div>

                {canEdit ? (
                  <div className="flex flex-wrap items-center gap-2 border-b border-line bg-raised/25 px-4 py-2.5">
                    <span className="text-xs font-medium text-muted">Add parameter</span>
                    <Input
                      aria-label="New parameter key"
                      value={newKey}
                      onChange={(e) => setNewKey(e.target.value)}
                      placeholder="key (e.g. ctx-size)"
                      list="layer-catalog-keys"
                      className="h-8 w-48 font-mono text-xs"
                    />
                    <datalist id="layer-catalog-keys">
                      {catalogParams.map((p) => (
                        <option key={p.key} value={p.key} />
                      ))}
                    </datalist>
                    <Input
                      aria-label="New parameter value"
                      value={newVal}
                      onChange={(e) => setNewVal(e.target.value)}
                      placeholder="value"
                      className="h-8 min-w-32 flex-1 font-mono text-xs"
                      onKeyDown={(e) => {
                        if (e.key === "Enter") {
                          e.preventDefault();
                          addKeyValue();
                        }
                      }}
                    />
                    <Button size="sm" variant="outline" disabled={!newKey.trim()} onClick={addKeyValue}>
                      <Plus /> Add
                    </Button>
                  </div>
                ) : null}

                {/* Custom / non-catalog keys currently on this layer */}
                {customKeys.length > 0 ? (
                  <div className="border-b border-line">
                    <div className="bg-raised/35 px-4 py-1.5 text-xs font-semibold text-muted">Custom keys</div>
                    {customKeys.map((k) => (
                      <div key={k} className="grid gap-x-6 gap-y-2 border-t border-line px-4 py-2.5 md:grid-cols-[minmax(0,1fr)_minmax(0,19rem)]">
                        <div className="flex items-center gap-2">
                          <code className="text-[12.5px] font-medium text-fg">{k}</code>
                          <Badge>custom</Badge>
                        </div>
                        <div className="flex items-center gap-1.5">
                          <Input
                            aria-label={`Value for ${k}`}
                            value={draft[k]}
                            disabled={!canEdit}
                            onChange={(e) => setDraft((d) => ({ ...d, [k]: e.target.value }))}
                            className="h-8 font-mono text-xs"
                          />
                          {canEdit ? (
                            <Button size="icon-sm" variant="ghost" aria-label={`Remove ${k}`} onClick={() => removeParam(k)}>
                              <Trash2 />
                            </Button>
                          ) : null}
                        </div>
                      </div>
                    ))}
                  </div>
                ) : null}

                {/* Known ParamCatalog fields */}
                {catalogQuery.isLoading ? (
                  <div className="p-4">
                    <Skeleton className="h-32" />
                  </div>
                ) : filteredCatalog.length === 0 ? (
                  <p className="p-6 text-center text-[13px] text-muted">
                    {catalogParams.length === 0
                      ? "No catalog parameters for this engine. Use Add parameter above or switch to Raw key = value."
                      : onlySet
                        ? "No catalog parameters set on this layer yet."
                        : "No parameters match your search."}
                  </p>
                ) : (
                  <div className="max-h-[34rem] overflow-y-auto">
                    {filteredCatalog.map((p) => {
                      const own = draft[p.key];
                      const err = own != null ? validateParam(p, own) : null;
                      const isSet = own != null;
                      return (
                        <div
                          key={p.key}
                          className="grid gap-x-6 gap-y-2 border-t border-line px-4 py-3 first:border-t-0 md:grid-cols-[minmax(0,1fr)_minmax(0,19rem)]"
                        >
                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-medium">{p.label}</span>
                              <code className="truncate text-[11px] text-faint">{p.key}</code>
                              {isSet ? <Badge tone="accent">set</Badge> : null}
                              {own !== savedParams[p.key] ? <Badge tone="warn">unsaved</Badge> : null}
                            </div>
                            {p.help ? <p className="mt-0.5 line-clamp-2 text-xs leading-relaxed text-muted">{p.help}</p> : null}
                          </div>
                          <div className="min-w-0 space-y-1">
                            <div className="flex items-start gap-1.5">
                              <div className="min-w-0 flex-1">
                                <ParamControl
                                  p={p}
                                  value={own ?? ""}
                                  onChange={(v) => setParam(p.key, v)}
                                  disabled={!canEdit}
                                  invalid={!!err}
                                  idPrefix="layer-paths"
                                />
                              </div>
                              {isSet && canEdit ? (
                                <Button size="icon" variant="ghost" aria-label={`Clear ${p.label}`} onClick={() => removeParam(p.key)}>
                                  <RotateCcw />
                                </Button>
                              ) : null}
                            </div>
                            {err ? <p className="text-xs text-bad">{err}</p> : null}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}

            {canEdit ? (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line bg-raised/35 px-4 py-2.5">
                <span className="text-xs text-muted">
                  {errors.length > 0 ? (
                    <span className="text-bad">Fix {errors.length} invalid value{errors.length === 1 ? "" : "s"} to save.</span>
                  ) : dirty ? (
                    "Unsaved changes"
                  ) : isStored ? (
                    "Saved"
                  ) : (
                    "Not saved yet"
                  )}
                </span>
                <div className="flex items-center gap-2">
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={!dirty || saveMutation.isPending}
                    onClick={() => {
                      setDraft(savedParams);
                      setRawText(serializeIniParams(savedParams));
                    }}
                  >
                    Discard
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    loading={saveMutation.isPending}
                    disabled={(!dirty && isStored) || errors.length > 0 || (Object.keys(draft).length === 0 && !isStored)}
                    onClick={() => saveMutation.mutate()}
                  >
                    Save layer
                  </Button>
                </div>
              </div>
            ) : null}
          </Card>
        )}
      </div>
    </div>
  );
}
