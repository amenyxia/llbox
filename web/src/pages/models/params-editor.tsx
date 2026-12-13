import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, ChevronRight, CircleHelp, Copy, RotateCcw, Search, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { usePref } from "@/lib/prefs";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import type { Effective, Model, Param, ParamCatalog } from "@/lib/types";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Input, Textarea } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";

export type Params = Record<string, string>;

const NONE = "__none";
const truthy = (v: string) => ["true", "1", "on", "yes"].includes(v.trim().toLowerCase());

export function serializeIniParams(params: Params): string {
  return Object.keys(params)
    .sort((a, b) => a.localeCompare(b))
    .map((k) => `${k} = ${params[k]}`)
    .join("\n");
}

export function parseIniLines(text: string): Params {
  const out: Params = {};
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#") || line.startsWith(";") || line.startsWith("[")) continue;
    const eq = line.indexOf("=");
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    if (!key || /[\s[\]#;]/.test(key)) continue;
    out[key] = line.slice(eq + 1).trim();
  }
  return out;
}

function sourceLabel(s: string): string {
  if (s === "install") return "from the engine's shared settings";
  if (s === "model") return "set on this model";
  if (s === "request") return "from the request";
  if (s.startsWith("tag:")) return `from tag "${s.slice(4)}"`;
  if (s.startsWith("profile:")) return `from profile “${s.slice(8)}”`;
  return s;
}
const shortSource = (s: string) =>
  s.startsWith("profile:") ? `profile ${s.slice(8)}` : s.startsWith("tag:") ? `tag "${s.slice(4)}"` : s;

/** A value using a macro (${{ … }}) is checked when the model loads. */
const isMacro = (v: string) => v.includes("${{");

export function validateParam(p: Param, v: string): string | null {
  if (v === "" || isMacro(v)) return null;
  if (p.type === "int" || p.type === "float") {
    const n = Number(v);
    if (!Number.isFinite(n)) return "Enter a number.";
    if (p.type === "int" && !Number.isInteger(n)) return "Enter a whole number.";
    if (p.min != null && n < p.min) return `Must be at least ${p.min}.`;
    if (p.max != null && n > p.max) return `Must be at most ${p.max}.`;
  }
  return null;
}

export function ParamControl({
  p,
  value,
  onChange,
  disabled,
  invalid,
  idPrefix = "paths",
}: {
  p: Param;
  value: string;
  onChange: (v: string) => void;
  disabled: boolean;
  invalid: boolean;
  idPrefix?: string;
}) {
  const macros = useFeature("macros");
  if (p.type === "bool") {
    return (
      <div className="flex h-9 items-center gap-2">
        <Switch checked={truthy(value)} onChange={(c) => onChange(c ? "true" : "false")} disabled={disabled} label={p.label} />
        <span className="text-[13px] text-muted">{truthy(value) ? "On" : "Off"}</span>
      </div>
    );
  }
  if (p.type === "choice") {
    const opts = (p.options ?? []).map((o) => ({ value: o.value, label: o.label || o.value }));
    if (value && !opts.some((o) => o.value === value)) opts.push({ value, label: value });
    return <Select aria-label={p.label} value={value} onChange={onChange} options={opts} disabled={disabled} />;
  }
  const numeric = p.type === "int" || p.type === "float";
  const listId = p.type === "path" ? `${idPrefix}-${p.key}` : undefined;
  return (
    <div className="flex items-center gap-2">
      <Input
        aria-label={p.label}
        aria-invalid={invalid}
        // Text, not number, when macros are on: values may be macros like ${{ … }}.
        type={numeric && !macros && !isMacro(value) ? "number" : "text"}
        placeholder={macros && numeric ? "a number, or a macro like ${{ … }}" : undefined}
        list={listId}
        inputMode={p.type === "int" ? "numeric" : numeric ? "decimal" : undefined}
        min={p.min}
        max={p.max}
        step={p.step ?? (p.type === "float" ? "any" : 1)}
        value={value}
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
        className={cn(invalid && "border-bad", (p.type === "path" || isMacro(value)) && "font-mono text-[12px]")}
      />
      {listId && !disabled ? <PathSuggestions id={listId} value={value} /> : null}
      {p.unit ? <span className="shrink-0 text-xs text-muted">{p.unit}</span> : null}
    </div>
  );
}

/**
 * Suggestions for a path setting: the entries of the models-folder subfolder
 * being typed ("loras/st" lists "loras/"). Relative paths live in the
 * models folder, so that's all that's offered.
 */
function PathSuggestions({ id, value }: { id: string; value: string }) {
  const can = useCan("files.read");
  const dir = value.startsWith("/") || isMacro(value) ? null : value.includes("/") ? value.slice(0, value.lastIndexOf("/")) : "";
  const q = useQuery({
    queryKey: ["files", "list", dir],
    enabled: can && dir != null,
    queryFn: () => api.get<{ entries: { name: string; path: string; dir: boolean }[] }>("/files", { path: dir ?? "" }),
    staleTime: 15_000,
    retry: false,
  });
  return (
    <datalist id={id}>
      {(q.data?.entries ?? []).map((e) => (
        <option key={e.path} value={e.dir ? e.path + "/" : e.path} />
      ))}
    </datalist>
  );
}

function Row({
  p, own, saved, eff, onChange, onReset, canEdit,
}: {
  p: Param;
  own: string | undefined;
  saved: string | undefined;
  eff: Effective | undefined;
  onChange: (v: string) => void;
  onReset: () => void;
  canEdit: boolean;
}) {
  const def = p.default == null || p.default === "" ? "" : String(p.default);
  const value = own ?? eff?.value ?? def;
  const err = own != null ? validateParam(p, own) : null;
  const changed = own !== saved;
  return (
    <div className="grid gap-x-6 gap-y-2 border-t border-line px-4 py-3 first:border-t-0 md:grid-cols-[minmax(0,1fr)_minmax(0,19rem)]">
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="font-medium">{p.label}</span>
          {p.help ? (
            <Tooltip content={p.help}>
              <button type="button" aria-label={`About ${p.label}`} className="text-faint hover:text-fg">
                <CircleHelp className="size-3.5" />
              </button>
            </Tooltip>
          ) : null}
          <code className="truncate text-[11px] text-faint">{p.key}</code>
          {p.discovered ? (
            <Tooltip content="Found in this engine's own help text, so llbox hasn't described it. It's passed on exactly as the engine spells it.">
              <Badge>from the engine</Badge>
            </Tooltip>
          ) : null}
        </div>
        {p.help ? <p className="mt-0.5 line-clamp-2 text-xs leading-relaxed text-muted">{p.help}</p> : null}
        <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs">
          {own != null ? (
            <Tooltip content={eff?.overridden?.length ? `Overrides: ${eff.overridden.map(shortSource).join(", ")}` : "This model has its own value."}>
              <Badge tone="accent">this model</Badge>
            </Tooltip>
          ) : eff ? (
            <Badge>{sourceLabel(eff.source)}</Badge>
          ) : (
            <span className="text-faint">default{def ? `: ${def}` : ""}</span>
          )}
          {own != null && eff?.overridden?.length ? <span className="text-faint">overrides {eff.overridden.map(shortSource).join(" → ")}</span> : null}
          {changed ? <Badge tone="warn">unsaved</Badge> : null}
        </div>
      </div>
      <div className="min-w-0 space-y-1">
        <div className="flex items-start gap-1.5">
          <div className="min-w-0 flex-1">
            <ParamControl p={p} value={value} onChange={onChange} disabled={!canEdit} invalid={!!err} />
          </div>
          {own != null && canEdit ? (
            <Tooltip content="Remove this model's value and go back to the inherited one">
              <Button size="icon" variant="ghost" aria-label={`Reset ${p.label}`} onClick={onReset}>
                <RotateCcw />
              </Button>
            </Tooltip>
          ) : null}
        </div>
        {err ? <p className="text-xs text-bad">{err}</p> : null}
      </div>
    </div>
  );
}

function ProfilePicker({ installId }: { installId: string }) {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");
  const rawOn = useFeature("raw_flags");
  const profiles = useQuery({ queryKey: ["models", "profiles"], queryFn: async () => (await api.get<{ profiles: string[] }>("/profiles")).profiles });
  const active = useQuery({ queryKey: ["models", "profile", installId], queryFn: async () => (await api.get<{ profile: string }>(`/installs/${seg(installId)}/profile`)).profile });
  const set = useMutation({
    mutationFn: (profile: string) => api.put(`/installs/${seg(installId)}/profile`, { profile }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["models"] });
      toast.success("Profile changed. It applies the next time a model loads.");
    },
    onError: (e) => toast.error("Couldn't change the profile", { description: errorMessage(e) }),
  });
  const list = profiles.data ?? [];
  if (!rawOn && list.length === 0) return null;
  return (
    <div className="flex items-center gap-2">
      <span className="text-xs text-muted">
        <Tooltip content="A profile is a named set of settings (for example “fast” or “quality”) applied on top of every model of this engine.">
          <span className="cursor-help underline decoration-dotted underline-offset-2">Profile</span>
        </Tooltip>
      </span>
      <div className="w-44">
        <Select
          aria-label="Profile"
          value={active.data || NONE}
          onChange={(v) => set.mutate(v === NONE ? "" : v)}
          disabled={!canEdit || set.isPending || list.length === 0}
          options={[{ value: NONE, label: "None" }, ...list.map((p) => ({ value: p, label: p }))]}
        />
      </div>
      {list.length === 0 ? <span className="hidden text-xs text-faint sm:inline">none defined</span> : null}
    </div>
  );
}

