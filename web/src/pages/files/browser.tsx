import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { AlertTriangle, ChevronRight, File as FileIcon, Folder, FolderPlus, HardDrive, MoreHorizontal, Pencil, Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { ApiError, api, errorMessage } from "@/lib/api";
import type { FileEntry } from "@/lib/types";
import { formatBytes, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, Skeleton, Table } from "@/components/ui/misc";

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

export function FileBrowser({
  path, onPath, onAddModel, canManage,
}: {
  path: string;
  onPath: (p: string) => void;
  onAddModel: (path: string) => void;
  canManage: boolean;
}) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["files", "list", path], queryFn: () => api.get<{ path: string; entries: FileEntry[] }>("/files", { path }) });
  const [mkdir, setMkdir] = useState(false);
  const [rename, setRename] = useState<FileEntry | null>(null);
  const [del, setDel] = useState<FileEntry | null>(null);
  const crumbs = path === "." ? [] : path.split("/");
  const entries = [...(q.data?.entries ?? [])].sort((a, b) => Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name));

  return (
    <div>
      <UsageCard />
      <Card variant="panel" className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
          <nav aria-label="Folder path" className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5 text-[13px]">
            <button type="button" className="rounded px-1.5 py-0.5 font-medium hover:bg-raised" onClick={() => onPath(".")}>
              Models folder
            </button>
            {crumbs.map((c, i) => (
              <span key={i} className="flex items-center gap-0.5">
                <ChevronRight className="size-3.5 text-faint" />
                <button type="button" className="rounded px-1.5 py-0.5 hover:bg-raised" onClick={() => onPath(crumbs.slice(0, i + 1).join("/"))}>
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

        {q.isLoading ? (
          <div className="space-y-2 p-4">
            <Skeleton className="h-8" />
            <Skeleton className="h-8" />
            <Skeleton className="h-8" />
          </div>
        ) : q.isError ? (
          <p className="p-4 text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : entries.length === 0 ? (
          <Empty icon={<Folder />} title={path === "." ? "Your models folder is empty" : "This folder is empty"}>
            {path === "." ? "Use the Download tab to fetch a model from Hugging Face, or copy GGUF files into the folder above." : "Nothing here yet."}
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <th>Name</th>
                <th className="text-right">Size</th>
                <th className="hidden sm:table-cell">Used by</th>
                <th className="hidden md:table-cell">Modified</th>
                <th className="w-10" />
              </tr>
            </thead>
            <tbody>
              {entries.map((e) => (
                <tr key={e.path}>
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
                          {!e.dir && /\.gguf$/i.test(e.name) ? (
                            <MenuItem icon={<Plus />} onSelect={() => onAddModel(e.path)}>
                              Add as model…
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
    </div>
  );
}
