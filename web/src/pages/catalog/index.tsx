import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Boxes, ExternalLink, FileUp, Layers, Server, Store } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useQuery } from "@tanstack/react-query";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import type { Recipe } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { Tooltip } from "@/components/ui/tooltip";
import { CodeEditor } from "@/components/code-editor";
import { InstallDialog, type RecipeRef } from "./install-dialog";

const SAMPLE = `id: my-engine
name: My engine
version: "1"
kind: runner
description: What this engine does
`;

export function CatalogPage() {
  const q = useQuery({ queryKey: ["recipes"], queryFn: async () => (await api.get<{ recipes: Recipe[] }>("/recipes")).recipes, staleTime: 60_000 });
  const installs = useInstalls().data ?? [];
  const canManage = useCan("installs.manage");
  const [target, setTarget] = useState<RecipeRef | null>(null);
  const [importing, setImporting] = useState(false);
  const [yaml, setYaml] = useState("");

  return (
    <>
      <PageHeader
        title="Catalog"
        description="Engines you can install. llbox checks your hardware and picks sensible settings."
        actions={
          canManage ? (
            <Button variant="outline" onClick={() => setImporting(true)}>
              <FileUp /> Import recipe
            </Button>
          ) : undefined
        }
      />
      {q.isPending ? (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[0, 1, 2].map((k) => <Skeleton key={k} className="h-44" />)}
        </div>
      ) : q.isError ? (
        <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(q.error)}</p>
      ) : !q.data.length ? (
        <Card><Empty icon={<Store />} title="The catalog is empty">Import a recipe to add your own engine.</Empty></Card>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {q.data.map((r) => {
            const have = installs.filter((i) => i.recipe_id === r.id);
            return (
              <Card key={r.id} className="flex flex-col p-4">
                <div className="flex items-start gap-3">
                  <div className="rounded-xl bg-accent-soft p-2 text-accent [&_svg]:size-5">{r.kind === "service" ? <Server /> : <Boxes />}</div>
                  <div className="min-w-0 flex-1">
                    <h3 className="truncate text-[15px] font-semibold">{r.name}</h3>
                    <div className="mt-1 flex flex-wrap gap-1.5">
                      <Tooltip content={r.kind === "service" ? "An app with its own web page, started and stopped by you." : "Runs the models you add on the Models page."}>
                        <Badge>{r.kind === "service" ? <Layers /> : <Boxes />} {r.kind === "service" ? "Service" : "Runner"}</Badge>
                      </Tooltip>
                      <Badge>version {r.version}</Badge>
                      {have.length ? <Badge tone="ok">Installed{have.length > 1 ? ` (${have.length})` : ""}</Badge> : null}
                    </div>
                  </div>
                </div>
                <p className="mt-3 flex-1 text-[13px] leading-relaxed text-muted">{r.description}</p>
                <div className="mt-4 flex flex-wrap items-center gap-2">
                  {canManage ? (
                    <Button variant={have.length ? "outline" : "primary"} onClick={() => setTarget({ recipeId: r.id })}>
                      {have.length ? "Install another copy" : "Install"}
                    </Button>
                  ) : null}
                  {have.length ? (
                    <Link to="/engines/$id" params={{ id: have[0].id }}>
                      <Button variant="ghost" tabIndex={-1}>Open <ArrowRight /></Button>
                    </Link>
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

      <Dialog open={importing} onOpenChange={setImporting}>
        <DialogContent
          wide
          title="Import a recipe"
          description="A recipe is a short YAML file that tells llbox how to install and run an engine. Only import recipes from people you trust: they run commands on this computer."
          footer={
            <>
              <Button variant="ghost" onClick={() => setImporting(false)}>Cancel</Button>
              <Button
                variant="primary"
                disabled={!yaml.trim()}
                onClick={() => {
                  setImporting(false);
                  setTarget({ source: yaml });
                }}
              >
                Review and install <ArrowRight />
              </Button>
            </>
          }
        >
          <CodeEditor value={yaml} onChange={setYaml} minHeight={280} />
          {!yaml ? (
            <button type="button" className="mt-2 text-xs text-accent hover:underline" onClick={() => setYaml(SAMPLE)}>
              Start from a tiny example
            </button>
          ) : null}
        </DialogContent>
      </Dialog>
    </>
  );
}