type EditorMode = "form" | "ini";
const EDITOR_MODES: readonly { value: EditorMode; label: string }[] = [
  { value: "form", label: "Form" },
  { value: "ini", label: ".ini" },
];
const DETAIL_MODES: readonly { value: "basic" | "advanced"; label: string }[] = [
  { value: "basic", label: "Basic" },
  { value: "advanced", label: "Advanced" },
];

export function ParamsEditor({ model, reload }: { model: Model; reload?: { loaded: boolean; run: () => void; busy: boolean } }) {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");
  const catalog = useQuery({
    queryKey: ["models", "catalog", model.install_id],
    queryFn: () => api.get<ParamCatalog>(`/installs/${seg(model.install_id)}/params`),
    staleTime: 60_000,
  });
  const effective = useQuery({
    queryKey: ["models", "effective", model.id],
    queryFn: async () => (await api.get<{ params: Effective[] }>(`/models/${seg(model.id)}/effective`)).params,
  });

  const [draft, setDraft] = useState<Params>(model.params);
  const [raw, setRaw] = useState("");
  const [editorMode, setEditorMode] = useState<EditorMode>("form");
  const [iniText, setIniText] = useState(() => serializeIniParams(model.params));
  const [copied, setCopied] = useState(false);
  const [onlySet, setOnlySet] = useState(false);
  const rawDirty = useRef(false);
  const macros = useFeature("macros");
  const rawOn = useFeature("raw_flags");
  const effectiveEditorMode: EditorMode = rawOn ? editorMode : "form";
  const [savedView, setView] = usePref<"basic" | "advanced">("params.view", "basic");
  const view = savedView === "advanced" ? "advanced" : "basic";
  const [search, setSearch] = useState("");
  const [open, setOpen] = useState<Set<string> | null>(null);
  const [needsReload, setNeedsReload] = useState(false);

  const catalogReady = !!catalog.data;

  const known = useMemo(() => {
    const s = new Set<string>();
    for (const p of catalog.data?.params ?? []) {
      s.add(p.key);
      for (const a of p.aliases ?? []) s.add(a);
    }
    return s;
  }, [catalog.data]);

  const rawOf = (d: Params) =>
    Object.entries(d)
      .filter(([k]) => !known.has(k))
      .map(([k, v]) => `${k}=${v}`)
      .join("\n");

  useEffect(() => {
    rawDirty.current = false;
    setDraft(model.params);
    setRaw(catalogReady ? rawOf(model.params) : "");
    setIniText(serializeIniParams(model.params));
    // Only reset draft when switching models or when the saved model actually updates on disk,
    // NOT when `known` gets a new Set reference on background catalog refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [model.id, model.updated_at]);

  // Re-sync `raw` once the catalog arrives if the user hasn't edited `raw` yet,
  // so known params are filtered out instead of duplicated into "Other settings".
  useEffect(() => {
    if (catalogReady && !rawDirty.current) {
      setRaw(rawOf(model.params));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [catalogReady, catalog.data]);

  const effMap = useMemo(() => new Map((effective.data ?? []).map((e) => [e.key, e])), [effective.data]);
  const all = catalog.data?.params ?? [];
  const errors = all.filter((p) => draft[p.key] != null && validateParam(p, draft[p.key]));
  const changedKeys = useMemo(() => {
    const keys = new Set([...Object.keys(draft), ...Object.keys(model.params)]);
    return [...keys].filter((k) => draft[k] !== model.params[k]);
  }, [draft, model.params]);
  const dirty = changedKeys.length > 0;

  const save = useMutation({
    mutationFn: () => api.patch<Model>(`/models/${seg(model.id)}`, { params: draft }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["models"] });
      if (reload?.loaded) setNeedsReload(true);
      toast.success("Settings saved", { description: "They apply the next time the model loads." });
    },
    onError: (e) => toast.error("Couldn't save the settings", { description: errorMessage(e) }),
  });

  const set = (key: string, v: string) =>
    setDraft((d) => {
      const n = { ...d };
      const p = all.find((x) => x.key === key);
      if (v === "" && p && p.type !== "bool") delete n[key];
      else n[key] = v;
      return n;
    });
  const reset = (key: string) =>
    setDraft((d) => {
      const n = { ...d };
      delete n[key];
      return n;
    });
  const editRaw = (text: string) => {
    rawDirty.current = true;
    setRaw(text);
    setDraft((d) => {
      const n: Params = {};
      for (const [k, v] of Object.entries(d)) if (known.has(k)) n[k] = v;
      for (const line of text.split("\n")) {
        const m = /^\s*([^=\s#;[\]]+)\s*=\s*(.*?)\s*$/.exec(line);
        if (m && !known.has(m[1])) n[m[1]] = m[2];
      }
      return n;
    });
  };
  const editIniText = (text: string) => {
    rawDirty.current = true;
    setIniText(text);
    const parsed = parseIniLines(text);
    setDraft(parsed);
    setRaw(catalogReady ? rawOf(parsed) : "");
  };
  const switchEditorMode = (next: EditorMode) => {
    if (next === editorMode) return;
    if (next === "ini") {
      setIniText(serializeIniParams(draft));
    } else {
      setRaw(catalogReady ? rawOf(draft) : "");
    }
    setEditorMode(next);
  };
  const discard = () => {
    rawDirty.current = false;
    setDraft(model.params);
    setRaw(catalogReady ? rawOf(model.params) : "");
    setIniText(serializeIniParams(model.params));
  };

  const copyIni = async () => {
    try {
      await navigator.clipboard.writeText(iniText);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Couldn't copy to clipboard");
    }
  };

  const needle = search.trim().toLowerCase();
  const shown = all.filter((p) => {
    if (onlySet && draft[p.key] == null) return false;
    if (needle) {
      if (!rawOn && !p.basic) return false;
      return [p.key, p.label, p.help ?? "", ...(p.aliases ?? [])].some((s) => s.toLowerCase().includes(needle));
    }
    if (onlySet) return true;
    return (rawOn && view === "advanced") || p.basic;
  });
  const groups = useMemo(() => {
    const m = new Map<string, Param[]>();
    for (const p of shown) m.set(p.group || "Other", [...(m.get(p.group || "Other") ?? []), p]);
    return [...m.entries()];
  }, [shown]); // eslint-disable-line react-hooks/exhaustive-deps

  const row = (p: Param) => (
    <Row key={p.key} p={p} own={draft[p.key]} saved={model.params[p.key]} eff={effMap.get(p.key)} canEdit={canEdit} onChange={(v) => set(p.key, v)} onReset={() => reset(p.key)} />
  );

  if (catalog.isLoading || effective.isLoading) return <Skeleton className="h-64" />;
  if (catalog.isError) return <Card variant="panel" className="p-4 text-[13px] text-bad">Couldn&rsquo;t load this engine&rsquo;s settings: {errorMessage(catalog.error)}</Card>;

  const setTotal = Object.keys(draft).length;

  return (
    <div className="space-y-4">
      <p className="text-[13px] text-muted">
        These settings control how this model runs. Anything you leave alone uses the inherited value shown on each row. Changes apply the next time the model loads.
        {macros ? " A value can be a macro such as ${{ model.dir }}/template.jinja, worked out when the model loads." : ""}
      </p>

      {needsReload && reload?.loaded ? (
        <div className="flex flex-wrap items-center gap-3 rounded-[3px] bg-accent-soft px-3 py-2.5 text-[13px] text-accent">
          <span className="min-w-0 flex-1">Saved. This model is loaded, so the new settings aren&rsquo;t active yet.</span>
          <Button
            size="sm"
            variant="primary"
            loading={reload.busy}
            onClick={() => {
              reload.run();
              setNeedsReload(false);
            }}
          >
            Reload now
          </Button>
        </div>
      ) : null}

      <div className="flex flex-wrap items-center gap-2.5">
        {rawOn ? <SegmentedControl label="Editor mode" value={effectiveEditorMode} onChange={switchEditorMode} options={EDITOR_MODES} /> : null}
        {effectiveEditorMode === "form" ? (
          <>
            {rawOn ? <SegmentedControl label="Settings detail" value={view} onChange={setView} options={DETAIL_MODES} /> : null}
            <div className="relative w-full max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
              <Input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={rawOn ? "Search all settings…" : "Search settings…"}
                aria-label="Search settings"
                className={cn("pl-8", search && "pr-8")}
              />
              {search ? (
                <button
                  type="button"
                  aria-label="Clear filter"
                  onClick={() => setSearch("")}
                  className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted transition-colors hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/30"
                >
                  <X className="size-3.5" />
                </button>
              ) : null}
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
              <span className="font-mono text-[11px] tabular">{setTotal}</span>
            </button>
          </>
        ) : null}
        <div className="ml-auto empty:hidden">
          <ProfilePicker installId={model.install_id} />
        </div>
      </div>

      {effectiveEditorMode === "ini" ? (
        <Card variant="panel" className="overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-raised/45 px-4 py-2.5">
            <div className="flex items-center gap-2">
              <span className="text-[13px] font-semibold">Model parameters (.ini)</span>
              <Badge>{setTotal} {setTotal === 1 ? "key" : "keys"}</Badge>
            </div>
            <Button size="sm" variant="outline" onClick={copyIni}>
              {copied ? <Check className="text-ok" /> : <Copy />}
              {copied ? "Copied" : "Copy"}
            </Button>
          </div>
          <div className="p-4 space-y-2">
            <p className="text-xs text-muted">
              One <code className="text-fg">key = value</code> per line for parameters stored on this model (known or unknown). Lines starting with <code className="text-fg">#</code> or <code className="text-fg">;</code> are ignored.
            </p>
            <Textarea
              aria-label="Model parameters INI"
              value={iniText}
              onChange={(e) => editIniText(e.target.value)}
              disabled={!canEdit}
              rows={12}
              spellCheck={false}
              className="font-mono text-[12.5px] leading-relaxed"
              placeholder={"ctx-size = 8192\ntemp = 0.7"}
            />
          </div>
        </Card>
      ) : (
        <>
          {shown.length === 0 ? (
            <Card variant="panel" className="p-6 text-center text-[13px] text-muted">
              {all.length === 0
                ? "This engine has no editable settings."
                : onlySet
                  ? "No catalog settings are overridden on this model."
                  : "No settings match."}
            </Card>
          ) : (!rawOn || view === "basic") && !needle && !onlySet ? (
            <Card variant="panel" className="overflow-hidden">{shown.map(row)}</Card>
          ) : (
            <div className="space-y-3">
              {groups.map(([g, ps]) => {
                const isOpen = !!needle || onlySet || (open ? open.has(g) : g === groups[0][0]);
                const setCount = ps.filter((p) => draft[p.key] != null).length;
                return (
                  <Card variant="panel" key={g} className="overflow-hidden">
                    <button
                      type="button"
                      aria-expanded={isOpen}
                      className="flex w-full items-center gap-2 px-4 py-2.5 text-left hover:bg-raised/50"
                      onClick={() =>
                        setOpen((o) => {
                          const n = new Set(o ?? [groups[0][0]]);
                          if (n.has(g)) n.delete(g);
                          else n.add(g);
                          return n;
                        })
                      }
                    >
                      {isOpen ? <ChevronDown className="size-4 text-muted" /> : <ChevronRight className="size-4 text-muted" />}
                      <span className="flex-1 text-[13px] font-semibold">{g}</span>
                      {setCount ? <Badge tone="accent">{setCount} set</Badge> : null}
                      <span className="text-xs text-muted">{ps.length}</span>
                    </button>
                    {isOpen ? <div className="border-t border-line">{ps.map(row)}</div> : null}
                  </Card>
                );
              })}
            </div>
          )}

          {rawOn ? <Card>
            <CardHeader title="Other settings" description="Settings the list above doesn't know about, one per line as name=value. For power users." />
            <CardBody>
              <Textarea aria-label="Other settings" value={raw} onChange={(e) => editRaw(e.target.value)} disabled={!canEdit} rows={3} className="font-mono text-[12px]" placeholder="some-flag=value" />
            </CardBody>
          </Card> : null}
        </>
      )}

      {canEdit && (dirty || errors.length > 0 || save.isPending) ? (
        <div className={cn("sticky bottom-3 z-10 flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-surface px-3 py-2.5 shadow-pop")}>
          <span className="min-w-0 flex-1 text-[13px] text-muted">
            {errors.length ? <span className="text-bad">Fix {errors.length} invalid value{errors.length === 1 ? "" : "s"} to save.</span> : `${changedKeys.length} unsaved change${changedKeys.length === 1 ? "" : "s"}`}
          </span>
          <Button variant="ghost" disabled={!dirty || save.isPending} onClick={discard}>
            Discard
          </Button>
          <Button variant="primary" loading={save.isPending} disabled={!dirty || errors.length > 0} onClick={() => save.mutate()}>
            Save settings
          </Button>
        </div>
      ) : null}
    </div>
  );
}
