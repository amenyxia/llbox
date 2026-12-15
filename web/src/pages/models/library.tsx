import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeftRight, Check, ChevronDown, Copy, Download, FileUp, Layers, MoreHorizontal, Pencil, Plus, Share2, Square, TextCursorInput, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, apiUrl, errorMessage, getTarget, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useComputers } from "@/lib/managed";
import { useInstalls, useModels } from "@/lib/queries";
import { timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { CheckedEditor } from "@/components/checked-editor";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { Tooltip } from "@/components/ui/tooltip";

/** A models.ini kept in the shared library. */
export type LibraryIni = { name: string; text?: string; models: string[]; runner?: string; node_id?: string; warnings?: string[]; updated_by: string; updated_at: number };

const ANY_RUNNER = "__any__";

type PresetSort = "engine" | "name" | "updated";

const PRESET_SORT_OPTIONS = [
  { value: "engine", label: "Sort: By engine" },
  { value: "name", label: "Sort: Name" },
  { value: "updated", label: "Sort: Recently updated" },
];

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
    if (!name || name.toUpperCase() === "DEFAULT" || name === "*" || name.startsWith("tag.")) continue;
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

export function useLibraryIni(enabled = true) {
  return useQuery({
    enabled,
    queryKey: ["library", "ini"],
    queryFn: async () => (await api.get<{ files: LibraryIni[]; total?: number }>("/library/ini")).files,
    staleTime: 30_000,
    retry: false,
  });
}

function useLibraryIniList(enabled = true, all = false) {
  return useQuery({
    enabled,
    queryKey: ["library", "ini", all ? "all" : "local"],
    queryFn: async () => api.get<{ files: LibraryIni[]; total?: number }>(all ? "/library/ini?all=1" : "/library/ini"),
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

export function useDeactivateLibraryIni() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ installId }: { installId: string }) =>
      api.post<{ ok?: boolean }>("/library/ini/deactivate", { install_id: installId }),
    onSuccess: (_res, vars) => {
      toast.success(`Deactivated preset on ${vars.installId}`);
      void qc.invalidateQueries({ queryKey: ["library"] });
      void qc.invalidateQueries({ queryKey: ["models"] });
    },
    onError: (e) => toast.error("Couldn't deactivate preset", { description: errorMessage(e) }),
  });
}

function when(ms: number) {
  return timeAgo(new Date(ms).toISOString());
}

function suggestCopyName(source: string, existing: string[]): string {
  const taken = new Set(existing);
  const baseSuffix = " copy";
  const base = `${source.slice(0, 80 - baseSuffix.length)}${baseSuffix}`.trim();
  if (nameOk(base) && !taken.has(base)) return base;
  for (let i = 2; i < 100; i++) {
    const suffix = ` copy ${i}`;
    const candidate = `${source.slice(0, 80 - suffix.length)}${suffix}`.trim();
    if (nameOk(candidate) && !taken.has(candidate)) return candidate;
  }
  return "";
}

