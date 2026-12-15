import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { AlertTriangle, ArrowRight, Boxes, ExternalLink, FilePlus, FileUp, GitFork, Globe, Layers, Pencil, Search, Server, Share2, Store, Trash2, X } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useQuery } from "@tanstack/react-query";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useInstalls } from "@/lib/queries";
import type { Recipe } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Tooltip } from "@/components/ui/tooltip";
import { Select } from "@/components/ui/select";
import { Confirm } from "@/components/ui/dialog";
import { safeHref } from "../engines/render";
import { ImportFlow } from "../shared/import-flow";
import { InstallDialog, type RecipeRef } from "./install-dialog";
import { RecipeEditor, useDeleteRecipe } from "./library";

const KIND_OPTIONS = [
  { value: "all", label: "All" },
  { value: "runner", label: "Runners" },
  { value: "service", label: "Services" },
] as const;

type KindFilter = (typeof KIND_OPTIONS)[number]["value"];

export function CatalogPage() {
  const canInstalls = useCan("installs.read");
  const q = useQuery({
    enabled: canInstalls,
    queryKey: ["recipes"],
    queryFn: async () => (await api.get<{ recipes: Recipe[] }>("/recipes")).recipes,
    staleTime: 60_000,
  });
  const installs = useInstalls(canInstalls).data ?? [];
  const canManage = useCan("installs.manage");
  const rawOn = useFeature("raw_flags");
  const [target, setTarget] = useState<RecipeRef | null>(null);
  const [importing, setImporting] = useState(false);
  const [source, setSource] = useState("all");
  const [kind, setKind] = useState<KindFilter>("all");
  const [onlyCompatible, setOnlyCompatible] = useState(false);
  const [search, setSearch] = useState("");
  const [editing, setEditing] = useState<{ id: string | null; starterId?: string; starterCatalog?: string; suggestedId?: string } | null>(null);
  const del = useDeleteRecipe();
  const all = q.data ?? [];
  const sources = useMemo(() => [...new Set(all.map((r) => r.source))], [all]);
  const rank = (x: string) => (x === "library" ? 0 : x === "builtin" ? 1 : 2);
  const shown = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return all
      .filter((r) => (source === "all" ? true : r.source === source))
      .filter((r) => (kind === "all" ? true : r.kind === kind))
      .filter((r) => (!onlyCompatible ? true : r.compatible !== false))
      .filter((r) => {
        if (!needle) return true;
        return (
          r.name.toLowerCase().includes(needle) ||
          r.id.toLowerCase().includes(needle) ||
          r.description.toLowerCase().includes(needle) ||
          (r.tags ?? []).some((t) => t.toLowerCase().includes(needle))
        );
      })
      .slice()
      .sort((a, b) => rank(a.source) - rank(b.source) || a.source.localeCompare(b.source) || a.name.localeCompare(b.name));
  }, [all, source, kind, onlyCompatible, search]);
  const mine = shown.filter((r) => r.source === "library");
  const rest = shown.filter((r) => r.source !== "library");
  const hasFilters = search.trim() !== "" || kind !== "all" || source !== "all" || onlyCompatible;

  const forkId = (baseId: string) => {
    const taken = new Set(all.map((x) => x.id));
    const suffix = "-custom";
    let candidate = `${baseId.slice(0, 64 - suffix.length)}${suffix}`;
    for (let n = 2; taken.has(candidate); n++) {
      const tail = `-custom-${n}`;
      candidate = `${baseId.slice(0, 64 - tail.length)}${tail}`;
    }
    return candidate;
  };

  const card = (r: Recipe) => {
    // Only count an install as "this" recipe when it came from the same kind of source.
    const have = installs.filter((i) =>
    i.recipe_id === r.id && (r.source === "library" ? i.recipe_source === "library" : (r.source === "builtin") === (i.recipe_source === "builtin")),
  );
    return (
      <Card variant="panel" key={`${r.source}/${r.id}`} className="flex flex-col p-4">
        <div className="flex items-start gap-3">
          <div className="rounded-[3px] bg-accent-soft p-2 text-accent [&_svg]:size-5">{r.kind === "service" ? <Server /> : <Boxes />}</div>
          <div className="min-w-0 flex-1">
            <h3 className="truncate text-[15px] font-semibold">{r.name}</h3>
            <div className="mt-1 flex flex-wrap gap-1.5">
              <Tooltip content={r.kind === "service" ? "An app with its own web page, started and stopped by you." : "Runs the models you add on the Models page."}>
                <Badge>{r.kind === "service" ? <Layers /> : <Boxes />} {r.kind === "service" ? "Service" : "Runner"}</Badge>
              </Tooltip>
              <Badge>Version {r.version}</Badge>
              {r.source === "library" ? (
              <Tooltip content="One of your own recipes, shared by all your computers.">
                <Badge tone="accent"><Share2 /> Yours</Badge>
              </Tooltip>
            ) : r.source !== "builtin" ? (
                <Tooltip content={`From the catalog "${r.source}". Review it carefully before installing.`}>
                  <Badge tone="accent"><Globe /> {r.source}</Badge>
                </Tooltip>
              ) : <Badge>Built in</Badge>}
              {r.tags?.slice(0, 3).map((t) => <Badge key={t}>{t}</Badge>)}
              {have.length ? <Badge tone="ok">Installed{have.length > 1 ? ` (${have.length})` : ""}</Badge> : null}
              {r.compatible === false ? (
                <Tooltip content={(r.unmet ?? []).join(" · ") || "Requirements not met on this computer."}>
                  <Badge tone="warn"><AlertTriangle /> Incompatible</Badge>
                </Tooltip>
              ) : null}
            </div>
          </div>
        </div>
        <p className="mt-3 flex-1 text-[13px] leading-relaxed text-muted">{r.description}</p>
        {r.compatible === false && r.unmet?.length ? (
          <p className="mt-2 rounded-[3px] border border-warn/25 bg-warn-soft/50 px-2.5 py-1.5 text-[12px] leading-snug text-warn">
            {r.unmet[0]}
          </p>
        ) : null}
        <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            {canManage ? (
              <Button variant={have.length ? "outline" : "primary"} onClick={() => setTarget(r.source === "library" ? { library: r.id } : { recipeId: r.id, catalog: r.catalog_url })}>
                {have.length ? "Install another copy" : "Install"}
              </Button>
            ) : null}
            {have.length ? (
              <Link to="/engines/$id" params={{ id: have[0].id }} className={buttonClass("ghost")}>Open <ArrowRight /></Link>
            ) : null}
          </div>
          {r.source === "library" && canManage ? (
            <div className="flex items-center gap-1">
              <Button variant="ghost" size="icon-sm" aria-label={`Edit ${r.name}`} onClick={() => setEditing({ id: r.id })}>
                <Pencil />
              </Button>
              <Confirm
                trigger={<Button variant="ghost" size="icon-sm" aria-label={`Remove ${r.name} from your recipes`}><Trash2 /></Button>}
                danger
                title={`Remove ${r.name}?`}
                description="It's removed from your recipes on all your computers. Engines already installed from it keep working."
                confirmLabel="Remove"
                onConfirm={() => del.mutateAsync(r.id).catch(() => undefined)}
              />
            </div>
          ) : (canManage && rawOn) || (r.homepage && safeHref(r.homepage)) ? (
            <div className="flex items-center gap-2">
              {canManage && rawOn ? (
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`Fork and customize ${r.name}`}
                  onClick={() => setEditing({ id: null, starterId: r.id, starterCatalog: r.catalog_url, suggestedId: forkId(r.id) })}
                >
                  <GitFork /> Fork
                </Button>
              ) : null}
              {r.homepage && safeHref(r.homepage) ? (
                <a href={safeHref(r.homepage) ?? undefined} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-xs text-muted hover:text-fg">
                  Website <ExternalLink className="size-3" />
                </a>
              ) : null}
            </div>
          ) : null}
        </div>
      </Card>
    );
  };

  return (
    <>
      <PageHeader
        title="Catalog"
        description="Engines you can install. llbox checks your hardware and picks sensible settings."
        actions={
          canManage && rawOn ? (
            <>
              <Button variant="outline" onClick={() => setEditing({ id: null })}>
                <FilePlus /> New recipe
              </Button>
              <Button variant="outline" onClick={() => setImporting(true)}>
                <FileUp /> Import
              </Button>
            </>
          ) : undefined
        }
      />
      {!q.isPending && !q.isError && all.length > 0 ? (
        <div className="mb-5 flex flex-wrap items-center gap-2.5">
          <div className="relative w-full max-w-xs">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-faint" />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Filter recipes…"
              aria-label="Search recipes"
              className="pr-8 pl-8"
            />
            {search ? (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => setSearch("")}
                className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
              >
                <X className="size-3.5" />
              </button>
            ) : null}
          </div>
          <SegmentedControl label="Filter by kind" value={kind} onChange={setKind} options={KIND_OPTIONS} />
          {sources.length > 1 ? (
            <div className="w-full sm:w-44">
              <Select
                aria-label="Filter by source"
                value={source}
                onChange={setSource}
                options={[{ value: "all", label: "All sources" }, ...sources.map((x) => ({ value: x, label: x === "builtin" ? "Built in" : x === "library" ? "Your recipes" : x }))]}
              />
            </div>
          ) : null}
          {all.some((r) => r.compatible === false) ? (
            <Button
              variant={onlyCompatible ? "primary" : "outline"}
              size="sm"
              aria-pressed={onlyCompatible}
              onClick={() => setOnlyCompatible((v) => !v)}
            >
              Compatible only
            </Button>
          ) : null}
          <span className="font-mono text-xs text-muted tabular">
            {shown.length} {shown.length === 1 ? "recipe" : "recipes"}
          </span>
        </div>
      ) : null}
      {!canInstalls ? (
        <Card><Empty icon={<Store />} title="No permission">You don&apos;t have permission to view the catalog.</Empty></Card>
      ) : q.isPending ? (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[0, 1, 2].map((k) => <Skeleton key={k} className="h-44" />)}
        </div>
      ) : q.isError ? (
        <Card>
          <Empty icon={<AlertTriangle />} title="Couldn't load catalog">
            {errorMessage(q.error)}
          </Empty>
        </Card>
      ) : !all.length ? (
        <Card><Empty icon={<Store />} title="Nothing here yet">Use Import to add an engine from a code, file or link, or add a catalog in Settings.</Empty></Card>
      ) : !shown.length ? (
        <Empty
          icon={<Search />}
          title="No matching recipes"
          action={
            hasFilters ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setSearch("");
                  setKind("all");
                  setSource("all");
                  setOnlyCompatible(false);
                }}
              >
                Clear filters
              </Button>
            ) : undefined
          }
        >
          Try a different search term or reset your filters.
        </Empty>
      ) : (
        <div className="space-y-8">
          {mine.length ? (
            <section aria-labelledby="your-recipes" className="space-y-3">
              <div>
                <h2 id="your-recipes" className="text-[15px] font-semibold">Your recipes</h2>
                <p className="text-[13px] text-muted">Shared by all your computers: add, change or remove one anywhere and it happens everywhere. Installing is still done per computer.</p>
              </div>
              <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">{mine.map(card)}</div>
            </section>
          ) : null}
          {rest.length ? (
            <section aria-labelledby="catalog-recipes" className="space-y-3">
              {mine.length ? <h2 id="catalog-recipes" className="text-[15px] font-semibold">Built in and catalogs</h2> : null}
              <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">{rest.map(card)}</div>
            </section>
          ) : null}
        </div>
      )}

      <InstallDialog recipe={target} onClose={() => setTarget(null)} />

      <ImportFlow open={importing} onOpenChange={setImporting} />

      <RecipeEditor
        open={!!editing}
        id={editing?.id ?? null}
        starters={all.filter((r) => r.source !== "library")}
        initialStarterId={editing?.starterId}
        initialStarterCatalog={editing?.starterCatalog}
        initialSuggestedId={editing?.suggestedId}
        onClose={() => setEditing(null)}
      />
    </>
  );
}
