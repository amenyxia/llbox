import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeftRight,
  Boxes,
  ChevronDown,
  ChevronRight,
  FileCode2,
  Layers,
  Plus,
  Save,
  Search,
  SlidersHorizontal,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";
import type { LibraryIni } from "./library";

export type IniEntry = { key: string; value: string };
export type IniSection = { name: string; kind: "global" | "layer" | "model"; entries: IniEntry[] };
export type IniDocument = { preamble: string[]; sections: IniSection[] };
export type SectionFilter = "models" | "layers" | "all";

function classifySectionKind(name: string): IniSection["kind"] {
  if (name === "*" || name.toUpperCase() === "DEFAULT") return "global";
  if (name.startsWith("family.") || name.startsWith("tag.")) return "layer";
  return "model";
}

function trimTrailingBlankLines(lines: string[]): string[] {
  let end = lines.length;
  while (end > 0 && lines[end - 1].trim() === "") {
    end -= 1;
  }
  return lines.slice(0, end);
}

/** Parse a models.ini string into preamble lines and typed sections. */
export function parseIniDocument(text: string): IniDocument {
  const preamble: string[] = [];
  const sections: IniSection[] = [];
  let current: IniSection | null = null;

  for (const rawLine of text.split(/\r?\n/)) {
    const trimmed = rawLine.trim();
    if (trimmed.startsWith("[")) {
      const end = trimmed.indexOf("]");
      if (end > 1) {
        const name = trimmed.slice(1, end).trim();
        if (name) {
          current = {
            name,
            kind: classifySectionKind(name),
            entries: [],
          };
          sections.push(current);
          continue;
        }
      }
    }

    if (!current) {
      preamble.push(rawLine);
      continue;
    }

    if (!trimmed || trimmed.startsWith("#") || trimmed.startsWith(";")) {
      continue;
    }

    const eq = trimmed.indexOf("=");
    if (eq <= 0) continue;
    const key = trimmed.slice(0, eq).trim();
    if (!key) continue;
    const value = trimmed.slice(eq + 1).trim();
    current.entries.push({ key, value });
  }

  return {
    preamble: trimTrailingBlankLines(preamble),
    sections,
  };
}

/** Serialize an IniDocument cleanly back into normalized INI text. */
export function serializeIniDocument(doc: IniDocument): string {
  const blocks: string[] = [];
  const preamble = trimTrailingBlankLines(doc.preamble);
  if (preamble.length > 0) {
    blocks.push(preamble.join("\n"));
  }

  for (const section of doc.sections) {
    const name = section.name.trim();
    if (!name) continue;
    const lines = [`[${name}]`];
    for (const entry of section.entries) {
      const key = entry.key.trim();
      if (!key) continue;
      lines.push(`${key} = ${entry.value.trim()}`);
    }
    blocks.push(lines.join("\n"));
  }

  if (blocks.length === 0) return "";
  return `${blocks.join("\n\n")}\n`;
}

function modelFileBasename(entries: IniEntry[]): string | null {
  const modelEntry = entries.find((e) => e.key.trim().toLowerCase() === "model" && e.value.trim() !== "");
  if (!modelEntry) return null;
  const parts = modelEntry.value.trim().split(/[\\/]/);
  return parts[parts.length - 1] || null;
}

type IndexedSection = {
  section: IniSection;
  index: number;
};