/** Top-level Presets workspace: manage shared models.ini presets and activate them on engines. */
export function LibraryCard({
  onImport,
  onEdit,
}: {
  onImport: (f: { name: string; text: string }) => void;
  onEdit?: (name: string) => void;
}) {
  const canRead = useCan("models.read");
  const [showAllPresets, setShowAllPresets] = useState(false);
  const q = useLibraryIniList(canRead, showAllPresets);
  const { self, linked } = useComputers();
  const activeQ = useActiveLibraryIni(canRead);
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(canInstalls);
  const canEdit = useCan("models.edit");
  const qc = useQueryClient();
  const [sortBy, setSortBy] = useState<PresetSort>("engine");
  const [creating, setCreating] = useState(false);
  const [open, setOpen] = useState<string | null>(null);
  const [duplicating, setDuplicating] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);
  const [expandedWarnings, setExpandedWarnings] = useState<Set<string>>(() => new Set());
  const [pending, setPending] = useState<{
    preset: LibraryIni;
    installId: string;
    installName: string;
    mode: "activate" | "switch";
  } | null>(null);
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);
  const active = activeQ.data ?? {};
  const managedNodeId = getTarget() || self?.id;
  const allFiles = q.data?.files ?? [];
  const totalCount = q.data?.total ?? allFiles.length;
  const existingNames = useMemo(() => allFiles.map((f) => f.name), [allFiles]);
  const nodeNameMap = useMemo(() => {
    const map = new Map<string, string>();
    if (self) map.set(self.id, self.name);
    for (const c of linked) map.set(c.id, c.name);
    return map;
  }, [self, linked]);
  const activate = useActivateLibraryIni();
  const deactivate = useDeactivateLibraryIni();
  const del = useMutation({
    mutationFn: (name: string) => api.del(`/library/ini/${seg(name)}`),
    onSuccess: () => {
      toast.success("Deleted preset");
      void qc.invalidateQueries({ queryKey: ["library"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const pick = useMutation({
    mutationFn: (name: string) => api.get<LibraryIni>(`/library/ini/${seg(name)}`),
    onSuccess: (f) => onImport({ name: f.name, text: f.text ?? "" }),
    onError: (e) => toast.error(errorMessage(e)),
  });

  const runnerNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of runners) map.set(r.id, r.name);
    return map;
  }, [runners]);

  const activePresetNames = useMemo(
    () => new Set(Object.values(active).filter(Boolean)),
    [active],
  );

  const visibleFiles = useMemo(() => {
    if (showAllPresets || !installs.data) return allFiles;
    return allFiles.filter((f) => !f.runner || runnerNameMap.has(f.runner) || activePresetNames.has(f.name));
  }, [allFiles, showAllPresets, installs.data, runnerNameMap, activePresetNames]);
  const hiddenCount = Math.max(0, totalCount - visibleFiles.length);

  const engineGroups = useMemo(() => {
    const byRunner = new Map<string, LibraryIni[]>();
    for (const f of visibleFiles) {
      const key = f.runner || "";
      const list = byRunner.get(key);
      if (list) list.push(f);
      else byRunner.set(key, [f]);
    }
    return [...byRunner.entries()]
      .map(([runnerKey, items]) => ({
        key: runnerKey,
        label: runnerKey ? (runnerNameMap.get(runnerKey) ?? runnerKey) : "Unassigned",
        items: [...items].sort((a, b) => a.name.localeCompare(b.name)),
      }))
      .sort((a, b) => {
        if (a.key === "" && b.key !== "") return 1;
        if (a.key !== "" && b.key === "") return -1;
        return a.label.localeCompare(b.label) || a.key.localeCompare(b.key);
      });
  }, [visibleFiles, runnerNameMap]);

  const flatSorted = useMemo(() => {
    const files = [...visibleFiles];
    if (sortBy === "updated") {
      return files.sort((a, b) => b.updated_at - a.updated_at || a.name.localeCompare(b.name));
    }
    return files.sort((a, b) => a.name.localeCompare(b.name));
  }, [visibleFiles, sortBy]);

  const renamingPreset = useMemo(
    () => (renaming ? allFiles.find((f) => f.name === renaming) : undefined),
    [allFiles, renaming],
  );
  const duplicatingPreset = useMemo(
    () => (duplicating ? allFiles.find((f) => f.name === duplicating) : undefined),
    [allFiles, duplicating],
  );

  const renderPresetRow = (f: LibraryIni, hideRunnerBadge = false) => {
    const activeInstallIds = Object.entries(active)
      .filter(([, ini]) => ini === f.name)
      .map(([id]) => id);
    const activeNames = activeInstallIds.map((id) => runnerNameMap.get(id) ?? id);
    const preferredRunner = f.runner
      ? runners.find((r) => r.id === f.runner)
      : runners.length === 1
        ? runners[0]
        : undefined;
    const isActive = preferredRunner
      ? active[preferredRunner.id] === f.name
      : activeInstallIds.length > 0;
    const runnerLabel = f.runner ? (runnerNameMap.get(f.runner) ?? f.runner) : undefined;
    const showRunnerBadge = !hideRunnerBadge && !!f.runner && !activeInstallIds.includes(f.runner);
    const activatingThis = activate.isPending && activate.variables?.name === f.name;
    const deactivatingThis =
      deactivate.isPending && activeInstallIds.includes(deactivate.variables?.installId ?? "");
    const warningsOpen = expandedWarnings.has(f.name);

    return (
      <div key={f.name} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 transition-colors hover:bg-raised/35">
        <div className="min-w-0 flex-1 basis-56">
          <div className="flex flex-wrap items-center gap-2">
            <p className="truncate font-medium">{f.name}</p>
            {activeNames.length > 0 ? (
              <Badge tone="ok" className="max-w-full">
                <Check /> <span className="truncate">Active · {activeNames.join(", ")}</span>
              </Badge>
            ) : null}
            {showRunnerBadge && runnerLabel ? <Badge>{runnerLabel}</Badge> : null}
            {showAllPresets && f.node_id && (!managedNodeId || f.node_id !== managedNodeId) ? (
              <Badge tone="neutral">{nodeNameMap.get(f.node_id) ?? f.node_id}</Badge>
            ) : null}
          </div>
          <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted">
            <span className="min-w-0 break-words tabular">
              {f.models.length} model{f.models.length === 1 ? "" : "s"}
              {f.models.length ? `: ${f.models.slice(0, 3).join(", ")}${f.models.length > 3 ? ` and ${f.models.length - 3} more` : ""}` : ""}
            </span>
            <span>· {f.updated_by ? `saved by ${f.updated_by}, ` : ""}{when(f.updated_at)}</span>
            {f.warnings?.length ? (
              <Tooltip content={f.warnings.join("\n")}>
                <button
                  type="button"
                  aria-expanded={warningsOpen}
                  onClick={() =>
                    setExpandedWarnings((prev) => {
                      const next = new Set(prev);
                      if (next.has(f.name)) next.delete(f.name);
                      else next.add(f.name);
                      return next;
                    })
                  }
                  className="inline-flex cursor-pointer rounded-[2px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/30"
                >
                  <Badge tone="warn">
                    {f.warnings.length} warning{f.warnings.length === 1 ? "" : "s"}
                  </Badge>
                </button>
              </Tooltip>
            ) : null}
          </div>
          {f.warnings?.length && warningsOpen ? (
            <ul className="mt-2 space-y-1 rounded-[3px] border border-warn/30 bg-warn-soft px-2.5 py-2 text-xs text-warn">
              {f.warnings.map((w, idx) => (
                <li key={idx} className="break-words">{w}</li>
              ))}
            </ul>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-1">
          {canEdit && isActive ? (
            activeInstallIds.length === 1 ? (
              <Button
                size="sm"
                variant="outline"
                loading={deactivatingThis}
                onClick={() => deactivate.mutate({ installId: activeInstallIds[0] })}
              >
                <Square /> Deactivate
              </Button>
            ) : (
              <Menu>
                <MenuTrigger asChild>
                  <Button size="sm" variant="outline" loading={deactivatingThis}>
                    <Square /> Deactivate <ChevronDown className="size-3.5 text-muted" />
                  </Button>
                </MenuTrigger>
                <MenuContent>
                  <MenuLabel>Deactivate {f.name} on</MenuLabel>
                  {activeInstallIds.map((id) => (
                    <MenuItem key={id} onSelect={() => deactivate.mutate({ installId: id })}>
                      {runnerNameMap.get(id) ?? id}
                    </MenuItem>
                  ))}
                </MenuContent>
              </Menu>
            )
          ) : canEdit && preferredRunner ? (
            (() => {
              const engineHasActive = Boolean(active[preferredRunner.id]);
              const label = engineHasActive ? "Switch" : "Activate";
              return (
                <Button
                  size="sm"
                  variant="secondary"
                  loading={activatingThis}
                  onClick={() =>
                    setPending({
                      preset: f,
                      installId: preferredRunner.id,
                      installName: preferredRunner.name,
                      mode: engineHasActive ? "switch" : "activate",
                    })
                  }
                >
                  <ArrowLeftRight /> {label}
                </Button>
              );
            })()
          ) : canEdit && !preferredRunner && runners.length > 0 ? (
            (() => {
              const anyEngineHasActive = runners.some((r) => Boolean(active[r.id]));
              const label = anyEngineHasActive ? "Switch" : "Activate";
              return (
                <Menu>
                  <MenuTrigger asChild>
                    <Button size="sm" variant="secondary" loading={activatingThis}>
                      <ArrowLeftRight /> {label} <ChevronDown className="size-3.5 text-muted" />
                    </Button>
                  </MenuTrigger>
                  <MenuContent>
                    <MenuLabel>{label} {f.name} on</MenuLabel>
                    {runners.map((r) => (
                      <MenuItem
                        key={r.id}
                        onSelect={() =>
                          setPending({
                            preset: f,
                            installId: r.id,
                            installName: r.name,
                            mode: active[r.id] ? "switch" : "activate",
                          })
                        }
                      >
                        {`${r.name} (${active[r.id] ? "switch" : "activate"})`}
                      </MenuItem>
                    ))}
                  </MenuContent>
                </Menu>
              );
            })()
          ) : null}
          <Button
            size="sm"
            variant="outline"
            aria-label={`${canEdit ? "Edit" : "View"} ${f.name}`}
            onClick={() => (onEdit ? onEdit(f.name) : setOpen(f.name))}
          >
            <Pencil /> {canEdit ? "Edit" : "View"}
          </Button>
          <Menu>
            <MenuTrigger asChild>
              <Button size="icon-sm" variant="ghost" aria-label={`More actions for ${f.name}`}>
                <MoreHorizontal />
              </Button>
            </MenuTrigger>
            <MenuContent>
              {canEdit ? (
                <>
                  <MenuItem icon={<Copy />} onSelect={() => setDuplicating(f.name)}>
                    Duplicate
                  </MenuItem>
                  <MenuItem icon={<TextCursorInput />} onSelect={() => setRenaming(f.name)}>
                    Rename
                  </MenuItem>
                  <MenuItem
                    icon={<FileUp />}
                    disabled={pick.isPending && pick.variables === f.name}
                    onSelect={() => pick.mutate(f.name)}
                  >
                    Import on this computer
                  </MenuItem>
                </>
              ) : null}
              <MenuItem
                icon={<Download />}
                onSelect={() => window.open(apiUrl(`/library/ini/${seg(f.name)}?download=1`), "_self")}
              >
                Download .ini
              </MenuItem>
              {canEdit ? (
                <>
                  <MenuSeparator />
                  <MenuItem danger icon={<Trash2 />} onSelect={() => setDeleting(f.name)}>
                    Delete
                  </MenuItem>
                </>
              ) : null}
            </MenuContent>
          </Menu>
        </div>
      </div>
    );
  };

  return (
    <section aria-labelledby="shared-ini" className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="shared-ini" className="text-[15px] font-semibold tracking-[-0.01em]">
            Presets
          </h2>
          <p className="mt-0.5 text-[13px] text-muted">
            Named <code className="text-fg">.ini</code> presets synced across your computers. Create from scratch or snapshot a live engine, edit with validation, and activate in one click.
          </p>
        </div>
        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          {hiddenCount > 0 || showAllPresets ? (
            <Button
              size="sm"
              variant={showAllPresets ? "primary" : "outline"}
              aria-pressed={showAllPresets}
              onClick={() => setShowAllPresets((v) => !v)}
            >
              {showAllPresets ? "This computer only" : `All presets (${totalCount})`}
            </Button>
          ) : null}
          <div className="w-full sm:w-48">
            <Select
              aria-label="Sort presets"
              value={sortBy}
              onChange={(v) => setSortBy(v as PresetSort)}
              options={PRESET_SORT_OPTIONS}
              className="h-7 text-[13px]"
            />
          </div>
          {canEdit ? (
            <Button variant="primary" size="sm" onClick={() => setCreating(true)}>
              <Plus /> New preset
            </Button>
          ) : null}
        </div>
      </div>

      {q.isPending ? (
        <Skeleton className="h-36" />
      ) : q.isError ? (
        <Card variant="panel" className="p-4 text-[13px] text-bad">
          Couldn&rsquo;t load presets: {errorMessage(q.error)}
        </Card>
      ) : totalCount === 0 ? (
        <Empty
          icon={<Layers />}
          title="No presets yet"
          action={
            canEdit ? (
              <Button variant="primary" onClick={() => setCreating(true)}>
                <Plus /> New preset
              </Button>
            ) : undefined
          }
        >
          Create a blank <code className="text-fg">.ini</code> preset or snapshot an installed engine&rsquo;s current <code className="text-fg">models.ini</code>.
        </Empty>
      ) : visibleFiles.length === 0 ? (
        <Empty
          icon={<Layers />}
          title="No presets for this computer's engines"
          action={
            <div className="flex flex-wrap justify-center gap-2">
              <Button variant="outline" onClick={() => setShowAllPresets(true)}>
                Show all {totalCount} preset{totalCount === 1 ? "" : "s"}
              </Button>
              {canEdit ? (
                <Button variant="primary" onClick={() => setCreating(true)}>
                  <Plus /> New preset
                </Button>
              ) : null}
            </div>
          }
        >
          {hiddenCount} preset{hiddenCount === 1 ? "" : "s"} belong to other computers or engines that aren&rsquo;t currently installed here.
        </Empty>
      ) : sortBy === "engine" ? (
        <div className="space-y-4">
          {engineGroups.map((group) => (
            <Card variant="panel" key={group.key || "__unassigned__"} className="overflow-hidden">
              <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/45 px-4 py-2">
                <h3 className="text-[13px] font-semibold">{group.label}</h3>
                <span className="font-mono text-xs text-muted tabular">{group.items.length}</span>
              </div>
              <div className="divide-y divide-line">
                {group.items.map((f) => renderPresetRow(f, true))}
              </div>
            </Card>
          ))}
        </div>
      ) : (
        <Card variant="panel" className="overflow-hidden">
          <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/45 px-4 py-2">
            <span className="text-[13px] font-semibold">Saved presets</span>
            <span className="font-mono text-xs text-muted tabular">{flatSorted.length}</span>
          </div>
          <div className="divide-y divide-line">
            {flatSorted.map((f) => renderPresetRow(f, false))}
          </div>
        </Card>
      )}

      <Dialog open={creating} onOpenChange={setCreating}>
        {creating ? <NewPresetDialog existingNames={existingNames} onClose={() => setCreating(false)} /> : null}
      </Dialog>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)}>
        {open ? <EditDialog name={open} onClose={() => setOpen(null)} /> : null}
      </Dialog>
      <Dialog open={!!duplicating} onOpenChange={(o) => !o && setDuplicating(null)}>
        {duplicating ? (
          <DuplicateDialog
            sourceName={duplicating}
            sourceRunner={duplicatingPreset?.runner}
            existingNames={existingNames}
            onClose={() => setDuplicating(null)}
          />
        ) : null}
      </Dialog>
      <Dialog open={!!renaming} onOpenChange={(o) => !o && setRenaming(null)}>
        {renaming ? (
          <RenameDialog
            sourceName={renaming}
            sourceRunner={renamingPreset?.runner}
            existingNames={existingNames}
            onClose={() => setRenaming(null)}
          />
        ) : null}
      </Dialog>
      <Dialog open={!!deleting} onOpenChange={(o) => !o && !del.isPending && setDeleting(null)}>
        {deleting ? (
          <DialogContent
            title={`Delete ${deleting}?`}
            description="It's removed from this computer. Models already imported from it stay."
            footer={
              <>
                <Button variant="ghost" onClick={() => setDeleting(null)} disabled={del.isPending}>
                  Cancel
                </Button>
                <Button
                  variant="danger"
                  loading={del.isPending}
                  onClick={() => del.mutate(deleting, { onSuccess: () => setDeleting(null) })}
                >
                  Delete
                </Button>
              </>
            }
          />
        ) : null}
      </Dialog>
      <Dialog open={!!pending} onOpenChange={(o) => !o && setPending(null)}>
        {pending ? (
          <ActivatePresetDialog
            preset={pending.preset}
            installId={pending.installId}
            installName={pending.installName}
            mode={pending.mode}
            activate={activate}
            onClose={() => setPending(null)}
          />
        ) : null}
      </Dialog>
    </section>
  );
}

const STARTER_OPTIONS = [
  { value: "blank", label: "Blank ([*])" },
  { value: "engine", label: "From live engine" },
] as const;

function NewPresetDialog({ existingNames, onClose }: { existingNames: string[]; onClose: () => void }) {
  const qc = useQueryClient();
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(canInstalls);
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);
  const [name, setName] = useState("");
  const [source, setSource] = useState<"blank" | "engine">("blank");
  const [runnerId, setRunnerId] = useState("");
  const [targetRunnerId, setTargetRunnerId] = useState<string | null>(null);
  const effectiveSourceRunner = runnerId && runners.some((r) => r.id === runnerId) ? runnerId : (runners[0]?.id ?? "");
  const selectedRunner =
    targetRunnerId === null
      ? (runners[0]?.id ?? "")
      : targetRunnerId && runners.some((r) => r.id === targetRunnerId)
        ? targetRunnerId
        : "";
  const [text, setText] = useState("[*]\n");
  const [broken, setBroken] = useState(false);

  const seedQ = useQuery({
    queryKey: ["library", "ini", "seed", effectiveSourceRunner],
    enabled: source === "engine" && !!effectiveSourceRunner,
    queryFn: () => api.text(`/installs/${seg(effectiveSourceRunner)}/models.ini`),
    staleTime: 0,
  });

  useEffect(() => {
    if (source === "engine" && seedQ.data !== undefined) {
      setText(seedQ.data);
    }
  }, [source, seedQ.data, seedQ.dataUpdatedAt]);

  const trimmed = name.trim();
  const validName = nameOk(trimmed);
  const taken = existingNames.includes(trimmed);
  const nameError =
    name.length > 0 && !validName
      ? "Use letters, digits, spaces and . _ - ( ) +"
      : taken
        ? "There's already a preset with this name."
        : undefined;

  const create = useMutation({
    mutationFn: () => api.post<LibraryIni>("/library/ini", { name: trimmed, text, runner: selectedRunner }),
    onSuccess: () => {
      toast.success(`Created preset "${trimmed}"`);
      void qc.invalidateQueries({ queryKey: ["library"] });
      onClose();
    },
  });

  const canCreate = validName && !taken && !broken && !!text.trim() && !(source === "engine" && seedQ.isPending);

  return (
    <DialogContent
      wide
      title="New preset"
      description="Create a named models.ini preset from a blank starter or snapshot an installed engine's live configuration."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={create.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={create.isPending} disabled={!canCreate} onClick={() => create.mutate()}>
            <Plus /> Create preset
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Preset name" htmlFor="new-preset-name" error={nameError}>
            <Input
              id="new-preset-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="e.g. coding-qwen"
              maxLength={80}
              autoComplete="off"
              autoFocus
            />
          </Field>
          {runners.length > 0 ? (
            <div className="space-y-1.5">
              <div className="text-[13px] font-medium">Starting content</div>
              <div className="flex flex-wrap items-center gap-2">
                <SegmentedControl
                  label="Preset starting content"
                  value={source}
                  onChange={(next) => {
                    setSource(next);
                    if (next === "blank") setText("[*]\n");
                    else if (effectiveSourceRunner) setTargetRunnerId(effectiveSourceRunner);
                  }}
                  options={STARTER_OPTIONS}
                />
              </div>
            </div>
          ) : null}
        </div>

        {source === "engine" && runners.length > 0 ? (
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Source engine" htmlFor="new-preset-source-runner">
              <Select
                id="new-preset-source-runner"
                aria-label="Source engine"
                value={effectiveSourceRunner}
                onChange={(next) => {
                  setRunnerId(next);
                  setTargetRunnerId(next);
                }}
                options={runners.map((r) => ({ value: r.id, label: r.name }))}
              />
            </Field>
            <Field label="Runner" htmlFor="new-preset-runner">
              <Select
                id="new-preset-runner"
                aria-label="Runner"
                value={selectedRunner || ANY_RUNNER}
                onChange={(v) => setTargetRunnerId(v === ANY_RUNNER ? "" : v)}
                options={[
                  ...runners.map((r) => ({ value: r.id, label: r.name })),
                  { value: ANY_RUNNER, label: "Any runner" },
                ]}
              />
            </Field>
          </div>
        ) : (
          <Field label="Runner" htmlFor="new-preset-runner">
            <Select
              id="new-preset-runner"
              aria-label="Runner"
              value={selectedRunner || ANY_RUNNER}
              onChange={(v) => setTargetRunnerId(v === ANY_RUNNER ? "" : v)}
              options={[
                ...runners.map((r) => ({ value: r.id, label: r.name })),
                { value: ANY_RUNNER, label: "Any runner" },
              ]}
            />
          </Field>
        )}

        <div className="space-y-2">
          <p className="text-xs text-muted">
            Include at least one <code className="text-fg">[model-id]</code> section alongside optional <code className="text-fg">[*]</code> defaults{" "}
            or <code className="text-fg">[tag.*]</code> layers.
          </p>
          {source === "engine" && seedQ.isPending ? (
            <Skeleton className="h-60" />
          ) : source === "engine" && seedQ.isError ? (
            <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">
              Couldn&rsquo;t load live models.ini: {errorMessage(seedQ.error)}
            </p>
          ) : (
            <CheckedEditor
              kind="ini"
              language="text"
              value={text}
              onChange={setText}
              onChecked={setBroken}
              minHeight={240}
              okMessage="Valid models.ini syntax"
            />
          )}
        </div>

        {create.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(create.error)}</p>
        ) : null}
      </div>
    </DialogContent>
  );
}

