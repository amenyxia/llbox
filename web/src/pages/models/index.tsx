import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowLeftRight, Boxes, Check, ChevronDown, Download, FileDown, FileUp, FolderOpen, MessageSquare, Plus, Search, Share2, Square, Upload, X } from "lucide-react";
import { apiUrl } from "@/lib/api";
import { usePref } from "@/lib/prefs";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useHardware, useInstalls, useInstances, useModels, useTelemetry } from "@/lib/queries";
import type { Model } from "@/lib/types";
import { cn, formatBytes } from "@/lib/utils";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, Kbd, PageHeader, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { Tooltip } from "@/components/ui/tooltip";
import { PromptTester } from "@/components/prompt-tester";
import { AddModelDialog } from "./add-dialog";
import { LoadButton, StateBadge, runOf } from "./common";
import { ImportDialog } from "./import-dialog";
import { LayersEditor } from "./layers";
import { LibraryCard, SaveExportDialog, useActivateLibraryIni, useActiveLibraryIni, useDeactivateLibraryIni, useLibraryIni } from "./library";
import { PresetModelsEditor } from "./preset-models-editor";
import { RawIniEditor } from "./raw-ini";
import { ImportFlow } from "../shared/import-flow";

type ViewMode = "presets" | "models";
type EditorSubMode = "models" | "layers" | "ini";
type Group = "tag" | "install" | "none";
type QuickFilter = "all" | "loaded" | "vision";
type SortBy = "name" | "vram" | "engine";

const VIEW_OPTIONS = [
  { value: "presets", label: "Presets" },
  { value: "models", label: "Models" },
] as const;

const EDITOR_OPTIONS = [
  { value: "models", label: "Models" },
  { value: "layers", label: "Layers" },
  { value: "ini", label: "Raw .ini" },
] as const;

const GROUP_OPTIONS = [
  { value: "tag", label: "By tag" },
  { value: "install", label: "By engine" },
  { value: "none", label: "Flat" },
] as const;

const SORT_OPTIONS = [
  { value: "name", label: "Sort: Name" },
  { value: "vram", label: "Sort: Measured VRAM" },
  { value: "engine", label: "Sort: Engine" },
];

function readUrlState(): {
  viewMode: ViewMode;
  editorSubMode: EditorSubMode;
  editingPreset: string | null;
} {
  if (typeof window === "undefined") {
    return { viewMode: "presets", editorSubMode: "models", editingPreset: null };
  }
  const params = new URLSearchParams(window.location.search);
  const rawView = params.get("view");
  const rawPreset = params.get("preset");
  const editingPreset = rawPreset && rawPreset.trim() ? rawPreset : null;
  if (rawView === "ini") {
    return { viewMode: "models", editorSubMode: "ini", editingPreset };
  }
  if (rawView === "layers") {
    return { viewMode: "models", editorSubMode: "layers", editingPreset };
  }
  if (rawView === "models") {
    return { viewMode: "models", editorSubMode: "models", editingPreset };
  }
  return { viewMode: "presets", editorSubMode: "models", editingPreset };
}

type MeasuredModel = Model & {
  measured_vram_bytes?: number;
  measured_rss_bytes?: number;
  measured_ctx_size?: string;
};

function formatMeasuredMemory(m: MeasuredModel): string | null {
  const vramBytes = typeof m.measured_vram_bytes === "number" && Number.isFinite(m.measured_vram_bytes) && m.measured_vram_bytes > 0 ? m.measured_vram_bytes : 0;
  const rssBytes = typeof m.measured_rss_bytes === "number" && Number.isFinite(m.measured_rss_bytes) && m.measured_rss_bytes > 0 ? m.measured_rss_bytes : 0;
  if (vramBytes <= 0 && rssBytes <= 0) return null;
  const parts: string[] = [];
  if (vramBytes > 0) parts.push(`${formatBytes(vramBytes)} VRAM`);
  if (rssBytes > 0) parts.push(`${formatBytes(rssBytes)} RAM`);
  return parts.join(" · ");
}