function SectionRow({
  section,
  expanded,
  canEdit,
  onToggle,
  onDeleteSection,
  onUpdateEntry,
  onDeleteEntry,
  onAddEntry,
}: {
  section: IniSection;
  expanded: boolean;
  canEdit: boolean;
  onToggle: () => void;
  onDeleteSection: () => void;
  onUpdateEntry: (entryIndex: number, patch: Partial<IniEntry>) => void;
  onDeleteEntry: (entryIndex: number) => void;
  onAddEntry: () => void;
}) {
  const basename = section.kind === "model" ? modelFileBasename(section.entries) : null;
  const count = section.entries.length;

  return (
    <div className="border-t border-line first:border-t-0">
      <div
        role="button"
        tabIndex={0}
        aria-expanded={expanded}
        onClick={onToggle}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            onToggle();
          }
        }}
        className={cn(
          "flex w-full cursor-pointer items-center gap-2.5 px-4 py-2.5 text-left transition-colors select-none",
          "hover:bg-raised/45 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/30",
        )}
      >
        <span className="shrink-0 text-muted">
          {expanded ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
        </span>
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-1">
          <span className="truncate font-mono text-[13px] font-medium text-fg">{section.name}</span>
          {section.kind === "global" ? <Badge tone="accent">global</Badge> : null}
          {section.kind === "layer" ? <Badge tone="neutral">layer</Badge> : null}
          {basename ? (
            <span className="truncate font-mono text-xs text-muted" title={basename}>
              {basename}
            </span>
          ) : null}
        </div>
        <Badge tone="neutral" className="tabular">
          {count} {count === 1 ? "param" : "params"}
        </Badge>
        {canEdit ? (
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={`Delete section ${section.name}`}
            onClick={(e) => {
              e.stopPropagation();
              onDeleteSection();
            }}
          >
            <Trash2 />
          </Button>
        ) : null}
      </div>

      {expanded ? (
        <div className="border-t border-line bg-raised/20 px-4 py-3">
          {section.entries.length === 0 ? (
            <p className="text-xs text-muted">No parameters in this section yet.</p>
          ) : (
            <div className="space-y-2">
              {section.entries.map((entry, entryIdx) => (
                <div key={entryIdx} className="flex items-center gap-2">
                  <Input
                    aria-label={`Parameter key ${entryIdx + 1} in ${section.name}`}
                    value={entry.key}
                    disabled={!canEdit}
                    onChange={(e) => onUpdateEntry(entryIdx, { key: e.target.value })}
                    placeholder="key"
                    className="h-8 max-w-56 font-mono text-xs"
                  />
                  <span className="shrink-0 font-mono text-xs text-faint">=</span>
                  <Input
                    aria-label={`Parameter value ${entryIdx + 1} in ${section.name}`}
                    value={entry.value}
                    disabled={!canEdit}
                    onChange={(e) => onUpdateEntry(entryIdx, { value: e.target.value })}
                    placeholder="value"
                    className="h-8 flex-1 font-mono text-xs"
                  />
                  {canEdit ? (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      aria-label={`Delete parameter ${entry.key || entryIdx + 1}`}
                      onClick={() => onDeleteEntry(entryIdx)}
                    >
                      <Trash2 />
                    </Button>
                  ) : null}
                </div>
              ))}
            </div>
          )}

          {canEdit ? (
            <div className="mt-3">
              <Button size="sm" variant="secondary" onClick={onAddEntry}>
                <Plus /> Add param
              </Button>
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

const ADD_SECTION_COPY: Record<
  SectionFilter,
  { title: string; description: string; placeholder: string; help: string; submitLabel: string }
> = {
  models: {
    title: "Add model section",
    description: "Add a [model] section to configure a model in this preset.",
    placeholder: "e.g. Qwen-27B",
    help: "Example: Qwen-27B or Llama-3-8B.",
    submitLabel: "Add model section",
  },
  layers: {
    title: "Add layer",
    description: "Add [*] global defaults or a [family.*] / [tag.*] parameter layer.",
    placeholder: "e.g. family.qwen, tag.vision, or *",
    help: "Examples: family.qwen, tag.vision, or *.",
    submitLabel: "Add layer",
  },
  all: {
    title: "Add section",
    description: "Add a [model] section, a [family.*] or [tag.*] layer, or [*] global defaults.",
    placeholder: "e.g. Qwen-27B",
    help: "Examples: Qwen-27B, family.qwen, tag.vision, or *.",
    submitLabel: "Add section",
  },
};

function AddSectionDialog({
  open,
  sectionFilter,
  existingNames,
  onOpenChange,
  onAdd,
}: {
  open: boolean;
  sectionFilter: SectionFilter;
  existingNames: string[];
  onOpenChange: (open: boolean) => void;
  onAdd: (name: string) => void;
}) {
  const [name, setName] = useState("");
  const copy = ADD_SECTION_COPY[sectionFilter];

  useEffect(() => {
    if (open) setName("");
  }, [open]);

  const trimmed = name.trim();
  const hasBrackets = trimmed.includes("[") || trimmed.includes("]");
  const duplicate = existingNames.some((n) => n === trimmed);
  const error =
    name.length > 0 && !trimmed
      ? "Enter a section name."
      : hasBrackets
        ? "Section names cannot include [ or ]."
        : duplicate
          ? "A section with this name already exists."
          : undefined;
  const canSubmit = !!trimmed && !hasBrackets && !duplicate;

  const submit = () => {
    if (!canSubmit) return;
    onAdd(trimmed);
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title={copy.title}
        description={copy.description}
        footer={
          <>
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button variant="primary" disabled={!canSubmit} onClick={submit}>
              <Plus /> {copy.submitLabel}
            </Button>
          </>
        }
      >
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            submit();
          }}
        >
          <Field
            label="Section name"
            htmlFor="preset-add-section-name"
            error={error}
            help={copy.help}
          >
            <Input
              id="preset-add-section-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={copy.placeholder}
              autoComplete="off"
              autoFocus
            />
          </Field>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** Structured per-model editor for a library .ini preset. */
export function PresetModelsEditor({
  presetName,
  sectionFilter = "all",
  addRequestSeq = 0,
  onSwitchToRaw,
  onActivate,
}: {
  presetName: string;
  sectionFilter?: SectionFilter;
  addRequestSeq?: number;
  onSwitchToRaw?: () => void;
  onActivate?: () => void;
}) {
  const qc = useQueryClient();
  const canEdit = useCan("models.edit");

  const iniQuery = useQuery({
    queryKey: ["library", "ini", presetName],
    enabled: !!presetName,
    queryFn: () => api.get<LibraryIni>(`/library/ini/${seg(presetName)}`),
  });

  const [doc, setDoc] = useState<IniDocument>({ preamble: [], sections: [] });
  const [dirty, setDirty] = useState(false);
  const [search, setSearch] = useState("");
  const [defaultsOpen, setDefaultsOpen] = useState(true);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set());
  const [addingSection, setAddingSection] = useState(false);
  const lastPresetRef = useRef(presetName);
  const lastFilterRef = useRef(sectionFilter);
  const lastAddSeqRef = useRef(0);

  useEffect(() => {
    if (addRequestSeq > 0 && addRequestSeq !== lastAddSeqRef.current) {
      lastAddSeqRef.current = addRequestSeq;
      setAddingSection(true);
    }
  }, [addRequestSeq]);

  useEffect(() => {
    const switchedPreset = lastPresetRef.current !== presetName;
    if (switchedPreset) {
      lastPresetRef.current = presetName;
      setDoc({ preamble: [], sections: [] });
      setDirty(false);
      setSearch("");
      setExpanded(new Set());
      setCollapsed(new Set());
    }
    if (lastFilterRef.current !== sectionFilter) {
      lastFilterRef.current = sectionFilter;
      setSearch("");
    }
    if (iniQuery.data !== undefined && (switchedPreset || !dirty)) {
      setDoc(parseIniDocument(iniQuery.data.text ?? ""));
      setDirty(false);
    }
  }, [presetName, sectionFilter, iniQuery.data, iniQuery.dataUpdatedAt, dirty]);

  const save = useMutation({
    mutationFn: () => api.put(`/library/ini/${seg(presetName)}`, { text: serializeIniDocument(doc) }),
    onSuccess: () => {
      setDirty(false);
      void qc.invalidateQueries({ queryKey: ["library"] });
      toast.success(`Saved preset "${presetName}"`);
    },
    onError: (e) => toast.error("Failed to save preset", { description: errorMessage(e) }),
  });

  const mutateDoc = (updater: (prev: IniDocument) => IniDocument) => {
    setDoc((prev) => updater(prev));
    setDirty(true);
  };

  const isSectionExpanded = (name: string) =>
    sectionFilter === "layers" ? !collapsed.has(name) : expanded.has(name);

  const toggleSection = (name: string) => {
    if (sectionFilter === "layers") {
      setCollapsed((prev) => {
        const next = new Set(prev);
        if (next.has(name)) next.delete(name);
        else next.add(name);
        return next;
      });
      return;
    }
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  const updateEntry = (sectionIndex: number, entryIndex: number, patch: Partial<IniEntry>) => {
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.map((sec, sIdx) =>
        sIdx === sectionIndex
          ? {
              ...sec,
              entries: sec.entries.map((entry, eIdx) => (eIdx === entryIndex ? { ...entry, ...patch } : entry)),
            }
          : sec,
      ),
    }));
  };

  const deleteEntry = (sectionIndex: number, entryIndex: number) => {
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.map((sec, sIdx) =>
        sIdx === sectionIndex
          ? {
              ...sec,
              entries: sec.entries.filter((_, eIdx) => eIdx !== entryIndex),
            }
          : sec,
      ),
    }));
  };

  const addEntry = (sectionIndex: number) => {
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.map((sec, sIdx) =>
        sIdx === sectionIndex
          ? {
              ...sec,
              entries: [...sec.entries, { key: "", value: "" }],
            }
          : sec,
      ),
    }));
  };

  const deleteSection = (sectionIndex: number, name: string) => {
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.filter((_, sIdx) => sIdx !== sectionIndex),
    }));
    setExpanded((prev) => {
      if (!prev.has(name)) return prev;
      const next = new Set(prev);
      next.delete(name);
      return next;
    });
    setCollapsed((prev) => {
      if (!prev.has(name)) return prev;
      const next = new Set(prev);
      next.delete(name);
      return next;
    });
  };

  const addSection = (name: string) => {
    const kind = classifySectionKind(name);
    mutateDoc((prev) => ({
      ...prev,
      sections: [...prev.sections, { name, kind, entries: [{ key: "", value: "" }] }],
    }));
    if (kind === "global" || kind === "layer") {
      setDefaultsOpen(true);
    }
    setExpanded((prev) => {
      const next = new Set(prev);
      next.add(name);
      return next;
    });
    setCollapsed((prev) => {
      if (!prev.has(name)) return prev;
      const next = new Set(prev);
      next.delete(name);
      return next;
    });
  };

  const discard = () => {
    setDoc(parseIniDocument(iniQuery.data?.text ?? ""));
    setDirty(false);
  };

  const { defaultSections, modelSections } = useMemo(() => {
    const defaults: IndexedSection[] = [];
    const models: IndexedSection[] = [];
    doc.sections.forEach((section, index) => {
      if (section.kind === "global" || section.kind === "layer") {
        defaults.push({ section, index });
      } else {
        models.push({ section, index });
      }
    });
    return { defaultSections: defaults, modelSections: models };
  }, [doc.sections]);

  const filteredModels = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return modelSections;
    return modelSections.filter(({ section }) => {
      if (section.name.toLowerCase().includes(q)) return true;
      const basename = modelFileBasename(section.entries);
      return basename ? basename.toLowerCase().includes(q) : false;
    });
  }, [modelSections, search]);

  const filteredLayers = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return defaultSections;
    return defaultSections.filter(({ section }) => section.name.toLowerCase().includes(q));
  }, [defaultSections, search]);

  const existingNames = useMemo(() => doc.sections.map((s) => s.name), [doc.sections]);
  const unavailable = iniQuery.isLoading || iniQuery.isError;
  const addButtonLabel = ADD_SECTION_COPY[sectionFilter].submitLabel;
  const searchPlaceholder = sectionFilter === "layers" ? "Filter layers…" : "Filter model sections…";
  const searchAriaLabel = sectionFilter === "layers" ? "Filter layers" : "Filter model sections";

  return (
    <div className="space-y-4">
      <Card variant="panel">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-raised/35 px-4 py-2.5">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="truncate text-[13px] font-semibold">{presetName}</span>
            {dirty ? <Badge tone="warn">unsaved edits</Badge> : null}
            {!canEdit ? <Badge tone="neutral">read-only</Badge> : null}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {onSwitchToRaw ? (
              <Button size="sm" variant="ghost" onClick={onSwitchToRaw}>
                <FileCode2 /> Raw .ini
              </Button>
            ) : null}
            {onActivate ? (
              <Button size="sm" variant="outline" onClick={onActivate}>
                <ArrowLeftRight /> Switch to this preset
              </Button>
            ) : null}
            {canEdit && dirty ? (
              <Button size="sm" variant="ghost" disabled={save.isPending} onClick={discard}>
                Discard
              </Button>
            ) : null}
            {canEdit ? (
              <Button
                size="sm"
                variant="primary"
                loading={save.isPending}
                disabled={unavailable || !dirty}
                onClick={() => save.mutate()}
              >
                <Save /> Save preset
              </Button>
            ) : null}
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2.5 px-4 py-3">
          <div className="relative min-w-52 flex-1 sm:max-w-xs">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted" />
            <Input
              aria-label={searchAriaLabel}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={searchPlaceholder}
              className="h-8 pl-8 text-[13px]"
            />
          </div>
          {canEdit ? (
            <Button size="sm" variant="secondary" disabled={unavailable} onClick={() => setAddingSection(true)}>
              <Plus /> {addButtonLabel}
            </Button>
          ) : null}
        </div>
      </Card>

      {iniQuery.isLoading ? (
        <Skeleton className="h-72" />
      ) : iniQuery.isError ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-[3px] border border-line bg-bad-soft px-4 py-3 text-[13px] text-bad">
          <span>{errorMessage(iniQuery.error)}</span>
          <Button size="sm" variant="outline" onClick={() => void iniQuery.refetch()}>
            Retry
          </Button>
        </div>
      ) : sectionFilter === "layers" ? (
        defaultSections.length === 0 ? (
          <Empty
            icon={<Layers />}
            title="No layers in this preset yet"
            action={
              canEdit ? (
                <Button size="sm" variant="primary" onClick={() => setAddingSection(true)}>
                  <Plus /> {addButtonLabel}
                </Button>
              ) : undefined
            }
          >
            Add <code className="text-fg">[*]</code> global defaults or a <code className="text-fg">[family.*]</code> /{" "}
            <code className="text-fg">[tag.*]</code> layer to share parameters across models in this preset.
          </Empty>
        ) : filteredLayers.length === 0 ? (
          <Card variant="panel" className="px-4 py-6 text-center text-[13px] text-muted">
            No layers match “{search.trim()}”.
          </Card>
        ) : (
          <div className="space-y-3">
            {filteredLayers.map(({ section, index }) => (
              <Card key={`${section.name}-${index}`} variant="panel" className="overflow-hidden">
                <SectionRow
                  section={section}
                  expanded={isSectionExpanded(section.name)}
                  canEdit={canEdit}
                  onToggle={() => toggleSection(section.name)}
                  onDeleteSection={() => deleteSection(index, section.name)}
                  onUpdateEntry={(eIdx, patch) => updateEntry(index, eIdx, patch)}
                  onDeleteEntry={(eIdx) => deleteEntry(index, eIdx)}
                  onAddEntry={() => addEntry(index)}
                />
              </Card>
            ))}
          </div>
        )
      ) : sectionFilter === "models" && modelSections.length === 0 ? (
        <Empty
          icon={<Boxes />}
          title="No model sections in this preset yet"
          action={
            canEdit ? (
              <Button size="sm" variant="primary" onClick={() => setAddingSection(true)}>
                <Plus /> {addButtonLabel}
              </Button>
            ) : undefined
          }
        >
          Add a model section like <code className="text-fg">[Qwen-27B]</code> to start configuring models in this preset.
        </Empty>
      ) : sectionFilter === "all" && doc.sections.length === 0 ? (
        <Empty
          icon={<Layers />}
          title="No sections in this preset yet"
          action={
            canEdit ? (
              <Button size="sm" variant="primary" onClick={() => setAddingSection(true)}>
                <Plus /> {addButtonLabel}
              </Button>
            ) : undefined
          }
        >
          Add a model section like <code className="text-fg">[Qwen-27B]</code> or global defaults{" "}
          <code className="text-fg">[*]</code> to start configuring this preset.
        </Empty>
      ) : (
        <div className="space-y-4">
          {sectionFilter === "all" && defaultSections.length > 0 ? (
            <Card variant="panel" className="overflow-hidden">
              <button
                type="button"
                aria-expanded={defaultsOpen}
                onClick={() => setDefaultsOpen((o) => !o)}
                className="flex w-full items-center gap-2.5 bg-raised/35 px-4 py-2.5 text-left transition-colors hover:bg-raised/60"
              >
                <span className="shrink-0 text-muted">
                  {defaultsOpen ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
                </span>
                <SlidersHorizontal className="size-4 shrink-0 text-muted" />
                <span className="text-[13px] font-semibold">Defaults &amp; layers</span>
                <Badge tone="neutral" className="tabular">
                  {defaultSections.length}
                </Badge>
                <span className="hidden truncate text-xs text-muted sm:inline">
                  Shared [*], [family.*], and [tag.*] settings
                </span>
              </button>

              {defaultsOpen ? (
                <div className="border-t border-line">
                  {defaultSections.map(({ section, index }) => (
                    <SectionRow
                      key={`${section.name}-${index}`}
                      section={section}
                      expanded={isSectionExpanded(section.name)}
                      canEdit={canEdit}
                      onToggle={() => toggleSection(section.name)}
                      onDeleteSection={() => deleteSection(index, section.name)}
                      onUpdateEntry={(eIdx, patch) => updateEntry(index, eIdx, patch)}
                      onDeleteEntry={(eIdx) => deleteEntry(index, eIdx)}
                      onAddEntry={() => addEntry(index)}
                    />
                  ))}
                </div>
              ) : null}
            </Card>
          ) : null}

          <Card variant="panel" className="overflow-hidden">
            <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/35 px-4 py-2.5">
              <div className="flex items-center gap-2">
                <span className="text-[13px] font-semibold">Model sections</span>
                <Badge tone="neutral" className="tabular">
                  {search.trim() ? `${filteredModels.length} / ${modelSections.length}` : modelSections.length}
                </Badge>
              </div>
            </div>

            {modelSections.length === 0 ? (
              <div className="px-4 py-6 text-center text-[13px] text-muted">
                No model sections yet. Add a section to configure individual models in this preset.
              </div>
            ) : filteredModels.length === 0 ? (
              <div className="px-4 py-6 text-center text-[13px] text-muted">
                No model sections match “{search.trim()}”.
              </div>
            ) : (
              <div>
                {filteredModels.map(({ section, index }) => (
                  <SectionRow
                    key={`${section.name}-${index}`}
                    section={section}
                    expanded={isSectionExpanded(section.name)}
                    canEdit={canEdit}
                    onToggle={() => toggleSection(section.name)}
                    onDeleteSection={() => deleteSection(index, section.name)}
                    onUpdateEntry={(eIdx, patch) => updateEntry(index, eIdx, patch)}
                    onDeleteEntry={(eIdx) => deleteEntry(index, eIdx)}
                    onAddEntry={() => addEntry(index)}
                  />
                ))}
              </div>
            )}
          </Card>
        </div>
      )}

      <AddSectionDialog
        open={addingSection}
        sectionFilter={sectionFilter}
        existingNames={existingNames}
        onOpenChange={setAddingSection}
        onAdd={addSection}
      />
    </div>
  );
}