function DuplicateDialog({
  sourceName,
  sourceRunner,
  existingNames,
  onClose,
}: {
  sourceName: string;
  sourceRunner?: string;
  existingNames: string[];
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [name, setName] = useState(() => suggestCopyName(sourceName, existingNames));
  const iniQ = useQuery({
    queryKey: ["library", "ini", sourceName],
    queryFn: () => api.get<LibraryIni>(`/library/ini/${seg(sourceName)}`),
    staleTime: 30_000,
  });

  const trimmed = name.trim();
  const valid = nameOk(trimmed);
  const taken = existingNames.includes(trimmed);
  const error =
    name.length > 0 && !valid
      ? "Use letters, digits, spaces and . _ - ( ) +"
      : taken
        ? "There's already a preset with this name."
        : undefined;

  const dup = useMutation({
    mutationFn: async () => {
      const src = iniQ.data ?? (await api.get<LibraryIni>(`/library/ini/${seg(sourceName)}`));
      return api.post<LibraryIni>("/library/ini", {
        name: trimmed,
        text: src.text ?? "",
        runner: src.runner ?? sourceRunner ?? "",
      });
    },
    onSuccess: () => {
      toast.success(`Duplicated "${sourceName}" as "${trimmed}"`);
      void qc.invalidateQueries({ queryKey: ["library"] });
      onClose();
    },
  });

  const canSubmit = valid && !taken && !dup.isPending;

  return (
    <DialogContent
      title={`Duplicate "${sourceName}"`}
      description="Create a copy of this .ini preset under a new name."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={dup.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={dup.isPending} disabled={!canSubmit} onClick={() => dup.mutate()}>
            <Copy /> Duplicate
          </Button>
        </>
      }
    >
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (canSubmit) dup.mutate();
        }}
      >
        <Field label="New preset name" htmlFor="duplicate-preset-name" error={error}>
          <Input
            id="duplicate-preset-name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={80}
            autoComplete="off"
            autoFocus
          />
        </Field>
        {dup.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(dup.error)}</p>
        ) : null}
      </form>
    </DialogContent>
  );
}

