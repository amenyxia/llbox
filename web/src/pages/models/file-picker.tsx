import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, File as FileIcon, Folder, Plus } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import type { FileEntry } from "@/lib/types";
import { formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/misc";

export type FileRole = "model" | "mmproj" | "draft" | "other";
export type PickedFile = { path: string; role: FileRole; source?: string };

export const roleOptions: { value: FileRole; label: string; hint: string }[] = [
  { value: "model", label: "Model", hint: "The main model file" },
  { value: "mmproj", label: "Vision (mmproj)", hint: "Lets the model understand images" },
  { value: "draft", label: "Draft model", hint: "A small helper model that speeds up generation" },
  { value: "other", label: "Other", hint: "Kept with the model but not loaded directly" },
];

/** Guess a file's role from its name. */
export function guessRole(path: string): FileRole {
  return /mmproj/i.test(path) ? "mmproj" : "model";
}

export const folderOf = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : ".");

/** A compact folder browser; click a .gguf file to add it. */
export function FilePicker({ onPick, picked, start = "." }: { onPick: (path: string) => void; picked: string[]; start?: string }) {
  const [path, setPath] = useState(start);
  const q = useQuery({
    queryKey: ["files", "list", path],
    queryFn: () => api.get<{ path: string; entries: FileEntry[] }>("/files", { path }),
  });
  const crumbs = path === "." ? [] : path.split("/");
  const entries = (q.data?.entries ?? []).filter((e) => e.dir || /\.gguf$/i.test(e.name));
  return (
    <div className="rounded-[3px] border border-line">
      <div className="flex flex-wrap items-center gap-0.5 border-b border-line px-2 py-1.5 text-[13px]">
        <button type="button" className="rounded px-1.5 py-0.5 hover:bg-raised" onClick={() => setPath(".")}>
          Models folder
        </button>
        {crumbs.map((c, i) => (
          <span key={i} className="flex items-center gap-0.5">
            <ChevronRight className="size-3.5 text-faint" />
            <button type="button" className="rounded px-1.5 py-0.5 hover:bg-raised" onClick={() => setPath(crumbs.slice(0, i + 1).join("/"))}>
              {c}
            </button>
          </span>
        ))}
      </div>
      <div className="max-h-56 overflow-y-auto p-1">
        {q.isLoading ? (
          <Skeleton className="m-1 h-16" />
        ) : q.isError ? (
          <p className="p-3 text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : entries.length === 0 ? (
          <p className="p-3 text-[13px] text-muted">No folders or .gguf files here. Download some under Files &amp; downloads first, or type a path by hand.</p>
        ) : (
          entries.map((e) =>
            e.dir ? (
              <button key={e.path} type="button" onClick={() => setPath(e.path)} className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] hover:bg-raised">
                <Folder className="size-4 text-accent" />
                <span className="min-w-0 flex-1 truncate">{e.name}</span>
                <span className="text-xs text-faint tabular">{formatBytes(e.size)}</span>
              </button>
            ) : (
              <div key={e.path} className="flex items-center gap-2 rounded-lg px-2 py-1 text-[13px] hover:bg-raised">
                <FileIcon className="size-4 text-muted" />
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
