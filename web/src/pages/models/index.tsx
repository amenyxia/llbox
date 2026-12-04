import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Boxes, Download, FileDown, FileUp, FolderOpen, MessageSquare, Plus, Search, Share2, Upload } from "lucide-react";
import { apiUrl } from "@/lib/api";
import { usePref } from "@/lib/prefs";
import { useCan } from "@/lib/auth";
import { useInstalls, useInstances, useModels } from "@/lib/queries";
import type { Model } from "@/lib/types";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, Kbd, PageHeader, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Tooltip } from "@/components/ui/tooltip";
import { PromptTester } from "@/components/prompt-tester";
import { AddModelDialog } from "./add-dialog";
import { LoadButton, StateBadge, runOf } from "./common";
import { ImportDialog } from "./import-dialog";
import { LibraryCard, SaveExportDialog } from "./library";
import { ImportFlow } from "../shared/import-flow";

type Group = "family" | "install" | "none";

const GROUP_OPTIONS = [
  { value: "family", label: "By family" },
  { value: "install", label: "By engine" },
  { value: "none", label: "Flat" },
] as const;

function ModelRow({ m, showInstall, onTest }: { m: Model; showInstall: boolean; onTest: (m: Model) => void }) {
  const { data: instances } = useInstances();
  const { data: installs } = useInstalls();
  const canLoad = useCan("models.load");
  const run = runOf(instances, m.id);
  const noEngine = !!installs && !installs.some((i) => i.id === m.install_id);
  const nFiles = m.files.length;
  const vision = m.files.some((f) => f.role === "mmproj");
  const active = run.state !== "stopped";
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
      <StatusDot tone={dotTone} pulse={run.state === "loading"} />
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
      <div className="flex items-center gap-1.5">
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
  const models = useModels();
  const installs = useInstalls();
  const canEdit = useCan("models.edit");
  const [q, setQ] = useState("");
  const searchRef = useRef<HTMLInputElement>(null);
  const [saved, setGroup] = usePref<string>("models.group", "family");
  const group: Group = saved === "install" || saved === "none" ? saved : "family";
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [fromLibrary, setFromLibrary] = useState<{ name: string; text: string } | null>(null);
  const [saving, setSaving] = useState<{ id: string; name: string } | null>(null);
  const [importingShared, setImportingShared] = useState(false);
  const [testing, setTesting] = useState<Model | null>(null);

  // Press `/` anywhere outside an input to focus model search.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "/" || e.metaKey || e.ctrlKey || e.altKey) return;
      const tag = (e.target as HTMLElement | null)?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || (e.target as HTMLElement | null)?.isContentEditable) return;
      e.preventDefault();
      searchRef.current?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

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
        description="Configure, load, and test models. Unloaded models start on demand when requested."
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
                  {runners.length ? <MenuSeparator /> : null}
                  {runners.length ? <MenuLabel>Save to shared library</MenuLabel> : null}
                  {runners.map((r) => (
                    <MenuItem key={r.id + "-lib"} icon={<Upload />} onSelect={() => setSaving({ id: r.id, name: r.name })}>
                      {r.name}
                    </MenuItem>
                  ))}
                  {runners.length ? <MenuSeparator /> : null}
                  {runners.length ? <MenuLabel>Export for llama-server (local paths)</MenuLabel> : null}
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
          Download a model from Hugging Face under Files &amp; downloads, or register a file you already have on disk.
        </Empty>
      ) : (
        <>
          <div className="mb-4 flex flex-wrap items-center gap-3">
            <div className="relative w-full max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
              <Input ref={searchRef} value={q} onChange={(e) => setQ(e.target.value)} placeholder="Filter models…" aria-label="Search models" className="pr-8 pl-8" />
              {!q ? (
                <span className="pointer-events-none absolute top-1/2 right-2 -translate-y-1/2">
                  <Kbd>/</Kbd>
                </span>
              ) : null}
            </div>
            <SegmentedControl label="Group models" value={group} onChange={setGroup} options={GROUP_OPTIONS} />
            <span className="font-mono text-xs text-muted tabular">
              {groups.total} {groups.total === 1 ? "model" : "models"}
            </span>
          </div>
          {groups.total === 0 ? (
            <Empty icon={<Search />} title="No models match your search">
              Try a shorter term, or clear the filter box.
            </Empty>
          ) : (
            <div className="space-y-4">
              {groups.entries.map(([name, list]) => (
                <Card key={name || "all"} className="overflow-hidden">
                  {name ? (
                    <div className="flex items-center justify-between gap-2 border-b border-line bg-raised/45 px-4 py-2">
                      <h2 className="text-[13px] font-semibold">{name}</h2>
                      <span className="font-mono text-xs text-muted tabular">{list.length}</span>
                    </div>
                  ) : null}
                  {list.map((m) => (
                    <ModelRow key={m.id} m={m} showInstall={group !== "install" && runners.length > 1} onTest={setTesting} />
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

      <Dialog open={!!testing} onOpenChange={(o) => !o && setTesting(null)}>
        {testing ? (
          <DialogContent
            wide
            title={`Test ${testing.name}`}
            description={`Streams tokens live from ${testing.install_id}. Loads the model first if it isn't running.`}
          >
            <PromptTester models={[testing.id]} defaultModel={testing.id} />
          </DialogContent>
        ) : null}
      </Dialog>
    </div>
  );
}