function RenameDialog({
  sourceName,
  sourceRunner,
  existingNames,
  onClose,
}: {
  sourceName: string;
  sourceRunner?: string;
  existingNames: string[];
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(canInstalls);
  const runners = useMemo(() => (installs.data ?? []).filter((i) => i.kind === "runner"), [installs.data]);
  const [name, setName] = useState(sourceName);
  const [runner, setRunner] = useState(sourceRunner ?? "");
  const trimmed = name.trim();
  const nameUnchanged = trimmed === sourceName;
  const runnerUnchanged = runner === (sourceRunner ?? "");
  const valid = nameOk(trimmed);
  const taken = !nameUnchanged && existingNames.includes(trimmed);
  const error =
    name.length > 0 && !valid
      ? "Use letters, digits, spaces and . _ - ( ) +"
      : taken
        ? "There's already a preset with this name."
        : undefined;

  const rename = useMutation({
    mutationFn: async () => {
      const src = await api.get<LibraryIni>(`/library/ini/${seg(sourceName)}`);
      const nextRunner = runner || (runnerUnchanged ? (src.runner ?? "") : "");
      if (nameUnchanged) {
        await api.put<LibraryIni>(`/library/ini/${seg(sourceName)}`, {
          text: src.text ?? "",
          runner: nextRunner,
        });
        return;
      }
      await api.post<LibraryIni>("/library/ini", {
        name: trimmed,
        text: src.text ?? "",
        runner: nextRunner,
      });
      try {
        await api.del(`/library/ini/${seg(sourceName)}`);
      } catch (err) {
        void qc.invalidateQueries({ queryKey: ["library"] });
        throw err;
      }
    },
    onSuccess: () => {
      toast.success(
        nameUnchanged ? `Updated runner for "${sourceName}"` : `Renamed "${sourceName}" to "${trimmed}"`,
      );
      void qc.invalidateQueries({ queryKey: ["library"] });
      onClose();
    },
  });

  const canSubmit = valid && (!nameUnchanged || !runnerUnchanged) && !taken && !rename.isPending;

  return (
    <DialogContent
      title={`Rename "${sourceName}"`}
      description="Creates the preset under the new name and removes the old one."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={rename.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={rename.isPending} disabled={!canSubmit} onClick={() => rename.mutate()}>
            {nameUnchanged ? "Save" : "Rename"}
          </Button>
        </>
      }
    >
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (canSubmit) rename.mutate();
        }}
      >
        <Field label="New preset name" htmlFor="rename-preset-name" error={error}>
          <Input
            id="rename-preset-name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={80}
            autoComplete="off"
            autoFocus
          />
        </Field>
        {runners.length > 0 ? (
          <Field label="Runner" htmlFor="rename-preset-runner">
            <Select
              id="rename-preset-runner"
              aria-label="Runner"
              value={runner || ANY_RUNNER}
              onChange={(v) => setRunner(v === ANY_RUNNER ? "" : v)}
              options={[
                ...runners.map((r) => ({ value: r.id, label: r.name })),
                { value: ANY_RUNNER, label: "Any runner" },
              ]}
            />
          </Field>
        ) : null}
        {rename.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(rename.error)}</p>
        ) : null}
      </form>
    </DialogContent>
  );
}

