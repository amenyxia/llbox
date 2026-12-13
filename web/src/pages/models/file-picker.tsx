import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, File as FileIcon, Folder, Plus } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import type { FileEntry } from "@/lib/types";
import { cn, formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/misc";

export type FileRole = "model" | "mmproj" | "draft" | "other";
export type PickedFile = { path: string; role: FileRole; source?: string };
type FileFilter = "weights" | "gguf" | "all";

const WEIGHT_RE = /\.(gguf|safetensors|bin|pt|ckpt|onnx)$/i;
const FILTER_OPTIONS: { value: FileFilter; label: string }[] = [
  { value: "weights", label: "Weights" },
  { value: "gguf", label: "GGUF only" },
  { value: "all", label: "All files" },
];

export const roleOptions: { value: FileRole; label: string; hint: string }[] = [
  { value: "model", label: "Model", hint: "The main model file or folder" },
  { value: "mmproj", label: "Vision (mmproj)", hint: "Lets the model understand images" },
  { value: "draft", label: "Draft model", hint: "A small helper model that speeds up generation" },
  { value: "other", label: "Other", hint: "Kept with the model but not loaded directly" },
];

/** Guess a file's role from its name. */
export function guessRole(path: string): FileRole {
  return /mmproj/i.test(path) ? "mmproj" : "model";
}

export const folderOf = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : ".");

function matchesFilter(entry: FileEntry, filter: FileFilter): boolean {
  if (entry.dir || filter === "all") return true;
  if (filter === "gguf") return /\.gguf$/i.test(entry.name);
  return WEIGHT_RE.test(entry.name);
}

/** A compact folder browser; click a weight file or folder to add it. */
export function FilePicker({ onPick, picked, start = "." }: { onPick: (path: string) => void; picked: string[]; start?: string }) {
  const [path, setPath] = useState(start);
  const [filter, setFilter] = useState<FileFilter>("weights");
  const q = useQuery({
    queryKey: ["files", "list", path],
    queryFn: () => api.get<{ path: string; entries: FileEntry[] }>("/files", { path }),
  });
  const crumbs = path === "." ? [] : path.split("/");
  const entries = (q.data?.entries ?? []).filter((e) => matchesFilter(e, filter));
  return (
    <div className="rounded-[3px] border border-line bg-surface">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-2 py-1.5 text-[13px]">
        <div className="flex min-w-0 flex-wrap items-center gap-0.5">
          <button type="button" className="rounded-[2px] px-1.5 py-0.5 hover:bg-raised" onClick={() => setPath(".")}>
            Models folder
          </button>
          {crumbs.map((c, i) => (
            <span key={i} className="flex items-center gap-0.5">
              <ChevronRight className="size-3.5 text-faint" />
              <button type="button" className="rounded-[2px] px-1.5 py-0.5 hover:bg-raised" onClick={() => setPath(crumbs.slice(0, i + 1).join("/"))}>
                {c}
              </button>
            </span>
          ))}
        </div>
        <div className="flex items-center gap-1.5">
          {path !== "." ? (
            <Button size="sm" variant="outline" className="h-6 px-2 text-xs" disabled={picked.includes(path)} onClick={() => onPick(path)}>
              <Plus /> {picked.includes(path) ? "Folder added" : "Use this folder"}
            </Button>
          ) : null}
          <div role="group" aria-label="File filter" className="inline-flex rounded-[3px] border border-line bg-bg p-0.5">
            {FILTER_OPTIONS.map((o) => {
              const active = filter === o.value;
              return (
                <button
                  key={o.value}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setFilter(o.value)}
                  className={cn(
                    "h-6 rounded-[2px] px-2 text-xs font-medium transition-colors",
                    active ? "bg-raised text-fg" : "text-muted hover:text-fg",
                  )}
                >
                  {o.label}
                </button>
              );
            })}
          </div>
        </div>
      </div>
      <div className="max-h-56 overflow-y-auto p-1">
        {q.isLoading ? (
          <Skeleton className="m-1 h-16" />
        ) : q.isError ? (
          <p className="p-3 text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : entries.length === 0 ? (
          <p className="p-3 text-[13px] text-muted">
            {filter === "all"
              ? "This folder is empty. Download files under Files & downloads first, or type a path by hand."
              : "No matching folders or weight files here. Switch to All files to see everything, or type a path by hand."}
          </p>
        ) : (
          entries.map((e) =>
            e.dir ? (
              <div key={e.path} className="flex items-center gap-2 rounded-[3px] px-2 py-1 text-[13px] hover:bg-raised">
                <button type="button" onClick={() => setPath(e.path)} className="flex min-w-0 flex-1 items-center gap-2 text-left">
                  <Folder className="size-4 shrink-0 text-accent" />
                  <span className="min-w-0 flex-1 truncate">{e.name}</span>
                  <span className="text-xs text-faint tabular">{formatBytes(e.size)}</span>
                </button>
                <Button size="sm" variant="outline" disabled={picked.includes(e.path)} onClick={() => onPick(e.path)}>
                  <Plus /> {picked.includes(e.path) ? "Added" : "Use folder"}
                </Button>
              </div>
            ) : (
              <div key={e.path} className="flex items-center gap-2 rounded-[3px] px-2 py-1 text-[13px] hover:bg-raised">
                <FileIcon className="size-4 shrink-0 text-muted" />
                <span className="min-w-0 flex-1 truncate" title={e.path}>
                  {e.name}
                </span>
                <span className="text-xs text-faint tabular">{formatBytes(e.size)}</span>
                <Button size="sm" variant="outline" disabled={picked.includes(e.path)} onClick={() => onPick(e.path)}>
                  <Plus /> {picked.includes(e.path) ? "Added" : "Add"}
                </Button>
              </div>
            ),
          )
        )}
      </div>
    </div>
  );
}
