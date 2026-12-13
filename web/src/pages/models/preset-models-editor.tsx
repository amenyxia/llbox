import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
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
  X,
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
  if (name.startsWith("tag.")) return "layer";
  return "model";
}

function trimTrailingBlankLines(lines: string[]): string[] {
  let end = lines.length;
  while (end > 0 && lines[end - 1].trim() === "") {
    end -= 1;
  }
  return lines.slice(0, end);
}

function parseSectionHeaderName(trimmed: string): string | null {
  if (!trimmed.startsWith("[")) return null;
  const end = trimmed.indexOf("]");
  if (end <= 1) return null;
  const name = trimmed.slice(1, end).trim();
  return name || null;
}

function parseEntryLine(trimmed: string): IniEntry | null {
  if (!trimmed || trimmed.startsWith("#") || trimmed.startsWith(";")) return null;
  const eq = trimmed.indexOf("=");
  if (eq <= 0) return null;
  const key = trimmed.slice(0, eq).trim();
  if (!key) return null;
  return { key, value: trimmed.slice(eq + 1).trim() };
}

/** Parse raw `key = value` lines for a single section, ignoring comments, blank lines, and an optional leading `[section]` header. */
export function parseSectionEntries(text: string): IniEntry[] {
  const entries: IniEntry[] = [];
  let sawLeadingHeader = false;

  for (const rawLine of text.split(/\r?\n/)) {
    const trimmed = rawLine.trim();
    if (!trimmed || trimmed.startsWith("#") || trimmed.startsWith(";")) {
      continue;
    }
    if (!sawLeadingHeader && entries.length === 0) {
      const end = trimmed.indexOf("]");
      if (trimmed.startsWith("[") && end > 1 && trimmed.slice(end + 1).trim() === "" && trimmed.slice(1, end).trim()) {
        sawLeadingHeader = true;
        continue;
      }
    }
    const entry = parseEntryLine(trimmed);
    if (entry) entries.push(entry);
  }

  return entries;
}

/** Count non-empty, non-comment, non-[header] lines that lack a valid `key = value` pair and will be ignored. */
export function countIgnoredRawLines(text: string): number {
  let ignored = 0;
  for (const rawLine of text.split(/\r?\n/)) {
    const trimmed = rawLine.trim();
    if (!trimmed || trimmed.startsWith("#") || trimmed.startsWith(";")) continue;
    if (parseSectionHeaderName(trimmed)) continue;
    if (!parseEntryLine(trimmed)) ignored += 1;
  }
  return ignored;
}

/** Validate a new section name against the active section filter and existing section names. */
export function validateSectionName(
  rawName: string,
  sectionFilter: SectionFilter,
  existingNames: string[],
): string | undefined {
  const trimmed = rawName.trim();
  if (rawName.length > 0 && !trimmed) return "Enter a section name.";
  if (!trimmed) return undefined;
  if (trimmed.includes("[") || trimmed.includes("]")) return "Section names cannot include [ or ].";
  if (existingNames.some((n) => n === trimmed)) return "A section with this name already exists.";

  const kind = classifySectionKind(trimmed);
  if (sectionFilter === "models" && (kind === "global" || kind === "layer")) {
    return "Global (*, DEFAULT) and tag.* sections belong in Layers.";
  }
  if (sectionFilter === "layers") {
    const validTag = trimmed.startsWith("tag.") && trimmed.slice(4).trim().length > 0;
    if (kind !== "global" && !validTag) {
      return "Layer names must be *, DEFAULT, or tag.<name>.";
    }
  }
  return undefined;
}

/** Serialize section entries as normalized `key = value` lines joined by `\n`. */
export function serializeSectionEntries(entries: IniEntry[]): string {
  const lines: string[] = [];
  for (const entry of entries) {
    const key = entry.key.trim();
    if (!key) continue;
    lines.push(`${key} = ${entry.value.trim()}`);
  }
  return lines.join("\n");
}