function ActivatePresetDialog({
  preset,
  installId,
  installName,
  mode,
  activate,
  onClose,
}: {
  preset: LibraryIni;
  installId: string;
  installName: string;
  mode: "activate" | "switch";
  activate: ReturnType<typeof useActivateLibraryIni>;
  onClose: () => void;
}) {
  const canRead = useCan("models.read");
  const models = useModels(undefined, canRead);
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
  const verb = mode === "switch" ? "Switch" : "Activate";

  return (
    <DialogContent
      title={mode === "switch" ? `Switch to "${preset.name}"` : `Activate "${preset.name}"`}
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
            <ArrowLeftRight /> {verb} preset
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
  const [broken, setBroken] = useState(false);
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
            <Button variant="primary" loading={save.isPending} disabled={!ready || broken || text === (q.data?.text ?? "")} onClick={() => save.mutate()}>
              Save
            </Button>
          ) : null}
        </>
      }
    >
      <div className="space-y-3">
        {q.isError ? (
          <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : !ready ? (
          <Skeleton className="h-60" />
        ) : (
          <CheckedEditor
            kind="ini"
            language="text"
            value={text}
            onChange={setText}
            onChecked={setBroken}
            readOnly={!canEdit}
            minHeight={260}
            okMessage="Valid models.ini syntax"
          />
        )}
        {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(save.error)}</p> : null}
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
      toast.success("Saved preset", { description: "You can switch to or edit it from the Presets tab." });
      void qc.invalidateQueries({ queryKey: ["library"] });
      onClose();
    },
  });
  return (
    <DialogContent
      title="Save as preset"
      description={`Saves this computer's models for ${install.name} as a preset. The model files themselves aren't included.`}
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
        {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(save.error)}</p> : null}
      </div>
    </DialogContent>
  );
}
