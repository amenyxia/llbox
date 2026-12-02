import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Boxes, Download, FileDown, FileUp, FolderOpen, Plus, Search, Share2, Upload } from "lucide-react";
import { apiUrl } from "@/lib/api";
import { usePref } from "@/lib/prefs";
import { useCan } from "@/lib/auth";
import { useInstalls, useInstances, useModels } from "@/lib/queries";
import type { Model } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { cn } from "@/lib/utils";
import { AddModelDialog } from "./add-dialog";
import { LoadButton, StateBadge, runOf } from "./common";
import { ImportDialog } from "./import-dialog";
import { LibraryCard, SaveExportDialog } from "./library";
import { ImportFlow } from "../shared/import-flow";

type Group = "family" | "install" | "none";

function Segmented({ value, onChange }: { value: Group; onChange: (g: Group) => void }) {
  const opts: { v: Group; label: string }[] = [
    { v: "family", label: "By family" },
    { v: "install", label: "By engine" },
    { v: "none", label: "Flat" },
  ];
  return (
    <div role="group" aria-label="Group models" className="inline-flex rounded-lg border border-line bg-surface p-0.5">
      {opts.map((o) => (
        <button
          key={o.v}
          type="button"
          aria-pressed={value === o.v}
          onClick={() => onChange(o.v)}
          className={cn("h-7 rounded-md px-2.5 text-[13px] font-medium transition-colors", value === o.v ? "bg-raised text-fg" : "text-muted hover:text-fg")}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

function ModelRow({ m, showInstall }: { m: Model; showInstall: boolean }) {
  const { data: instances } = useInstances();
  const { data: installs } = useInstalls();
  const run = runOf(instances, m.id);
  const noEngine = !!installs && !installs.some((i) => i.id === m.install_id);
  const nFiles = m.files.length;
  const vision = m.files.some((f) => f.role === "mmproj");
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-line px-4 py-3 first:border-t-0">
      <div className="min-w-0 flex-1 basis-56">
        <Link to="/models/$id" params={{ id: m.id }} className="block truncate font-medium hover:text-accent">
          {m.name}
        </Link>
        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted">
          {m.name !== m.id ? <span className="font-mono">{m.id}</span> : null}
          <span>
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
      <StateBadge state={run.state} />
      <LoadButton modelId={m.id} />
    </div>
  );
}

export function ModelsPage() {
  const models = useModels();
  const installs = useInstalls();
  const canEdit = useCan("models.edit");
  const [q, setQ] = useState("");
  const [saved, setGroup] = usePref<string>("models.group", "family");
  const group: Group = saved === "install" || saved === "none" ? saved : "family";
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [fromLibrary, setFromLibrary] = useState<{ name: string; text: string } | null>(null);
  const [saving, setSaving] = useState<{ id: string; name: string } | null>(null);
  const [importingShared, setImportingShared] = useState(false);

  const runners = (installs.data ?? []).filter((i) => i.kind === "runner");
  const groups = useMemo(() => {
    const needle = q.trim().toLowerCase();
    const list = (models.data ?? []).filter(
      (m) => !needle || [m.id, m.name, m.family, m.install_id, ...m.tags].some((s) => s.toLowerCase().includes(needle)),
    );
    const map = new Map<string, Model[]>();
    for (const m of list) {
      const k = group === "family" ? m.family || "Other" : group === "install" ? m.install_id : "";
      map.set(k, [...(map.get(k) ?? []), m]);
    }
    return { total: list.length, entries: [...map.entries()].sort((a, b) => a[0].localeCompare(b[0])) };
  }, [models.data, q, group]);

  return (
    <div>
      <PageHeader
        title="Models"
        description="The models you can load and chat with. Loaded models use memory; stopped ones are loaded automatically when something asks for them."
        actions={
          canEdit ? (
            <>
              <Menu>
                <MenuTrigger asChild>
                  <Button variant="outline">
                    <FileDown /> Import / export
                  </Button>
                </MenuTrigger>
                <MenuContent>
                  <MenuItem icon={<FileUp />} onSelect={() => { setFromLibrary(null); setImporting(true); }}>
                    Import models.ini…
                  </MenuItem>
                  <MenuItem icon={<Share2 />} onSelect={() => setImportingShared(true)}>
                    Import shared models…
                  </MenuItem>
                  {runners.length ? <MenuSeparator /> : null}
                  {runners.length ? <MenuLabel>Export models.ini</MenuLabel> : null}
                  {runners.map((r) => (
                    <MenuItem key={r.id} icon={<Download />} onSelect={() => window.open(apiUrl(`/installs/${encodeURIComponent(r.id)}/models.ini`), "_self")}>
                      {r.name}
                    </MenuItem>
                  ))}
                  {runners.length ? <MenuLabel>Save to the shared library</MenuLabel> : null}
                  {runners.map((r) => (
                    <MenuItem key={r.id + "-lib"} icon={<Upload />} onSelect={() => setSaving({ id: r.id, name: r.name })}>
                      {r.name}
                    </MenuItem>
                  ))}
                  {runners.length ? <MenuLabel>Export for llama-server (this computer's paths)</MenuLabel> : null}
                  {runners.map((r) => (
                    <MenuItem
                      key={r.id + "-abs"}
                      icon={<Download />}
                      onSelect={() => window.open(apiUrl(`/installs/${encodeURIComponent(r.id)}/models.ini?absolute=1`), "_self")}
                    >
                      {r.name}
                    </MenuItem>
                  ))}
                </MenuContent>
              </Menu>
              <Button variant="primary" onClick={() => setAdding(true)}>
                <Plus /> Add model
              </Button>
            </>
          ) : undefined
        }
      />

      {models.isLoading ? (
        <div className="space-y-3">
          <Skeleton className="h-9 w-72" />
          <Skeleton className="h-40" />
        </div>
      ) : models.isError ? (
        <Card className="p-4 text-[13px] text-bad">Couldn&rsquo;t load models. Try refreshing the page.</Card>
      ) : (models.data ?? []).length === 0 ? (
        <Card>
          <Empty
            icon={<Boxes />}
            title="No models yet"
            action={
              <div className="flex flex-wrap justify-center gap-2">
                <Link
                  to="/files"
                  className="inline-flex h-9 items-center gap-2 rounded-lg bg-accent px-3.5 font-medium text-accent-fg shadow-sm hover:brightness-110 [&_svg]:size-4"
                >
                  <FolderOpen /> Get models in Files &amp; downloads
                </Link>
                {canEdit ? (
                  <Button variant="outline" onClick={() => setAdding(true)}>
                    <Plus /> Add a model you already have
                  </Button>
                ) : null}
              </div>
            }
          >
            A model is a file you download once (usually from Hugging Face). Download one under Files &amp; downloads, then add it here so llbox knows how to run it.
          </Empty>
        </Card>
      ) : (
        <>
          <div className="mb-4 flex flex-wrap items-center gap-3">
            <div className="relative w-full max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
              <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search models…" aria-label="Search models" className="pl-8" />
            </div>
            <Segmented value={group} onChange={setGroup} />
            <span className="text-xs text-muted">{groups.total} model{groups.total === 1 ? "" : "s"}</span>
          </div>
          {groups.total === 0 ? (
            <Card>
              <Empty icon={<Search />} title="No models match your search">
                Try a shorter name, or clear the search box.
              </Empty>
            </Card>
          ) : (
            <div className="space-y-4">
              {groups.entries.map(([name, list]) => (
                <Card key={name || "all"} className="overflow-hidden">
                  {name ? (
                    <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/50 px-4 py-2">
                      <h2 className="text-[13px] font-semibold">{name}</h2>
                      <span className="text-xs text-muted">{list.length}</span>
                    </div>
                  ) : null}
                  {list.map((m) => (
                    <ModelRow key={m.id} m={m} showInstall={group !== "install" && runners.length > 1} />
                  ))}
                </Card>
              ))}
            </div>
          )}
        </>
      )}
      <LibraryCard onImport={(f) => { setFromLibrary(f); setImporting(true); }} />
      <AddModelDialog open={adding} onOpenChange={setAdding} />
      <ImportDialog open={importing} onOpenChange={(o) => { setImporting(o); if (!o) setFromLibrary(null); }} initial={fromLibrary} />
      <SaveExportDialog install={saving} open={!!saving} onOpenChange={(o) => !o && setSaving(null)} />
      <ImportFlow open={importingShared} onOpenChange={setImportingShared} />
    </div>
  );
}
