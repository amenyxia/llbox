import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Boxes, ExternalLink, FileUp, Globe, Layers, Server, Store } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useQuery } from "@tanstack/react-query";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import type { Recipe } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { Tooltip } from "@/components/ui/tooltip";
import { Select } from "@/components/ui/select";
import { ImportFlow } from "../shared/import-flow";
import { InstallDialog, type RecipeRef } from "./install-dialog";

export function CatalogPage() {
  const q = useQuery({ queryKey: ["recipes"], queryFn: async () => (await api.get<{ recipes: Recipe[] }>("/recipes")).recipes, staleTime: 60_000 });
  const installs = useInstalls().data ?? [];
  const canManage = useCan("installs.manage");
  const [target, setTarget] = useState<RecipeRef | null>(null);
  const [importing, setImporting] = useState(false);
  const [source, setSource] = useState("all");
  const all = q.data ?? [];
  const sources = useMemo(() => [...new Set(all.map((r) => r.source))], [all]);
  const rank = (x: string) => (x === "builtin" ? 0 : 1);
  const shown = (source === "all" ? all : all.filter((r) => r.source === source)).slice().sort((a, b) => rank(a.source) - rank(b.source) || a.source.localeCompare(b.source) || a.name.localeCompare(b.name));

  return (
    <>
      <PageHeader
        title="Catalog"
        description="Engines you can install. llbox checks your hardware and picks sensible settings."
        actions={
          canManage ? (
            <Button variant="outline" onClick={() => setImporting(true)}>
              <FileUp /> Import
            </Button>
          ) : undefined
        }
      />
      {sources.length > 1 ? (
        <div className="mb-4 flex max-w-xs items-center gap-2">
          <Select
            value={source}
            onChange={setSource}
            options={[{ value: "all", label: "All sources" }, ...sources.map((x) => ({ value: x, label: x === "builtin" ? "Built in" : x }))]}
          />
        </div>
      ) : null}
      {q.isPending ? (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[0, 1, 2].map((k) => <Skeleton key={k} className="h-44" />)}
        </div>
      ) : q.isError ? (
        <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>
      ) : !shown.length ? (
        <Card><Empty icon={<Store />} title="Nothing here yet">Use Import to add an engine from a code, file or link, or add a catalog in Settings.</Empty></Card>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {shown.map((r) => {
            // Only count an install as "this" recipe when it came from the same kind of source.
            const have = installs.filter((i) => i.recipe_id === r.id && (r.source === "builtin") === (i.recipe_source === "builtin"));
            return (
              <Card key={`${r.source}/${r.id}`} className="flex flex-col p-4">
                <div className="flex items-start gap-3">
                  <div className="rounded-xl bg-accent-soft p-2 text-accent [&_svg]:size-5">{r.kind === "service" ? <Server /> : <Boxes />}</div>
                  <div className="min-w-0 flex-1">
                    <h3 className="truncate text-[15px] font-semibold">{r.name}</h3>
                    <div className="mt-1 flex flex-wrap gap-1.5">
                      <Tooltip content={r.kind === "service" ? "An app with its own web page, started and stopped by you." : "Runs the models you add on the Models page."}>
                        <Badge>{r.kind === "service" ? <Layers /> : <Boxes />} {r.kind === "service" ? "Service" : "Runner"}</Badge>
                      </Tooltip>
                      <Badge>version {r.version}</Badge>
                      {r.source !== "builtin" ? (
                        <Tooltip content={`From the catalog "${r.source}". Review it carefully before installing.`}>
                          <Badge tone="accent"><Globe /> {r.source}</Badge>
                        </Tooltip>
                      ) : <Badge>Built in</Badge>}
                      {r.tags?.slice(0, 3).map((t) => <Badge key={t}>{t}</Badge>)}
                      {have.length ? <Badge tone="ok">Installed{have.length > 1 ? ` (${have.length})` : ""}</Badge> : null}
                    </div>
                  </div>
                </div>
                <p className="mt-3 flex-1 text-[13px] leading-relaxed text-muted">{r.description}</p>
                <div className="mt-4 flex flex-wrap items-center gap-2">
                  {canManage ? (
                    <Button variant={have.length ? "outline" : "primary"} onClick={() => setTarget({ recipeId: r.id, catalog: r.catalog_url })}>
                      {have.length ? "Install another copy" : "Install"}
                    </Button>
                  ) : null}
                  {have.length ? (
                    <Link to="/engines/$id" params={{ id: have[0].id }} className={buttonClass("ghost")}>Open <ArrowRight /></Link>
                  ) : null}
                  {r.homepage ? (
                    <a href={r.homepage} target="_blank" rel="noopener noreferrer" className="ml-auto inline-flex items-center gap-1 text-xs text-muted hover:text-fg">
                      Website <ExternalLink className="size-3" />
                    </a>
                  ) : null}
                </div>
              </Card>
            );
          })}
        </div>
      )}

      <InstallDialog recipe={target} onClose={() => setTarget(null)} />

      <ImportFlow open={importing} onOpenChange={setImporting} />
    </>
  );
}
