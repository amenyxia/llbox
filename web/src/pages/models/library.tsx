import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeftRight, Check, ChevronDown, Download, FileUp, Pencil, Share2, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, apiUrl, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstalls, useModels } from "@/lib/queries";
import { timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { CheckedEditor } from "@/components/checked-editor";
import { Confirm, Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuTrigger } from "@/components/ui/menu";
import { Skeleton } from "@/components/ui/misc";
import { Tooltip } from "@/components/ui/tooltip";

/** A models.ini kept in the shared library. */
export type LibraryIni = { name: string; text?: string; models: string[]; warnings?: string[]; updated_by: string; updated_at: number };

const NAME = /^[A-Za-z0-9][A-Za-z0-9 ._()+-]{0,79}$/;
export const nameOk = (s: string) => NAME.test(s) && s === s.trim();

/** Extract model section names ([model-name]) from a models.ini file, ignoring comments and [DEFAULT]. */
export function parseIniSections(content: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const rawLine of content.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#") || line.startsWith(";")) continue;
    if (!line.startsWith("[")) continue;
    const end = line.indexOf("]");
    if (end <= 1) continue;
    const name = line.slice(1, end).trim();
    if (!name || name.toUpperCase() === "DEFAULT" || name === "*" || name.startsWith("family.")) continue;
    if (!seen.has(name)) {
      seen.add(name);
      out.push(name);
    }
  }
  return out;
}

export type ActivateIniResult = {
  active: string;
  install_id: string;
  report: { created: string[]; updated: string[]; warnings: string[]; needs_download?: string[] };
};

export function useLibraryIni() {
  return useQuery({
    queryKey: ["library", "ini"],
    queryFn: async () => (await api.get<{ files: LibraryIni[] }>("/library/ini")).files,
    staleTime: 30_000,
    retry: false,
  });
}

export function useActiveLibraryIni(enabled = true) {
  return useQuery({
    enabled,
    queryKey: ["library", "ini", "active"],
    queryFn: async () => (await api.get<{ active: Record<string, string> }>("/library/ini/active")).active,
    staleTime: 30_000,
    retry: false,
  });
}

export function useActivateLibraryIni() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ name, installId, replace = true }: { name: string; installId: string; replace?: boolean }) =>
      api.post<ActivateIniResult>(`/library/ini/${seg(name)}/activate`, { install_id: installId, replace }),
    onSuccess: (res, vars) => {
      const total = res.report.created.length + res.report.updated.length;
      toast.success(`Switched to preset "${vars.name}"`, {
        description: `${total} model${total === 1 ? "" : "s"} active on ${vars.installId}.`,
      });
      void qc.invalidateQueries({ queryKey: ["models"] });
      void qc.invalidateQueries({ queryKey: ["library"] });
    },
    onError: (e) => toast.error("Couldn't switch preset", { description: errorMessage(e) }),
  });
}

function when(ms: number) {
  return timeAgo(new Date(ms).toISOString());
}