function ModelRow({
  m,
  showInstall,
  totalGpuVram,
  onTest,
}: {
  m: Model;
  showInstall: boolean;
  totalGpuVram: number | null;
  onTest: (m: Model) => void;
}) {
  const canRead = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const { data: instances } = useInstances(canRead);
  const { data: installs } = useInstalls(canInstalls);
  const canLoad = useCan("models.load");
  const run = runOf(instances, m.id);
  const noEngine = !!installs && !installs.some((i) => i.id === m.install_id);
  const nFiles = m.files.length;
  const vision = m.files.some((f) => f.role === "mmproj");
  const active = run.state !== "stopped";
  const mm = m as MeasuredModel;
  const measuredLabel = formatMeasuredMemory(mm);
  const vramBytes = typeof mm.measured_vram_bytes === "number" && mm.measured_vram_bytes > 0 ? mm.measured_vram_bytes : 0;
  const exceedsVram = totalGpuVram != null && vramBytes > 0 && vramBytes > totalGpuVram;
  const measuredTooltip = measuredLabel
    ? `${mm.measured_ctx_size ? `Measured on last load (ctx ${mm.measured_ctx_size})` : "Measured on last load"}${exceedsVram ? " — exceeds total GPU VRAM" : ""}`
    : undefined;
  const dotTone =
    run.state === "loaded"
      ? "ok"
      : run.state === "loading"
        ? "accent"
        : run.state === "idle"
          ? "warn"
          : run.state === "failed"
            ? "bad"
            : "neutral";

  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-line px-4 py-3 transition-colors first:border-t-0 hover:bg-raised/35">
      <StatusDot tone={dotTone} />
      <div className="min-w-0 flex-1 basis-56">
        <div className="flex items-baseline gap-2">
          <Link to="/models/$id" params={{ id: m.id }} className="truncate font-medium hover:text-accent">
            {m.name}
          </Link>
          {m.name !== m.id ? <span className="hidden truncate font-mono text-[11.5px] text-faint sm:inline">{m.id}</span> : null}
        </div>
        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted">
          <span className="tabular">
            {nFiles} file{nFiles === 1 ? "" : "s"}
          </span>
          {showInstall || noEngine ? <Badge>{m.install_id}</Badge> : null}
          {noEngine ? <Badge tone="bad" title={`The engine "${m.install_id}" isn't installed any more. Install it again to use this model.`}>needs an engine</Badge> : null}
          {vision && !m.tags.includes("vision") ? <Badge tone="accent">vision</Badge> : null}
          {m.needs_download ? <Badge tone="warn" title="Its files download when it's first loaded, or from its page.">not downloaded</Badge> : null}
          {m.tags.map((t) => (
            <Badge key={t}>{t}</Badge>
          ))}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {measuredLabel ? (
          <Tooltip content={measuredTooltip}>
            <span className={cn("font-mono text-xs tabular", exceedsVram ? "text-warn" : "text-muted")}>
              {measuredLabel}
            </span>
          </Tooltip>
        ) : null}
        {active ? <StateBadge state={run.state} /> : null}
        {canLoad && !noEngine ? (
          <Tooltip content="Quick prompt test">
            <Button size="icon-sm" variant="ghost" aria-label={`Test ${m.name}`} onClick={() => onTest(m)}>
              <MessageSquare />
            </Button>
          </Tooltip>
        ) : null}
        <LoadButton modelId={m.id} />
      </div>
    </div>
  );
}