/** Parse a models.ini string into preamble lines and typed sections. */
export function parseIniDocument(text: string): IniDocument {
  const preamble: string[] = [];
  const sections: IniSection[] = [];
  let current: IniSection | null = null;

  for (const rawLine of text.split(/\r?\n/)) {
    const trimmed = rawLine.trim();
    const sectionName = parseSectionHeaderName(trimmed);
    if (sectionName) {
      current = {
        name: sectionName,
        kind: classifySectionKind(sectionName),
        entries: [],
      };
      sections.push(current);
      continue;
    }

    if (!current) {
      preamble.push(rawLine);
      continue;
    }

    const entry = parseEntryLine(trimmed);
    if (entry) {
      current.entries.push(entry);
    }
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
    const body = serializeSectionEntries(section.entries);
    blocks.push(body ? `[${name}]\n${body}` : `[${name}]`);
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

function SectionListRow({
  section,
  canEdit,
  onSelect,
  onDeleteSection,
}: {
  section: IniSection;
  canEdit: boolean;
  onSelect: () => void;
  onDeleteSection: () => void;
}) {
  const basename = section.kind === "model" ? modelFileBasename(section.entries) : null;
  const count = section.entries.length;

  return (
    <div className="flex w-full items-center gap-1.5 border-t border-line transition-colors first:border-t-0 hover:bg-raised/45">
      <button
        type="button"
        onClick={onSelect}
        className={cn(
          "flex min-w-0 flex-1 items-center gap-2.5 py-2.5 pl-4 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent/30",
          canEdit ? "pr-2" : "pr-4",
        )}
      >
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
        <ChevronRight className="size-4 shrink-0 text-muted" />
      </button>
      {canEdit ? (
        <div className="pr-3">
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={`Delete section ${section.name}`}
            onClick={onDeleteSection}
          >
            <Trash2 />
          </Button>
        </div>
      ) : null}
    </div>
  );
}

function SectionDetailView({
  section,
  sectionFilter,
  canEdit,
  rawText,
  onBack,
  onDeleteSection,
  onUpdateEntry,
  onDeleteEntry,
  onAddEntry,
  onRawChange,
  onRawFocus,
  onRawBlur,
}: {
  section: IniSection;
  sectionFilter: SectionFilter;
  canEdit: boolean;
  rawText: string;
  onBack: () => void;
  onDeleteSection: () => void;
  onUpdateEntry: (entryIndex: number, patch: Partial<IniEntry>) => void;
  onDeleteEntry: (entryIndex: number) => void;
  onAddEntry: () => void;
  onRawChange: (nextRaw: string) => void;
  onRawFocus: () => void;
  onRawBlur: () => void;
}) {
  const basename = section.kind === "model" ? modelFileBasename(section.entries) : null;
  const count = section.entries.length;
  const ignoredLineCount = useMemo(() => countIgnoredRawLines(rawText), [rawText]);
  const backLabel =
    sectionFilter === "layers"
      ? "Back to layers"
      : sectionFilter === "models"
        ? "Back to models"
        : "Back to sections";

  return (
    <div className="space-y-4">
      <Card variant="panel" className="px-4 py-3">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <Button size="sm" variant="ghost" onClick={onBack}>
              <ArrowLeft /> {backLabel}
            </Button>
            <span className="h-4 w-px bg-line" aria-hidden="true" />
            <span className="truncate font-mono text-[13px] font-semibold text-fg">[{section.name}]</span>
            {section.kind === "global" ? <Badge tone="accent">global</Badge> : null}
            {section.kind === "layer" ? <Badge tone="neutral">layer</Badge> : null}
            {basename ? (
              <span className="truncate font-mono text-xs text-muted" title={basename}>
                {basename}
              </span>
            ) : null}
            <Badge tone="neutral" className="tabular">
              {count} {count === 1 ? "param" : "params"}
            </Badge>
          </div>

          {canEdit ? (
            <Button
              size="sm"
              variant="ghost"
              className="text-bad hover:bg-bad-soft hover:text-bad"
              onClick={onDeleteSection}
            >
              <Trash2 /> Delete section
            </Button>
          ) : null}
        </div>
      </Card>

      <Card variant="panel" className="overflow-hidden">
        <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/35 px-4 py-2.5">
          <span className="text-[13px] font-semibold">Parameters</span>
        </div>

        <div className="px-4 py-3">
          {section.entries.length === 0 ? (
            <p className="text-xs text-muted">
              No parameters in this section yet.
              {canEdit ? " Add a parameter below or edit the raw .ini block." : ""}
            </p>
          ) : (
            <div className="space-y-2">
              {section.entries.map((entry, entryIdx) => (
                <div key={entryIdx} className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                  <Input
                    aria-label={`Parameter key ${entryIdx + 1} in ${section.name}`}
                    value={entry.key}
                    disabled={!canEdit}
                    onChange={(e) => onUpdateEntry(entryIdx, { key: e.target.value })}
                    placeholder="key"
                    className="h-8 w-full min-w-0 font-mono text-xs sm:w-48 sm:max-w-56"
                  />
                  <span className="hidden shrink-0 font-mono text-xs text-faint sm:inline">=</span>
                  <Input
                    aria-label={`Parameter value ${entryIdx + 1} in ${section.name}`}
                    value={entry.value}
                    disabled={!canEdit}
                    onChange={(e) => onUpdateEntry(entryIdx, { value: e.target.value })}
                    placeholder="value"
                    className="h-8 min-w-0 flex-1 font-mono text-xs"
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
      </Card>

      <Card variant="panel" className="overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-raised/35 px-4 py-2.5">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="text-[13px] font-semibold">Raw parameters</span>
            <code className="rounded-[2px] border border-line bg-surface px-1.5 py-0.5 font-mono text-xs text-fg">
              [{section.name}]
            </code>
          </div>
          <span className="text-xs text-muted">
            Edit key = value lines for this section only — stays synced with the fields above.
          </span>
        </div>

        <div className="p-4">
          <textarea
            aria-label={`Raw parameters for ${section.name}`}
            value={rawText}
            disabled={!canEdit}
            spellCheck={false}
            onFocus={onRawFocus}
            onBlur={onRawBlur}
            onChange={(e) => onRawChange(e.target.value)}
            placeholder={"ctx-size = 8192\nn-gpu-layers = 99"}
            className="min-h-36 w-full resize-y rounded-[3px] border border-line bg-surface px-3 py-2 font-mono text-xs leading-relaxed text-fg focus:border-accent focus:outline-none disabled:cursor-not-allowed disabled:opacity-60"
          />
          {ignoredLineCount > 0 ? (
            <p className="mt-2 text-xs text-warn">
              {ignoredLineCount} {ignoredLineCount === 1 ? "line doesn’t" : "lines don’t"} contain a valid{" "}
              <code className="font-mono">key = value</code> pair and will be ignored.
            </p>
          ) : null}
        </div>
      </Card>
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
    description: "Add [*] global defaults or a [tag.*] parameter layer.",
    placeholder: "e.g. tag.vision or *",
    help: "Examples: tag.vision or *.",
    submitLabel: "Add layer",
  },
  all: {
    title: "Add section",
    description: "Add a [model] section, a [tag.*] layer, or [*] global defaults.",
    placeholder: "e.g. Qwen-27B",
    help: "Examples: Qwen-27B, tag.vision, or *.",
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
  const error = validateSectionName(name, sectionFilter, existingNames);
  const canSubmit = !!trimmed && !error;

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
  const [selectedSectionName, setSelectedSectionName] = useState<string | null>(null);
  const [rawText, setRawText] = useState("");
  const [addingSection, setAddingSection] = useState(false);
  const lastPresetRef = useRef(presetName);
  const lastSyncedRef = useRef<{ preset: string; updatedAt: number } | null>(null);
  const lastAddSeqRef = useRef(0);
  const rawFocusedRef = useRef(false);
  const dirtyRef = useRef(dirty);
  dirtyRef.current = dirty;
  const selectedSectionNameRef = useRef(selectedSectionName);
  selectedSectionNameRef.current = selectedSectionName;

  useEffect(() => {
    if (addRequestSeq > 0 && addRequestSeq !== lastAddSeqRef.current) {
      lastAddSeqRef.current = addRequestSeq;
      setAddingSection(true);
    }
  }, [addRequestSeq]);

  useEffect(() => {
    setSearch("");
    setSelectedSectionName(null);
    setRawText("");
    rawFocusedRef.current = false;
  }, [sectionFilter]);

  useEffect(() => {
    const switchedPreset = lastPresetRef.current !== presetName;
    if (switchedPreset) {
      lastPresetRef.current = presetName;
      lastSyncedRef.current = null;
      setDoc({ preamble: [], sections: [] });
      dirtyRef.current = false;
      setDirty(false);
      setSearch("");
      setSelectedSectionName(null);
      setRawText("");
      rawFocusedRef.current = false;
    }
    if (iniQuery.data === undefined) return;
    const alreadySynced =
      lastSyncedRef.current?.preset === presetName &&
      lastSyncedRef.current?.updatedAt === iniQuery.dataUpdatedAt;
    if (switchedPreset || (!alreadySynced && !dirtyRef.current)) {
      lastSyncedRef.current = { preset: presetName, updatedAt: iniQuery.dataUpdatedAt };
      const nextDoc = parseIniDocument(iniQuery.data.text ?? "");
      setDoc(nextDoc);
      dirtyRef.current = false;
      setDirty(false);
      const currentSelected = selectedSectionNameRef.current;
      if (!switchedPreset && currentSelected !== null) {
        const nextSec = nextDoc.sections.find((s) => s.name === currentSelected);
        if (!nextSec) {
          setSelectedSectionName(null);
          setRawText("");
        } else if (!rawFocusedRef.current) {
          setRawText(serializeSectionEntries(nextSec.entries));
        }
      }
    }
  }, [presetName, iniQuery.data, iniQuery.dataUpdatedAt]);

  const save = useMutation({
    mutationFn: async () => {
      const savedText = serializeIniDocument(doc);
      await api.put(`/library/ini/${seg(presetName)}`, { text: savedText });
      return savedText;
    },
    onSuccess: (savedText) => {
      qc.setQueryData<LibraryIni>(["library", "ini", presetName], (prev) =>
        prev ? { ...prev, text: savedText } : prev,
      );
      dirtyRef.current = false;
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

  const selectedSectionIndex = useMemo(
    () => (selectedSectionName === null ? -1 : doc.sections.findIndex((s) => s.name === selectedSectionName)),
    [doc.sections, selectedSectionName],
  );
  const selectedSection = selectedSectionIndex >= 0 ? doc.sections[selectedSectionIndex] : null;

  const selectSection = (section: IniSection) => {
    rawFocusedRef.current = false;
    setSelectedSectionName(section.name);
    setRawText(serializeSectionEntries(section.entries));
  };

  const clearSelection = () => {
    rawFocusedRef.current = false;
    setSelectedSectionName(null);
    setRawText("");
  };

  const updateSelectedEntries = (transform: (entries: IniEntry[]) => IniEntry[]) => {
    if (selectedSectionIndex < 0 || !selectedSection) return;
    const nextEntries = transform(selectedSection.entries);
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.map((sec, sIdx) =>
        sIdx === selectedSectionIndex ? { ...sec, entries: nextEntries } : sec,
      ),
    }));
    setRawText(serializeSectionEntries(nextEntries));
  };

  const updateEntry = (entryIndex: number, patch: Partial<IniEntry>) => {
    updateSelectedEntries((entries) =>
      entries.map((entry, eIdx) => (eIdx === entryIndex ? { ...entry, ...patch } : entry)),
    );
  };

  const deleteEntry = (entryIndex: number) => {
    updateSelectedEntries((entries) => entries.filter((_, eIdx) => eIdx !== entryIndex));
  };

  const addEntry = () => {
    updateSelectedEntries((entries) => [...entries, { key: "", value: "" }]);
  };

  const handleRawChange = (nextRaw: string) => {
    setRawText(nextRaw);
    if (selectedSectionIndex < 0) return;
    const nextEntries = parseSectionEntries(nextRaw);
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.map((sec, sIdx) =>
        sIdx === selectedSectionIndex ? { ...sec, entries: nextEntries } : sec,
      ),
    }));
  };

  const deleteSection = (sectionIndex: number, name: string) => {
    mutateDoc((prev) => ({
      ...prev,
      sections: prev.sections.filter((_, sIdx) => sIdx !== sectionIndex),
    }));
    if (selectedSectionName === name) {
      clearSelection();
    }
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
    rawFocusedRef.current = false;
    setSelectedSectionName(name);
    setRawText("");
  };

  const discard = () => {
    const nextDoc = parseIniDocument(iniQuery.data?.text ?? "");
    setDoc(nextDoc);
    setDirty(false);
    rawFocusedRef.current = false;
    if (selectedSectionName !== null) {
      const nextSec = nextDoc.sections.find((s) => s.name === selectedSectionName);
      if (!nextSec) {
        setSelectedSectionName(null);
        setRawText("");
      } else {
        setRawText(serializeSectionEntries(nextSec.entries));
      }
    }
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
  const inDetailView = selectedSection !== null && !iniQuery.isLoading && !iniQuery.isError;

  return (
    <div className="space-y-4">
      <Card variant="panel">
        <div
          className={cn(
            "flex flex-wrap items-center justify-between gap-2 bg-raised/35 px-4 py-2.5",
            !inDetailView ? "border-b border-line" : null,
          )}
        >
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

        {!inDetailView ? (
          <div className="flex flex-wrap items-center justify-between gap-2.5 px-4 py-3">
            <div className="relative min-w-52 flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted" />
              <Input
                aria-label={searchAriaLabel}
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={searchPlaceholder}
                className={cn("h-8 pl-8 text-[13px]", search ? "pr-8" : null)}
              />
              {search ? (
                <button
                  type="button"
                  aria-label="Clear search"
                  onClick={() => setSearch("")}
                  className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted transition-colors hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/30"
                >
                  <X className="size-3.5" />
                </button>
              ) : null}
            </div>
            {canEdit ? (
              <Button size="sm" variant="secondary" disabled={unavailable} onClick={() => setAddingSection(true)}>
                <Plus /> {addButtonLabel}
              </Button>
            ) : null}
          </div>
        ) : null}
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
      ) : selectedSection ? (
        <SectionDetailView
          section={selectedSection}
          sectionFilter={sectionFilter}
          canEdit={canEdit}
          rawText={rawText}
          onBack={clearSelection}
          onDeleteSection={() => deleteSection(selectedSectionIndex, selectedSection.name)}
          onUpdateEntry={updateEntry}
          onDeleteEntry={deleteEntry}
          onAddEntry={addEntry}
          onRawChange={handleRawChange}
          onRawFocus={() => {
            rawFocusedRef.current = true;
          }}
          onRawBlur={() => {
            rawFocusedRef.current = false;
          }}
        />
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
            Add <code className="text-fg">[*]</code> global defaults or a{" "}
            <code className="text-fg">[tag.*]</code> layer to share parameters across models in this preset.
          </Empty>
        ) : filteredLayers.length === 0 ? (
          <Card variant="panel" className="px-4 py-6 text-center text-[13px] text-muted">
            No layers match “{search.trim()}”.
          </Card>
        ) : (
          <Card variant="panel" className="overflow-hidden">
            {filteredLayers.map(({ section, index }) => (
              <SectionListRow
                key={`${section.name}-${index}`}
                section={section}
                canEdit={canEdit}
                onSelect={() => selectSection(section)}
                onDeleteSection={() => deleteSection(index, section.name)}
              />
            ))}
          </Card>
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
                  Shared [*] and [tag.*] settings
                </span>
              </button>

              {defaultsOpen ? (
                <div className="border-t border-line">
                  {defaultSections.map(({ section, index }) => (
                    <SectionListRow
                      key={`${section.name}-${index}`}
                      section={section}
                      canEdit={canEdit}
                      onSelect={() => selectSection(section)}
                      onDeleteSection={() => deleteSection(index, section.name)}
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
                  <SectionListRow
                    key={`${section.name}-${index}`}
                    section={section}
                    canEdit={canEdit}
                    onSelect={() => selectSection(section)}
                    onDeleteSection={() => deleteSection(index, section.name)}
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