/** The files of the shared library, with what to do with each. Hidden while there are none. */
export function LibraryCard({ onImport }: { onImport: (f: { name: string; text: string }) => void }) {
  const q = useLibraryIni();
  const activeQ = useActiveLibraryIni();
  const installs = useInstalls();
  const canEdit = useCan("models.edit");
  const qc = useQueryClient();
  const [open, setOpen] = useState<string | null>(null);
  const [pending, setPending] = useState<{ preset: LibraryIni; installId: string; installName: string } | null>(null);
  const runners = (installs.data ?? []).filter((i) => i.kind === "runner");
  const active = activeQ.data ?? {};
  const activate = useActivateLibraryIni();
  const del = useMutation({
    mutationFn: (name: string) => api.del(`/library/ini/${seg(name)}`),
    onSuccess: () => {
      toast.success("Removed from the shared library");
      void qc.invalidateQueries({ queryKey: ["library"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const pick = useMutation({
    mutationFn: (name: string) => api.get<LibraryIni>(`/library/ini/${seg(name)}`),
    onSuccess: (f) => onImport({ name: f.name, text: f.text ?? "" }),
    onError: (e) => toast.error(errorMessage(e)),
  });

  if (q.isPending) return <Skeleton className="mt-6 h-24" />;
  if (q.isError || !q.data?.length) return null;
  return (
    <section aria-labelledby="shared-ini" className="mt-8 space-y-3">
      <div>
        <h2 id="shared-ini" className="text-[15px] font-semibold">Shared model files</h2>
        <p className="text-[13px] text-muted">
          .ini files kept for all your computers. Activate one as a preset or import it on this computer; change it once and it changes everywhere.
        </p>
      </div>
      <Card variant="panel" className="overflow-hidden">
        {q.data.map((f) => {
          const activeNames = Object.entries(active)
            .filter(([, ini]) => ini === f.name)
            .map(([id]) => runners.find((r) => r.id === id)?.name ?? id);
          const activatingThis = activate.isPending && activate.variables?.name === f.name;
          return (
            <div key={f.name} className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-line px-4 py-3 first:border-t-0">
              <div className="min-w-0 flex-1 basis-56">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="truncate font-medium">{f.name}</p>
                  {activeNames.length > 0 ? (
                    <Badge tone="ok">
                      <Check /> Active{runners.length > 1 ? ` · ${activeNames.join(", ")}` : ""}
                    </Badge>
                  ) : null}
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted">
                  <span>
                    {f.models.length} model{f.models.length === 1 ? "" : "s"}
                    {f.models.length ? `: ${f.models.slice(0, 3).join(", ")}${f.models.length > 3 ? ` and ${f.models.length - 3} more` : ""}` : ""}
                  </span>
                  <span>· {f.updated_by ? `saved by ${f.updated_by}, ` : ""}{when(f.updated_at)}</span>
                  {f.warnings?.length ? (
                    <Tooltip content={f.warnings.join("\n")}><Badge tone="warn">{f.warnings.length} warning{f.warnings.length === 1 ? "" : "s"}</Badge></Tooltip>
                  ) : null}
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-1">
                {canEdit && runners.length === 1 ? (
                  <Button
                    size="sm"
                    variant="secondary"
                    loading={activatingThis}
                    onClick={() => setPending({ preset: f, installId: runners[0].id, installName: runners[0].name })}
                  >
                    <ArrowLeftRight /> Activate
                  </Button>
                ) : canEdit && runners.length > 1 ? (
                  <Menu>
                    <MenuTrigger asChild>
                      <Button size="sm" variant="secondary" loading={activatingThis}>
                        <ArrowLeftRight /> Activate <ChevronDown className="size-3.5 text-muted" />
                      </Button>
                    </MenuTrigger>
                    <MenuContent>
                      <MenuLabel>Activate on engine</MenuLabel>
                      {runners.map((r) => (
                        <MenuItem
                          key={r.id}
                          icon={active[r.id] === f.name ? <Check className="text-ok" /> : undefined}
                          onSelect={() => setPending({ preset: f, installId: r.id, installName: r.name })}
                        >
                          {r.name}
                        </MenuItem>
                      ))}
                    </MenuContent>
                  </Menu>
                ) : null}
                {canEdit ? (
                  <Button size="sm" variant="outline" loading={pick.isPending && pick.variables === f.name} onClick={() => pick.mutate(f.name)}>
                    <FileUp /> Import on this computer
                  </Button>
                ) : null}
                <Button size="icon-sm" variant="ghost" aria-label={`${canEdit ? "Edit" : "View"} ${f.name}`} onClick={() => setOpen(f.name)}>
                  <Pencil />
                </Button>
                <a
                  href={apiUrl(`/library/ini/${seg(f.name)}?download=1`)}
                  aria-label={`Download ${f.name}`}
                  className="inline-flex size-8 items-center justify-center rounded-lg text-muted transition-colors hover:bg-raised hover:text-fg [&_svg]:size-4"
                >
                  <Download />
                </a>
                {canEdit ? (
                  <Confirm
                    trigger={<Button size="icon-sm" variant="ghost" aria-label={`Remove ${f.name} from the shared library`}><Trash2 /></Button>}
                    danger
                    title={`Remove ${f.name}?`}
                    description="It's removed from the shared library on all your computers. Models already imported from it stay."
                    confirmLabel="Remove"
                    onConfirm={() => del.mutateAsync(f.name).catch(() => undefined)}
                  />
                ) : null}
              </div>
            </div>
          );
        })}
      </Card>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)}>{open ? <EditDialog name={open} onClose={() => setOpen(null)} /> : null}</Dialog>
      <Dialog open={!!pending} onOpenChange={(o) => !o && setPending(null)}>
        {pending ? (
          <ActivatePresetDialog
            preset={pending.preset}
            installId={pending.installId}
            installName={pending.installName}
            activate={activate}
            onClose={() => setPending(null)}
          />
        ) : null}
      </Dialog>
    </section>
  );
}

function ActivatePresetDialog({
  preset,
  installId,
  installName,
  activate,
  onClose,
}: {
  preset: LibraryIni;
  installId: string;
  installName: string;
  activate: ReturnType<typeof useActivateLibraryIni>;
  onClose: () => void;
}) {
  const models = useModels();
  const iniQ = useQuery({
    queryKey: ["library", "ini", preset.name],
    queryFn: () => api.get<LibraryIni>(`/library/ini/${seg(preset.name)}`),
    staleTime: 30_000,
  });

  const sections = useMemo(() => {
    if (iniQ.data?.text != null) return parseIniSections(iniQ.data.text);
    return preset.models;
  }, [iniQ.data?.text, preset.models]);

  const diff = useMemo(() => {
    const engineModels = (models.data ?? []).filter((m) => m.install_id === installId);
    const existingIds = new Set(engineModels.map((m) => m.id));
    const sectionSet = new Set(sections);
    const added = sections.filter((id) => !existingIds.has(id));
    const updated = sections.filter((id) => existingIds.has(id));
    const unchanged = engineModels.filter((m) => !sectionSet.has(m.id)).map((m) => m.id);
    return { added, updated, unchanged };
  }, [models.data, installId, sections]);

  const warnings = iniQ.data?.warnings ?? preset.warnings ?? [];

  return (
    <DialogContent
      title={`Activate "${preset.name}"`}
      description={`Preview changes to configured models on ${installName} before applying.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={activate.isPending}>
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={activate.isPending}
            disabled={iniQ.isLoading || models.isLoading}
            onClick={() => activate.mutate({ name: preset.name, installId }, { onSuccess: onClose })}
          >
            <ArrowLeftRight /> Activate preset
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        {iniQ.isLoading || models.isLoading ? (
          <Skeleton className="h-32" />
        ) : iniQ.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(iniQ.error)}</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-4 border-b border-line pb-2.5 font-mono text-xs tabular">
              <span className="text-ok">+ {diff.added.length} added</span>
              <span className="text-accent">~ {diff.updated.length} updated</span>
              <span className="text-muted">= {diff.unchanged.length} unchanged</span>
            </div>
            <div className="max-h-60 divide-y divide-line overflow-y-auto rounded-[3px] border border-line font-mono text-xs">
              {diff.added.map((id) => (
                <div key={`+${id}`} className="flex items-center gap-2 px-3 py-1.5 text-ok">
                  <span className="w-3 shrink-0">+</span>
                  <span className="min-w-0 flex-1 truncate">{id}</span>
                  <span className="text-[11px]">new</span>
                </div>
              ))}
              {diff.updated.map((id) => (
                <div key={`~${id}`} className="flex items-center gap-2 px-3 py-1.5 text-accent">
                  <span className="w-3 shrink-0">~</span>
                  <span className="min-w-0 flex-1 truncate">{id}</span>
                  <span className="text-[11px]">update</span>
                </div>
              ))}
              {diff.unchanged.length > 0 ? (
                <div className="flex items-center gap-2 px-3 py-1.5 text-muted">
                  <span className="w-3 shrink-0">=</span>
                  <span className="min-w-0 flex-1 truncate tabular">
                    {diff.unchanged.length} existing model{diff.unchanged.length === 1 ? "" : "s"} unchanged
                  </span>
                </div>
              ) : null}
              {diff.added.length === 0 && diff.updated.length === 0 && diff.unchanged.length === 0 ? (
                <div className="px-3 py-2 text-muted">No model sections found in this preset.</div>
              ) : null}
            </div>
            {warnings.length > 0 ? (
              <div className="rounded-[3px] bg-warn-soft px-3 py-2 text-xs text-warn">
                {warnings.join(" · ")}
              </div>
            ) : null}
          </>
        )}
      </div>
    </DialogContent>
  );
}

function EditDialog({ name, onClose }: { name: string; onClose: () => void }) {
  const canEdit = useCan("models.edit");
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["library", "ini", name], queryFn: () => api.get<LibraryIni>(`/library/ini/${seg(name)}`), staleTime: 0 });
  const [text, setText] = useState("");
  const [ready, setReady] = useState(false);
  useEffect(() => {
    if (q.data && !ready) {
      setText(q.data.text ?? "");
      setReady(true);
    }
  }, [q.data, ready]);
  const save = useMutation({
    mutationFn: () => api.put(`/library/ini/${seg(name)}`, { text }),
    onSuccess: () => {
      toast.success("Saved", { description: "It's now changed on all your computers." });
      void qc.invalidateQueries({ queryKey: ["library"] });
      onClose();
    },
  });
  return (
    <DialogContent
      wide
      title={name}
      description={canEdit ? "Saved for all your computers. Models already imported from it don't change until you import it again." : "Kept for all your computers."}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>{canEdit ? "Cancel" : "Close"}</Button>
          {canEdit ? (
            <Button variant="primary" loading={save.isPending} disabled={!ready || text === (q.data?.text ?? "")} onClick={() => save.mutate()}>
              Save
            </Button>
          ) : null}
        </>
      }
    >
      <div className="space-y-3">
        {q.isError ? (
          <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : !ready ? (
          <Skeleton className="h-60" />
        ) : (
          <CheckedEditor kind="ini" language="text" value={text} onChange={setText} readOnly={!canEdit} minHeight={260} />
        )}
        {save.isError ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(save.error)}</p> : null}
      </div>
    </DialogContent>
  );
}

/** Save this computer's models for one engine into the shared library (as a portable models.ini). */
export function SaveExportDialog({ install, open, onOpenChange }: { install: { id: string; name: string } | null; open: boolean; onOpenChange: (o: boolean) => void }) {
  return <Dialog open={open} onOpenChange={onOpenChange}>{open && install ? <SaveBody install={install} onClose={() => onOpenChange(false)} /> : null}</Dialog>;
}

function SaveBody({ install, onClose }: { install: { id: string; name: string }; onClose: () => void }) {
  const qc = useQueryClient();
  const library = useLibraryIni();
  const [name, setName] = useState(`${install.name} models`.replace(/[^A-Za-z0-9 ._()+-]/g, "").slice(0, 80).trim() || "models");
  const taken = (library.data ?? []).some((f) => f.name === name);
  const save = useMutation({
    mutationFn: async () => {
      const text = await api.text(`/installs/${seg(install.id)}/models.ini`);
      return api.put(`/library/ini/${seg(name)}`, { text });
    },
    onSuccess: () => {
      toast.success("Saved to the shared library", { description: "Your other computers can import it from the Models page." });
      void qc.invalidateQueries({ queryKey: ["library"] });
      onClose();
    },
  });
  return (
    <DialogContent
      title="Save to the shared library"
      description={`This computer's models for ${install.name} (their settings, with file paths that work on any computer). The model files themselves aren't included.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" loading={save.isPending} disabled={!nameOk(name)} onClick={() => save.mutate()}>
            <Share2 /> Save
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Field
          label="Name in the library"
          htmlFor="save-ini-name"
          error={nameOk(name) ? undefined : "Use letters, digits, spaces and . _ - ( ) +"}
          help={taken ? "There's already a file with this name. Saving replaces it." : undefined}
        >
          <Input id="save-ini-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={80} autoComplete="off" />
        </Field>
        {save.isError ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(save.error)}</p> : null}
      </div>
    </DialogContent>
  );
}