export function ModelsPage() {
  const canRead = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const canEdit = useCan("models.edit");
  const canSystem = useCan("system.read");
  const rawOn = useFeature("raw_flags");
  const models = useModels(undefined, canRead);
  const installs = useInstalls(canInstalls);
  const instances = useInstances(canRead);
  const libraryIni = useLibraryIni(canRead && rawOn);
  const activeIni = useActiveLibraryIni(canRead);
  const activatePreset = useActivateLibraryIni();
  const deactivatePreset = useDeactivateLibraryIni();
  const hw = useHardware(canSystem);
  const tel = useTelemetry(canSystem);
  const [viewMode, setViewModeState] = useState<ViewMode>(() => readUrlState().viewMode);
  const [editorSubMode, setEditorSubModeState] = useState<EditorSubMode>(() => readUrlState().editorSubMode);
  const [editingPreset, setEditingPresetState] = useState<string | null>(() => readUrlState().editingPreset);
  const [q, setQ] = useState("");
  const [quickFilter, setQuickFilter] = useState<QuickFilter>("all");
  const [activeTag, setActiveTag] = useState<string | null>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const [savedGroup, setGroup] = usePref<string>("models.group", "tag");
  const group: Group = savedGroup === "install" || savedGroup === "none" ? savedGroup : "tag";
  const [savedSort, setSort] = usePref<string>("models.sort", "name");
  const sortBy: SortBy = savedSort === "vram" || savedSort === "engine" ? savedSort : "name";
  const [adding, setAdding] = useState(false);
  const [presetAddSeq, setPresetAddSeq] = useState(0);
  const [importing, setImporting] = useState(false);
  const [fromLibrary, setFromLibrary] = useState<{ name: string; text: string } | null>(null);
  const [saving, setSaving] = useState<{ id: string; name: string } | null>(null);
  const [exporting, setExporting] = useState(false);
  const [exportRunner, setExportRunner] = useState("");
  const [importingShared, setImportingShared] = useState(false);
  const [testing, setTesting] = useState<Model | null>(null);

  const syncUrl = (nextView: ViewMode, nextSubMode: EditorSubMode, nextPreset: string | null) => {
    if (typeof window === "undefined") return;
    const url = new URL(window.location.href);
    if (nextView === "presets") url.searchParams.delete("view");
    else if (nextSubMode === "ini") url.searchParams.set("view", "ini");
    else if (nextSubMode === "layers") url.searchParams.set("view", "layers");
    else url.searchParams.set("view", "models");
    if (nextPreset) url.searchParams.set("preset", nextPreset);
    else url.searchParams.delete("preset");
    window.history.replaceState(null, "", url.toString());
  };

  const setViewMode = (next: ViewMode) => {
    setPresetAddSeq(0);
    setViewModeState(next);
    syncUrl(next, editorSubMode, editingPreset);
  };

  const setEditorSubMode = (next: EditorSubMode) => {
    setPresetAddSeq(0);
    setEditorSubModeState(next);
    syncUrl(viewMode, next, editingPreset);
  };

  const setEditingPreset = (next: string | null) => {
    setPresetAddSeq(0);
    setEditingPresetState(next);
    syncUrl(viewMode, editorSubMode, next);
  };

  const openPresetInEditor = (name: string) => {
    setPresetAddSeq(0);
    setEditingPresetState(name);
    setEditorSubModeState("models");
    setViewModeState("models");
    syncUrl("models", "models", name);
  };

  useEffect(() => {
    const onPop = () => {
      const next = readUrlState();
      setPresetAddSeq(0);
      setViewModeState(next.viewMode);
      setEditorSubModeState(next.editorSubMode);
      setEditingPresetState(next.editingPreset);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  const totalGpuVram = useMemo<number | null>(() => {
    const telTotal = (tel.data?.gpus ?? []).reduce((sum, g) => sum + (g.vram_total_bytes || 0), 0);
    const hwTotal = (hw.data?.gpus ?? []).reduce((sum, g) => sum + (g.vram || 0), 0);
    const total = telTotal || hwTotal;
    return total > 0 ? total : null;
  }, [tel.data, hw.data]);

  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);

  const defaultActivePreset = useMemo(() => {
    const activeMap = activeIni.data ?? {};
    for (const r of runners) {
      if (activeMap[r.id]) return activeMap[r.id];
    }
    return Object.values(activeMap).find(Boolean) ?? null;
  }, [activeIni.data, runners]);

  const selectedPreset = useMemo(() => {
    const files = libraryIni.data ?? [];
    if (editingPreset && (libraryIni.isLoading || files.some((f) => f.name === editingPreset))) {
      return editingPreset;
    }
    return defaultActivePreset;
  }, [editingPreset, libraryIni.data, libraryIni.isLoading, defaultActivePreset]);

  const selectedPresetObj = useMemo(
    () => (libraryIni.data ?? []).find((f) => f.name === selectedPreset),
    [libraryIni.data, selectedPreset],
  );

  const preferredRunnerForSelected = useMemo(
    () =>
      selectedPresetObj?.runner
        ? runners.find((r) => r.id === selectedPresetObj.runner)
        : runners.length === 1
          ? runners[0]
          : undefined,
    [selectedPresetObj, runners],
  );

  const activeInstallIdsForSelected = useMemo(() => {
    if (!selectedPreset || !activeIni.data) return [];
    if (runners.length > 0) {
      return runners.filter((r) => activeIni.data?.[r.id] === selectedPreset).map((r) => r.id);
    }
    return Object.entries(activeIni.data)
      .filter(([, name]) => name === selectedPreset)
      .map(([id]) => id);
  }, [selectedPreset, runners, activeIni.data]);

  const effectiveViewMode: ViewMode = rawOn ? viewMode : "models";
  const effectiveEditorSubMode: EditorSubMode = rawOn ? editorSubMode : "models";
  const isEditingActivePreset = !rawOn || selectedPreset === null || activeInstallIdsForSelected.length > 0;
  const isEditingNonActivePreset = rawOn && effectiveViewMode === "models" && !!selectedPreset && !isEditingActivePreset;
  const primaryAddLabel = rawOn && effectiveViewMode === "models" && selectedPreset ? `Add to ${selectedPreset}` : "Add model";
  const handlePrimaryAdd = () => {
    if (isEditingNonActivePreset) {
      if (effectiveEditorSubMode === "ini") {
        setEditorSubModeState("models");
        syncUrl(effectiveViewMode, "models", editingPreset);
      }
      setPresetAddSeq((s) => s + 1);
      return;
    }
    setAdding(true);
  };

  const activePresetSet = useMemo(
    () => new Set(Object.values(activeIni.data ?? {}).filter(Boolean)),
    [activeIni.data],
  );

  const runnerIdSet = useMemo(() => new Set(runners.map((r) => r.id)), [runners]);

  const presetOptions = useMemo(
    () =>
      (libraryIni.data ?? [])
        .filter((f) => !installs.data || !f.runner || runnerIdSet.has(f.runner) || activePresetSet.has(f.name) || f.name === selectedPreset)
        .map((f) => ({
          value: f.name,
          label: activePresetSet.has(f.name) ? `${f.name} (active)` : f.name,
        })),
    [libraryIni.data, installs.data, runnerIdSet, activePresetSet, selectedPreset],
  );

  // Press `/` anywhere outside an input to focus model search.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (effectiveViewMode !== "models" || effectiveEditorSubMode !== "models" || !isEditingActivePreset) return;
      if (e.key !== "/" || e.metaKey || e.ctrlKey || e.altKey) return;
      const tag = (e.target as HTMLElement | null)?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || (e.target as HTMLElement | null)?.isContentEditable) return;
      e.preventDefault();
      searchRef.current?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [effectiveViewMode, effectiveEditorSubMode, isEditingActivePreset]);

  const allTags = useMemo(() => {
    const set = new Set<string>();
    for (const m of models.data ?? []) {
      for (const t of m.tags) if (t) set.add(t);
    }
    return [...set].sort((a, b) => a.localeCompare(b));
  }, [models.data]);

  const groups = useMemo(() => {
    const needle = q.trim().toLowerCase();
    const list = (models.data ?? []).filter((m) => {
      if (needle && ![m.id, m.name, m.install_id, ...m.tags].some((s) => s.toLowerCase().includes(needle))) {
        return false;
      }
      if (quickFilter === "loaded") {
        const st = runOf(instances.data, m.id).state;
        if (st !== "loaded" && st !== "loading" && st !== "idle") return false;
      } else if (quickFilter === "vision") {
        const hasVision = m.files.some((f) => f.role === "mmproj") || m.tags.includes("vision");
        if (!hasVision) return false;
      }
      if (activeTag && !m.tags.includes(activeTag)) {
        return false;
      }
      return true;
    });

    const compare = (a: Model, b: Model) => {
      if (sortBy === "vram") {
        const av = (a as MeasuredModel).measured_vram_bytes ?? 0;
        const bv = (b as MeasuredModel).measured_vram_bytes ?? 0;
        if (bv !== av) return bv - av;
      } else if (sortBy === "engine") {
        const cmp = a.install_id.localeCompare(b.install_id);
        if (cmp !== 0) return cmp;
      }
      return a.name.localeCompare(b.name);
    };

    const UNTAGGED = "Untagged";
    const map = new Map<string, Model[]>();
    for (const m of list) {
      let k = "";
      if (group === "tag") {
        const norm = [...new Set(m.tags.map((t) => t.trim()).filter(Boolean))].sort((a, b) => a.localeCompare(b));
        k = norm.length > 0 ? norm.join(" · ") : UNTAGGED;
      } else if (group === "install") {
        k = m.install_id;
      }
      map.set(k, [...(map.get(k) ?? []), m]);
    }
    const entries = [...map.entries()]
      .sort((a, b) => {
        if (group === "tag") {
          if (a[0] === UNTAGGED && b[0] !== UNTAGGED) return 1;
          if (b[0] === UNTAGGED && a[0] !== UNTAGGED) return -1;
        }
        return a[0].localeCompare(b[0]);
      })
      .map(([k, items]): [string, Model[]] => [k, [...items].sort(compare)]);
    return { total: list.length, entries };
  }, [models.data, instances.data, q, quickFilter, activeTag, group, sortBy]);

  const pillClass = (active: boolean) =>
    cn(
      "inline-flex h-7 items-center gap-1 rounded-[2px] border px-2.5 text-xs font-medium transition-colors",
      active ? "border-accent/40 bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
    );

  return (
    <div>
      <PageHeader
        title="Models"
        actions={
          canEdit ? (
            <>
              {rawOn ? (
                <Menu>
                  <MenuTrigger asChild>
                    <Button variant="outline">
                      <FileDown /> Import / Export
                    </Button>
                  </MenuTrigger>
                  <MenuContent>
                    <MenuItem icon={<FileUp />} onSelect={() => { setFromLibrary(null); setImporting(true); }}>
                      Import models.ini…
                    </MenuItem>
                    <MenuItem icon={<Share2 />} onSelect={() => setImportingShared(true)}>
                      Import shared models…
                    </MenuItem>
                    {(effectiveViewMode === "models" && selectedPreset) || runners.length > 0 ? <MenuSeparator /> : null}
                    {effectiveViewMode === "models" && selectedPreset ? (
                      <MenuItem
                        icon={<Download />}
                        onSelect={() => window.open(apiUrl(`/library/ini/${encodeURIComponent(selectedPreset)}?download=1`), "_self")}
                      >
                        Download {selectedPreset}.ini
                      </MenuItem>
                    ) : null}
                    {runners.length === 1 ? (
                      <>
                        <MenuItem icon={<Download />} onSelect={() => window.open(apiUrl(`/installs/${encodeURIComponent(runners[0].id)}/models.ini`), "_self")}>
                          Export live models.ini
                        </MenuItem>
                        <MenuItem icon={<Download />} onSelect={() => window.open(apiUrl(`/installs/${encodeURIComponent(runners[0].id)}/models.ini?absolute=1`), "_self")}>
                          Export for llama-server (local paths)
                        </MenuItem>
                        <MenuItem icon={<Upload />} onSelect={() => setSaving({ id: runners[0].id, name: runners[0].name })}>
                          Save live engine to presets…
                        </MenuItem>
                      </>
                    ) : runners.length > 1 ? (
                      <MenuItem
                        icon={<Download />}
                        onSelect={() => {
                          setExportRunner((cur) => (runners.some((r) => r.id === cur) ? cur : runners[0].id));
                          setExporting(true);
                        }}
                      >
                        Export / save live engine…
                      </MenuItem>
                    ) : null}
                  </MenuContent>
                </Menu>
              ) : null}
              {effectiveViewMode === "models" && !(effectiveEditorSubMode === "layers" && isEditingActivePreset) ? (
                <Button variant="primary" onClick={handlePrimaryAdd}>
                  <Plus /> {primaryAddLabel}
                </Button>
              ) : null}
            </>
          ) : undefined
        }
      />

      {rawOn ? (
        <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
          <SegmentedControl label="Models view mode" value={effectiveViewMode} onChange={setViewMode} options={VIEW_OPTIONS} />
        </div>
      ) : null}

      {effectiveViewMode === "presets" ? (
        <LibraryCard
          onImport={(f) => {
            setFromLibrary(f);
            setImporting(true);
          }}
          onEdit={openPresetInEditor}
        />
      ) : (
        <>
          {rawOn ? (
            <div className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-[3px] border border-line bg-surface px-3 py-2">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                {(libraryIni.data?.length ?? 0) > 0 ? (
                  <>
                    <div className="w-full sm:w-60">
                      <Select
                        aria-label="Editing preset"
                        placeholder="Select preset…"
                        value={selectedPreset ?? undefined}
                        onChange={setEditingPreset}
                        options={presetOptions}
                        className="h-8 text-[13px]"
                      />
                    </div>
                    {activeInstallIdsForSelected.length > 0 ? (
                      <>
                        <Badge tone="ok">
                          <Check /> Active
                        </Badge>
                        {canEdit ? (
                          activeInstallIdsForSelected.length === 1 ? (
                            <Button
                              size="sm"
                              variant="outline"
                              loading={deactivatePreset.isPending}
                              onClick={() => deactivatePreset.mutate({ installId: activeInstallIdsForSelected[0] })}
                            >
                              <Square /> Deactivate
                            </Button>
                          ) : (
                            <Menu>
                              <MenuTrigger asChild>
                                <Button size="sm" variant="outline" loading={deactivatePreset.isPending}>
                                  <Square /> Deactivate <ChevronDown className="size-3.5 text-muted" />
                                </Button>
                              </MenuTrigger>
                              <MenuContent align="start">
                                <MenuLabel>Deactivate {selectedPreset} on</MenuLabel>
                                {activeInstallIdsForSelected.map((id) => (
                                  <MenuItem key={id} onSelect={() => deactivatePreset.mutate({ installId: id })}>
                                    {runners.find((r) => r.id === id)?.name ?? id}
                                  </MenuItem>
                                ))}
                              </MenuContent>
                            </Menu>
                          )
                        ) : null}
                      </>
                    ) : selectedPreset && canEdit && runners.length > 0 ? (
                      preferredRunnerForSelected ? (
                        <Button
                          size="sm"
                          variant="outline"
                          loading={activatePreset.isPending}
                          onClick={() => activatePreset.mutate({ name: selectedPreset, installId: preferredRunnerForSelected.id })}
                        >
                          <ArrowLeftRight /> {activeIni.data?.[preferredRunnerForSelected.id] ? "Switch to this preset" : "Activate preset"}
                        </Button>
                      ) : (
                        <Menu>
                          <MenuTrigger asChild>
                            <Button size="sm" variant="outline" loading={activatePreset.isPending}>
                              <ArrowLeftRight /> {runners.some((r) => Boolean(activeIni.data?.[r.id])) ? "Switch to this preset" : "Activate preset"} <ChevronDown className="size-3.5 text-muted" />
                            </Button>
                          </MenuTrigger>
                          <MenuContent align="start">
                            <MenuLabel>{runners.some((r) => Boolean(activeIni.data?.[r.id])) ? "Switch engine to" : "Activate"} {selectedPreset}</MenuLabel>
                            {runners.map((r) => (
                              <MenuItem
                                key={r.id}
                                icon={activeIni.data?.[r.id] === selectedPreset ? <Check className="text-ok" /> : undefined}
                                onSelect={() => activatePreset.mutate({ name: selectedPreset, installId: r.id })}
                              >
                                {`${r.name} (${activeIni.data?.[r.id] ? "switch" : "activate"})`}
                              </MenuItem>
                            ))}
                          </MenuContent>
                        </Menu>
                      )
                    ) : null}
                  </>
                ) : (
                  <span className="text-xs text-muted">Live engine configuration</span>
                )}
              </div>

              <SegmentedControl
                label="Editor format"
                value={effectiveEditorSubMode}
                onChange={setEditorSubMode}
                options={EDITOR_OPTIONS}
              />
            </div>
          ) : null}

          {effectiveEditorSubMode === "ini" ? (
            <RawIniEditor presetName={selectedPreset} activeInstallIds={activeInstallIdsForSelected} />
          ) : effectiveEditorSubMode === "layers" && (isEditingActivePreset || !selectedPreset) ? (
            <LayersEditor />
          ) : rawOn && selectedPreset && !isEditingActivePreset ? (
            <PresetModelsEditor
              presetName={selectedPreset}
              sectionFilter={effectiveEditorSubMode === "layers" ? "layers" : "models"}
              addRequestSeq={presetAddSeq}
              onSwitchToRaw={() => setEditorSubMode("ini")}
              onActivate={
                canEdit && preferredRunnerForSelected
                  ? () => activatePreset.mutate({ name: selectedPreset, installId: preferredRunnerForSelected.id })
                  : undefined
              }
            />
          ) : (
            <>
              {models.isLoading ? (
                <div className="space-y-3">
                  <Skeleton className="h-9 w-72 max-w-full" />
                  <Skeleton className="h-40" />
                </div>
              ) : models.isError ? (
                <Card variant="panel" className="p-4 text-[13px] text-bad">Couldn&rsquo;t load models. Try refreshing the page.</Card>
              ) : (models.data ?? []).length === 0 ? (
                <Empty
                  icon={<Boxes />}
                  title="No models yet"
                  action={
                    <div className="flex flex-wrap justify-center gap-2">
                      <Link to="/files" className={buttonClass("primary", "md")}>
                        <FolderOpen /> Get models in Files &amp; downloads
                      </Link>
                      {canEdit ? (
                        <Button variant="outline" onClick={() => setAdding(true)}>
                          <Plus /> Add an existing file
                        </Button>
                      ) : null}
                    </div>
                  }
                >
                  Download from Files &amp; downloads or register a file on disk.
                </Empty>
              ) : (
                <>
                  <div className="mb-3 flex flex-wrap items-center gap-2.5">
                    <div className="relative w-full max-w-xs">
                      <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
                      <Input ref={searchRef} value={q} onChange={(e) => setQ(e.target.value)} placeholder="Filter models…" aria-label="Search models" className="pr-8 pl-8" />
                      {!q ? (
                        <span className="pointer-events-none absolute top-1/2 right-2 -translate-y-1/2">
                          <Kbd>/</Kbd>
                        </span>
                      ) : (
                        <button
                          type="button"
                          aria-label="Clear filter"
                          onClick={() => setQ("")}
                          className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted transition-colors hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/30"
                        >
                          <X className="size-3.5" />
                        </button>
                      )}
                    </div>
                    <SegmentedControl label="Group models" value={group} onChange={setGroup} options={GROUP_OPTIONS} />
                    <div className="w-full sm:w-44">
                      <Select aria-label="Sort models" value={sortBy} onChange={setSort} options={SORT_OPTIONS} />
                    </div>
                    <span className="ml-auto font-mono text-xs text-muted tabular">
                      {groups.total} {groups.total === 1 ? "model" : "models"}
                    </span>
                  </div>

                  <div className="mb-4 flex flex-wrap items-center gap-1.5" role="group" aria-label="Quick filters">
                    <button
                      type="button"
                      aria-pressed={quickFilter === "all" && !activeTag}
                      onClick={() => {
                        setQuickFilter("all");
                        setActiveTag(null);
                      }}
                      className={pillClass(quickFilter === "all" && !activeTag)}
                    >
                      All
                    </button>
                    <button
                      type="button"
                      aria-pressed={quickFilter === "loaded"}
                      onClick={() => setQuickFilter((f) => (f === "loaded" ? "all" : "loaded"))}
                      className={pillClass(quickFilter === "loaded")}
                    >
                      Loaded
                    </button>
                    <button
                      type="button"
                      aria-pressed={quickFilter === "vision"}
                      onClick={() => setQuickFilter((f) => (f === "vision" ? "all" : "vision"))}
                      className={pillClass(quickFilter === "vision")}
                    >
                      Vision
                    </button>
                    {allTags.length > 0 ? <span className="mx-1 h-4 w-px bg-line" aria-hidden /> : null}
                    {allTags.map((t) => (
                      <button
                        key={t}
                        type="button"
                        aria-pressed={activeTag === t}
                        onClick={() => setActiveTag((cur) => (cur === t ? null : t))}
                        className={pillClass(activeTag === t)}
                      >
                        {t}
                      </button>
                    ))}
                  </div>

                  {groups.total === 0 ? (
                    <Empty
                      icon={<Search />}
                      title="No models match your filters"
                      action={
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            setQ("");
                            setQuickFilter("all");
                            setActiveTag(null);
                          }}
                        >
                          Clear filters
                        </Button>
                      }
                    >
                      Try a shorter search term or reset the quick filters.
                    </Empty>
                  ) : (
                    <div className="space-y-4">
                      {groups.entries.map(([name, list]) => (
                        <Card variant="panel" key={name || "all"} className="overflow-hidden">
                          {name ? (
                            <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/45 px-4 py-2">
                              <h2 className="text-[13px] font-semibold">{name}</h2>
                              <span className="font-mono text-xs text-muted tabular">{list.length}</span>
                            </div>
                          ) : null}
                          {list.map((m) => (
                            <ModelRow
                              key={m.id}
                              m={m}
                              showInstall={group !== "install" && runners.length > 1}
                              totalGpuVram={totalGpuVram}
                              onTest={setTesting}
                            />
                          ))}
                        </Card>
                      ))}
                    </div>
                  )}
                </>
              )}
            </>
          )}
        </>
      )}

      {adding ? <AddModelDialog open={adding} onOpenChange={setAdding} activeByInstall={activeIni.data} /> : null}
      {importing ? <ImportDialog open={importing} onOpenChange={(o) => { setImporting(o); if (!o) setFromLibrary(null); }} initial={fromLibrary} /> : null}
      <SaveExportDialog install={saving} open={!!saving} onOpenChange={(o) => !o && setSaving(null)} />
      <ImportFlow open={importingShared} onOpenChange={setImportingShared} />

      <Dialog open={exporting} onOpenChange={setExporting}>
        {exporting && runners.length ? (
          <DialogContent
            title="Export models.ini"
            description="Choose a runner to export or save."
            footer={
              <Button variant="ghost" onClick={() => setExporting(false)}>
                Close
              </Button>
            }
          >
            <div className="space-y-4">
              <Select
                aria-label="Runner"
                value={exportRunner || runners[0].id}
                onChange={setExportRunner}
                options={runners.map((r) => ({ value: r.id, label: r.name }))}
              />
              <div className="flex flex-wrap gap-2">
                <Button
                  variant="primary"
                  onClick={() => {
                    const id = exportRunner || runners[0].id;
                    window.open(apiUrl(`/installs/${encodeURIComponent(id)}/models.ini`), "_self");
                    setExporting(false);
                  }}
                >
                  <Download /> Export models.ini
                </Button>
                <Button
                  variant="outline"
                  onClick={() => {
                    const id = exportRunner || runners[0].id;
                    window.open(apiUrl(`/installs/${encodeURIComponent(id)}/models.ini?absolute=1`), "_self");
                    setExporting(false);
                  }}
                >
                  <Download /> Local paths (llama-server)
                </Button>
                <Button
                  variant="outline"
                  onClick={() => {
                    const picked = runners.find((r) => r.id === exportRunner) ?? runners[0];
                    setExporting(false);
                    setSaving({ id: picked.id, name: picked.name });
                  }}
                >
                  <Upload /> Save to shared library…
                </Button>
              </div>
            </div>
          </DialogContent>
        ) : null}
      </Dialog>

      <Dialog open={!!testing} onOpenChange={(o) => !o && setTesting(null)}>
        {testing ? (
          <DialogContent
            wide
            title={`Test ${testing.name}`}
            description={`Streams from ${testing.install_id}.`}
          >
            <PromptTester models={[testing.id]} defaultModel={testing.id} />
          </DialogContent>
        ) : null}
      </Dialog>
    </div>
  );
}
