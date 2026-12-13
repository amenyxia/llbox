import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { AlertTriangle, ChevronRight, File as FileIcon, Folder, FolderPlus, HardDrive, MoreHorizontal, Pencil, Plus, Search, Trash2, X } from "lucide-react";
import { toast } from "sonner";
import { ApiError, api, errorMessage } from "@/lib/api";
import type { FileEntry } from "@/lib/types";
import { cn, formatBytes, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, Skeleton, Table } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import type { AddModelInitial } from "@/pages/models/add-dialog";
import { MODEL_WEIGHT_RE, buildModelInitialFromLocalPaths, collectFolderModelInitial } from "./download";

type Usage = { dir: string; total: number; missing: Record<string, string[]> };

const join = (dir: string, name: string) => (dir === "." ? name : `${dir}/${name}`);

function UsageCard() {
  const q = useQuery({ queryKey: ["files", "usage"], queryFn: () => api.get<Usage>("/files/usage") });
  const missing = Object.entries(q.data?.missing ?? {});
  if (q.isLoading) return <Skeleton className="mb-4 h-16" />;
  if (!q.data) return null;
  return (
    <div className="mb-4 space-y-3">
      <Card>
        <CardBody className="flex flex-wrap items-center gap-x-6 gap-y-2">
          <div className="flex items-center gap-3">
            <div className="rounded-[3px] bg-raised p-2 text-muted">
              <HardDrive className="size-5" />
            </div>
            <div>
              <div className="text-lg font-semibold tabular">{formatBytes(q.data.total)}</div>
              <div className="text-xs text-muted">used by your models</div>
            </div>
          </div>
          <div className="min-w-0 flex-1 basis-60 text-xs text-muted">
            Models folder: <span className="font-mono break-all text-fg">{q.data.dir}</span>
          </div>
        </CardBody>
      </Card>
      {missing.length > 0 ? (
        <div className="rounded-[3px] border border-transparent bg-warn-soft px-4 py-3 text-[13px] text-warn">
          <p className="flex items-center gap-2 font-medium">
            <AlertTriangle className="size-4" /> {missing.length} file{missing.length === 1 ? " is" : "s are"} missing from disk
          </p>
          <p className="mt-1 opacity-90">These models point at files that don&rsquo;t exist, so they can&rsquo;t load until you restore the files or fix the model&rsquo;s file list.</p>
          <ul className="mt-2 space-y-1">
            {missing.map(([p, ids]) => (
              <li key={p} className="break-all">
                <span className="font-mono text-[12px]">{p}</span> &mdash;{" "}
                {ids.map((id, i) => (
                  <span key={id}>
                    {i ? ", " : ""}
                    <Link to="/models/$id" params={{ id }} className="underline">
                      {id}
                    </Link>
                  </span>
                ))}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  );
}

function NameDialog({
  open, onOpenChange, title, description, label, initial, cta, onSubmit,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  title: string;
  description: string;
  label: string;
  initial: string;
  cta: string;
  onSubmit: (v: string) => Promise<unknown>;
}) {
  const [v, setV] = useState(initial);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const submit = async () => {
    setBusy(true);
    setErr("");
    try {
      await onSubmit(v.trim());
      onOpenChange(false);
    } catch (e) {
      setErr(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title={title}
        description={description}
        footer={
          <>
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button variant="primary" loading={busy} disabled={!v.trim() || v.trim() === initial} onClick={submit}>
              {cta}
            </Button>
          </>
        }
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (v.trim() && v.trim() !== initial) submit();
          }}
        >
          <Field label={label} htmlFor="nd-input" error={err}>
            <Input id="nd-input" autoFocus value={v} onChange={(e) => setV(e.target.value)} />
          </Field>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DeleteDialog({ entry, onClose }: { entry: FileEntry | null; onClose: () => void }) {
  const qc = useQueryClient();
  const [inUse, setInUse] = useState<string[] | null>(null);
  useEffect(() => {
    setInUse(null);
  }, [entry?.path]);
  const del = useMutation({
    mutationFn: (force: boolean) => api.post("/files/delete", { path: entry!.path, force }),
    onSuccess: () => {
      setInUse(null);
      qc.invalidateQueries({ queryKey: ["files"] });
      toast.success(`Deleted ${entry!.name}`);
      onClose();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409 && e.code === "in_use") {
        const models = (e.body as { error?: { models?: string[] } })?.error?.models;
        setInUse(models ?? []);
      } else toast.error("Couldn't delete", { description: errorMessage(e) });
    },
  });
  return (
    <Dialog
      open={!!entry}
      onOpenChange={(o) => {
        if (!o) {
          setInUse(null);
          onClose();
        }
      }}
    >
      {entry ? (
        <DialogContent
          title={inUse ? "This is used by models" : `Delete ${entry.name}?`}
          description={
            inUse
              ? "Deleting it anyway will leave these models without their files, so they can't load until you restore them."
              : entry.dir
                ? `This permanently deletes the folder and everything in it (${formatBytes(entry.size)}). This can't be undone.`
                : `This permanently deletes the file (${formatBytes(entry.size)}). This can't be undone.`
          }
          footer={
            <>
              <Button
                variant="ghost"
                onClick={() => {
                  setInUse(null);
                  onClose();
                }}
              >
                Cancel
              </Button>
              <Button variant="danger" loading={del.isPending} onClick={() => del.mutate(!!inUse)}>
                {inUse ? "Delete anyway" : "Delete"}
              </Button>
            </>
          }
        >
          {inUse ? (
            <div className="flex flex-wrap gap-1.5">
              {inUse.map((id) => (
                <Link key={id} to="/models/$id" params={{ id }}>
                  <Badge tone="warn">{id}</Badge>
                </Link>
              ))}
            </div>
          ) : null}
        </DialogContent>
      ) : null}
    </Dialog>
  );
}

type FileSort = "name" | "size" | "modified";

const SORT_OPTIONS: { value: FileSort; label: string }[] = [
  { value: "name", label: "Name" },
  { value: "size", label: "Largest first" },
  { value: "modified", label: "Modified" },
];

function BulkDeleteDialog({
  entries,
  onClose,
  onDeleted,
}: {
  entries: FileEntry[] | null;
  onClose: () => void;
  onDeleted: (paths: string[]) => void;
}) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null);
  const [inUse, setInUse] = useState<string[] | null>(null);
  const [deletedPaths, setDeletedPaths] = useState<Set<string>>(() => new Set());

  useEffect(() => {
    setBusy(false);
    setProgress(null);
    setInUse(null);
    setDeletedPaths(new Set());
  }, [entries]);

  const remaining = useMemo(
    () => (entries ?? []).filter((e) => !deletedPaths.has(e.path)),
    [entries, deletedPaths],
  );
  const totalBytes = useMemo(() => remaining.reduce((sum, e) => sum + e.size, 0), [remaining]);
  const referencedModels = useMemo(() => {
    if (inUse && inUse.length > 0) return inUse;
    return Array.from(new Set(remaining.flatMap((e) => e.refs ?? [])));
  }, [inUse, remaining]);
  const hasRefs = referencedModels.length > 0 || inUse !== null;

  const runDelete = async (force: boolean) => {
    if (!entries || remaining.length === 0) return;
    setBusy(true);
    const newlyDeleted: string[] = [];
    const targets = [...remaining];
    try {
      setProgress({ done: 0, total: targets.length });
      for (let i = 0; i < targets.length; i++) {
        const item = targets[i];
        try {
          await api.post("/files/delete", { path: item.path, force });
          newlyDeleted.push(item.path);
          setProgress({ done: i + 1, total: targets.length });
        } catch (err) {
          if (newlyDeleted.length > 0) {
            setDeletedPaths((prev) => new Set([...prev, ...newlyDeleted]));
            onDeleted(newlyDeleted);
            qc.invalidateQueries({ queryKey: ["files"] });
          }
          if (err instanceof ApiError && err.status === 409 && err.code === "in_use") {
            const models = (err.body as { error?: { models?: string[] } })?.error?.models ?? [];
            setInUse(models);
            return;
          }
          toast.error(`Couldn't delete ${item.name}`, { description: errorMessage(err) });
          return;
        }
      }
      qc.invalidateQueries({ queryKey: ["files"] });
      onDeleted(newlyDeleted);
      const freedBytes = entries.reduce((sum, e) => sum + e.size, 0);
      toast.success(`Deleted ${entries.length} ${entries.length === 1 ? "item" : "items"}`, {
        description: `Freed ${formatBytes(freedBytes)}`,
      });
      onClose();
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={!!entries && entries.length > 0}
      onOpenChange={(o) => {
        if (!o && !busy) onClose();
      }}
    >
      {entries && entries.length > 0 ? (
        <DialogContent
          title={hasRefs ? `Delete ${remaining.length} used ${remaining.length === 1 ? "item" : "items"}?` : `Delete ${remaining.length} selected ${remaining.length === 1 ? "item" : "items"}?`}
          description={
            hasRefs
              ? `Some selected items are referenced by models. Deleting them will free ${formatBytes(totalBytes)}, but those models won't load until you restore the files. This can't be undone.`
              : `This permanently deletes ${remaining.length} ${remaining.length === 1 ? "item" : "items"} and frees ${formatBytes(totalBytes)}. Folders will be removed along with everything inside them. This can't be undone.`
          }
          footer={
            <>
              <Button variant="ghost" disabled={busy} onClick={onClose}>
                Cancel
              </Button>
              <Button variant="danger" loading={busy} onClick={() => runDelete(hasRefs)}>
                {busy && progress
                  ? `Deleting ${progress.done} / ${progress.total}…`
                  : hasRefs
                    ? "Delete anyway"
                    : `Delete ${remaining.length} ${remaining.length === 1 ? "item" : "items"}`}
              </Button>
            </>
          }
        >
          <div className="space-y-3">
            {hasRefs ? (
              <div className="rounded-[3px] border border-warn/30 bg-warn-soft px-3 py-2.5 text-[12.5px] text-warn">
                <p className="flex items-center gap-1.5 font-medium">
                  <AlertTriangle className="size-4 shrink-0" /> Referenced by {referencedModels.length === 1 ? "a model" : `${referencedModels.length} models`}
                </p>
                {referencedModels.length > 0 ? (
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {referencedModels.map((id) => (
                      <Link key={id} to="/models/$id" params={{ id }}>
                        <Badge tone="warn">{id}</Badge>
                      </Link>
                    ))}
                  </div>
                ) : null}
              </div>
            ) : null}
            <ul className="max-h-40 divide-y divide-line overflow-y-auto rounded-[3px] border border-line text-[12.5px]">
              {remaining.map((e) => (
                <li key={e.path} className="flex items-center justify-between gap-2 px-2.5 py-1.5">
                  <span className="min-w-0 truncate font-mono text-[12px]" title={e.path}>
                    {e.name}{e.dir ? "/" : ""}
                  </span>
                  <span className="shrink-0 font-mono text-xs text-muted tabular">{formatBytes(e.size)}</span>
                </li>
              ))}
            </ul>
          </div>
        </DialogContent>
      ) : null}
    </Dialog>
  );
}

export function FileBrowser({
  path, onPath, onAddModel, canManage,
}: {
  path: string;
  onPath: (p: string) => void;
  onAddModel: (initial: AddModelInitial) => void;
  canManage: boolean;
}) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["files", "list", path], queryFn: () => api.get<{ path: string; entries: FileEntry[] }>("/files", { path }) });
  const [mkdir, setMkdir] = useState(false);
  const [rename, setRename] = useState<FileEntry | null>(null);
  const [del, setDel] = useState<FileEntry | null>(null);
  const [bulkDel, setBulkDel] = useState<FileEntry[] | null>(null);
  const [search, setSearch] = useState("");
  const [sort, setSort] = useState<FileSort>("name");
  const [unusedOnly, setUnusedOnly] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [inspectingFolder, setInspectingFolder] = useState<string | null>(null);

  useEffect(() => {
    setSelected(new Set());
    setSearch("");
  }, [path]);

  const crumbs = path === "." ? [] : path.split("/");
  const rawEntries = useMemo(() => q.data?.entries ?? [], [q.data]);
  const needle = search.trim().toLowerCase();

  const entries = useMemo(() => {
    const filtered = rawEntries.filter((e) => {
      if (unusedOnly && (e.refs?.length ?? 0) > 0) return false;
      if (needle && !e.name.toLowerCase().includes(needle)) return false;
      return true;
    });
    return [...filtered].sort((a, b) => {
      if (sort === "size") return b.size - a.size || Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name);
      if (sort === "modified") {
        const diff = new Date(b.modified).getTime() - new Date(a.modified).getTime();
        return diff || Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name);
      }
      return Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name);
    });
  }, [rawEntries, unusedOnly, needle, sort]);

  const selectedEntries = useMemo(() => entries.filter((e) => selected.has(e.path)), [entries, selected]);
  const selectedBytes = useMemo(() => selectedEntries.reduce((sum, e) => sum + e.size, 0), [selectedEntries]);
  const selectedFiles = useMemo(() => selectedEntries.filter((e) => !e.dir), [selectedEntries]);
  const selectedDirs = useMemo(() => selectedEntries.filter((e) => e.dir), [selectedEntries]);
  const canBulkAddModel = selectedDirs.length === 0 && selectedFiles.some((e) => MODEL_WEIGHT_RE.test(e.name));
  const allSelected = entries.length > 0 && selectedEntries.length === entries.length;
  const someSelected = selectedEntries.length > 0 && !allSelected;

  const toggleSelectAll = () => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (allSelected) {
        for (const e of entries) next.delete(e.path);
      } else {
        for (const e of entries) next.add(e.path);
      }
      return next;
    });
  };

  const toggleOne = (entryPath: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(entryPath)) next.delete(entryPath);
      else next.add(entryPath);
      return next;
    });
  };

  const handleAddFolderModel = async (entry: FileEntry) => {
    setInspectingFolder(entry.path);
    try {
      const initial = await collectFolderModelInitial(entry.path);
      if (!initial) {
        toast.info("No model weight files found", { description: `${entry.name} does not contain .gguf or weight files.` });
        return;
      }
      onAddModel(initial);
    } catch (e) {
      toast.error("Couldn't inspect folder", { description: errorMessage(e) });
    } finally {
      setInspectingFolder(null);
    }
  };

  const isFiltered = needle.length > 0 || unusedOnly;

  return (
    <div>
      <UsageCard />
      <Card variant="panel" className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
          <nav aria-label="Folder path" className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5 text-[13px]">
            <button type="button" className="rounded-[3px] px-1.5 py-0.5 font-medium hover:bg-raised" onClick={() => onPath(".")}>
              Models folder
            </button>
            {crumbs.map((c, i) => (
              <span key={i} className="flex items-center gap-0.5">
                <ChevronRight className="size-3.5 text-faint" />
                <button type="button" className="rounded-[3px] px-1.5 py-0.5 hover:bg-raised" onClick={() => onPath(crumbs.slice(0, i + 1).join("/"))}>
                  {c}
                </button>
              </span>
            ))}
          </nav>
          {canManage ? (
            <Button size="sm" variant="outline" onClick={() => setMkdir(true)}>
              <FolderPlus /> New folder
            </Button>
          ) : null}
        </div>

        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-surface px-3 py-2">
          <div className="relative min-w-0 flex-1 basis-48">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint" />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Filter by filename…"
              aria-label="Filter files"
              className="h-8 pl-8 pr-7 text-[12.5px]"
            />
            {search ? (
              <button
                type="button"
                aria-label="Clear filename filter"
                onClick={() => setSearch("")}
                className="absolute top-1/2 right-2 -translate-y-1/2 text-faint hover:text-fg"
              >
                <X className="size-3.5" />
              </button>
            ) : null}
          </div>

          <SegmentedControl label="Sort files" value={sort} onChange={setSort} options={SORT_OPTIONS} />

          <button
            type="button"
            aria-pressed={unusedOnly}
            onClick={() => setUnusedOnly((v) => !v)}
            className={cn(
              "inline-flex h-8 items-center gap-1.5 rounded-[3px] border px-2.5 text-[12.5px] font-medium transition-colors",
              unusedOnly
                ? "border-accent bg-accent-soft text-fg"
                : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
            )}
          >
            Unused only
          </button>

          {isFiltered && rawEntries.length > 0 ? (
            <span className="font-mono text-xs text-muted tabular">
              {entries.length} / {rawEntries.length}
            </span>
          ) : null}
        </div>

        {selectedEntries.length > 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-accent-soft/40 px-3 py-2">
            <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
              <span className="font-medium tabular">{selectedEntries.length} selected</span>
              <span className="font-mono text-xs text-muted tabular">({formatBytes(selectedBytes)})</span>
              <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}>
                Clear
              </Button>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {canBulkAddModel ? (
                <Button size="sm" variant="outline" onClick={() => onAddModel(buildModelInitialFromLocalPaths(selectedFiles.map((e) => e.path)))}>
                  <Plus /> Add as model
                </Button>
              ) : null}
              {canManage ? (
                <Button size="sm" variant="danger" onClick={() => setBulkDel(selectedEntries)}>
                  <Trash2 /> Delete selected ({selectedEntries.length})
                </Button>
              ) : null}
            </div>
          </div>
        ) : null}

        {q.isLoading ? (
          <div className="space-y-2 p-4">
            <Skeleton className="h-8" />
            <Skeleton className="h-8" />
            <Skeleton className="h-8" />
          </div>
        ) : q.isError ? (
          <p className="p-4 text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : rawEntries.length === 0 ? (
          <Empty icon={<Folder />} title={path === "." ? "Your models folder is empty" : "This folder is empty"}>
            {path === "." ? "Use the Download tab to fetch a model from Hugging Face, or copy GGUF files into the folder above." : "Nothing here yet."}
          </Empty>
        ) : entries.length === 0 ? (
          <Empty
            icon={<Search />}
            title="No matching files"
            className="border-0 bg-transparent py-10"
            action={
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  setSearch("");
                  setUnusedOnly(false);
                }}
              >
                Clear filters
              </Button>
            }
          >
            Try a different search term or turn off the Unused only filter.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <th className="w-8 pr-0">
                  <input
                    type="checkbox"
                    aria-label="Select all visible items"
                    aria-checked={someSelected ? "mixed" : allSelected}
                    checked={allSelected}
                    ref={(el) => {
                      if (el) el.indeterminate = someSelected;
                    }}
                    onChange={toggleSelectAll}
                    className="size-3.5 cursor-pointer align-middle accent-[var(--color-accent)]"
                  />
                </th>
                <th>Name</th>
                <th className="text-right">Size</th>
                <th className="hidden sm:table-cell">Used by</th>
                <th className="hidden md:table-cell">Modified</th>
                <th className="w-10" />
              </tr>
            </thead>
            <tbody>
              {entries.map((e) => (
                <tr key={e.path} className={selected.has(e.path) ? "bg-accent-soft/35" : undefined}>
                  <td className="w-8 pr-0">
                    <input
                      type="checkbox"
                      aria-label={`Select ${e.name}`}
                      checked={selected.has(e.path)}
                      onChange={() => toggleOne(e.path)}
                      className="size-3.5 cursor-pointer align-middle accent-[var(--color-accent)]"
                    />
                  </td>
                  <td className="max-w-[16rem] sm:max-w-md">
                    {e.dir ? (
                      <button type="button" onClick={() => onPath(e.path)} className="flex max-w-full items-center gap-2 font-medium hover:text-accent">
                        <Folder className="size-4 shrink-0 text-accent" />
                        <span className="truncate">{e.name}</span>
                      </button>
                    ) : (
                      <span className="flex items-center gap-2">
                        <FileIcon className="size-4 shrink-0 text-muted" />
                        <span className="truncate" title={e.name}>
                          {e.name}
                        </span>
                      </span>
                    )}
                    {e.refs?.length ? <div className="mt-1 truncate text-xs text-muted sm:hidden">Used by {e.refs.join(", ")}</div> : null}
                  </td>
                  <td className="text-right whitespace-nowrap tabular text-muted">{formatBytes(e.size)}</td>
                  <td className="hidden sm:table-cell">
                    {e.refs?.length ? (
                      <div className="flex flex-wrap gap-1">
                        {e.refs.slice(0, 3).map((id) => (
                          <Link key={id} to="/models/$id" params={{ id }}>
                            <Badge tone="accent">{id}</Badge>
                          </Link>
                        ))}
                        {e.refs.length > 3 ? <Badge>+{e.refs.length - 3}</Badge> : null}
                      </div>
                    ) : (
                      <span className="text-faint">—</span>
                    )}
                  </td>
                  <td className="hidden whitespace-nowrap text-muted md:table-cell">{timeAgo(e.modified)}</td>
                  <td>
                    {canManage ? (
                      <Menu>
                        <MenuTrigger asChild>
                          <Button size="icon-sm" variant="ghost" aria-label={`Actions for ${e.name}`}>
                            <MoreHorizontal />
                          </Button>
                        </MenuTrigger>
                        <MenuContent>
                          {!e.dir && MODEL_WEIGHT_RE.test(e.name) ? (
                            <MenuItem icon={<Plus />} onSelect={() => onAddModel(buildModelInitialFromLocalPaths([e.path]))}>
                              Add as model…
                            </MenuItem>
                          ) : e.dir && e.size > 0 ? (
                            <MenuItem icon={<Plus />} disabled={inspectingFolder === e.path} onSelect={() => handleAddFolderModel(e)}>
                              {inspectingFolder === e.path ? "Scanning folder…" : "Add as model…"}
                            </MenuItem>
                          ) : null}
                          <MenuItem icon={<Pencil />} onSelect={() => setRename(e)}>
                            Rename or move…
                          </MenuItem>
                          <MenuSeparator />
                          <MenuItem danger icon={<Trash2 />} onSelect={() => setDel(e)}>
                            Delete…
                          </MenuItem>
                        </MenuContent>
                      </Menu>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>

      {mkdir ? (
        <NameDialog
          open
          onOpenChange={setMkdir}
          title="New folder"
          description={`It will be created inside ${path === "." ? "the models folder" : path}.`}
          label="Folder name"
          initial=""
          cta="Create folder"
          onSubmit={async (name) => {
            await api.post("/files/mkdir", { path: join(path, name) });
            qc.invalidateQueries({ queryKey: ["files"] });
          }}
        />
      ) : null}
      {rename ? (
        <NameDialog
          open
          onOpenChange={(o) => !o && setRename(null)}
          title={`Rename or move ${rename.name}`}
          description="Enter the new path, relative to the models folder. Changing the folder part moves it. Models that use it are updated automatically."
          label="New path"
          initial={rename.path}
          cta="Save"
          onSubmit={async (to) => {
            const r = await api.post<{ updated_models: string[] }>("/files/move", { from: rename.path, to });
            qc.invalidateQueries({ queryKey: ["files"] });
            qc.invalidateQueries({ queryKey: ["models"] });
            toast.success("Moved", { description: r.updated_models.length ? `Updated ${r.updated_models.join(", ")}` : undefined });
          }}
        />
      ) : null}
      <DeleteDialog entry={del} onClose={() => setDel(null)} />
      <BulkDeleteDialog
        entries={bulkDel}
        onClose={() => setBulkDel(null)}
        onDeleted={(paths) =>
          setSelected((prev) => {
            const next = new Set(prev);
            for (const p of paths) next.delete(p);
            return next;
          })
        }
      />
    </div>
  );
}
