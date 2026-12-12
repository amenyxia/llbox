import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, Plus, RefreshCw, Store, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";

type CatalogInfo = { url: string; name?: string; recipes: number; fetched_at?: string; error?: string };

export function CatalogsPanel() {
  const can = useCan("settings.manage");
  const qc = useQueryClient();
  const [url, setUrl] = useState("");
  const q = useQuery({ queryKey: ["catalogs"], queryFn: async () => (await api.get<{ catalogs: CatalogInfo[] | null }>("/catalogs")).catalogs ?? [] });
  const list = q.data ?? [];

  const done = (r: { catalogs: CatalogInfo[] | null }) => {
    qc.setQueryData(["catalogs"], r.catalogs ?? []);
    void qc.invalidateQueries({ queryKey: ["recipes"] });
  };
  const save = useMutation({
    mutationFn: (urls: string[]) => api.put<{ catalogs: CatalogInfo[] | null }>("/catalogs", { urls }),
    onSuccess: done,
    onError: (e) => toast.error("Couldn't save the catalogs", { description: errorMessage(e) }),
  });
  const refresh = useMutation({
    mutationFn: () => api.post<{ catalogs: CatalogInfo[] | null }>("/catalogs/refresh"),
    onSuccess: (r) => {
      done(r);
      toast.success("Catalogs refreshed");
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const add = () => {
    const u = url.trim();
    if (!u || list.some((c) => c.url === u)) return;
    save.mutate([...list.map((c) => c.url), u], { onSuccess: () => setUrl("") });
  };

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          icon={<Store />}
          title="Catalogs"
          description="A catalog is a list of engine recipes that someone publishes. Their engines show up in the Catalog page. Only add ones you trust, because installing a recipe runs commands on this computer."
          actions={
            <Button size="sm" variant="outline" loading={refresh.isPending} disabled={!can || !list.length} onClick={() => refresh.mutate()}>
              <RefreshCw /> Refresh
            </Button>
          }
        />
        <CardBody className="space-y-3">
          {q.isPending ? (
            <Skeleton className="h-16" />
          ) : q.isError ? (
            <p className="text-[13px] break-words text-bad">{errorMessage(q.error)}</p>
          ) : !list.length ? (
            <Empty className="py-8" title="No catalogs added">
              Only the engines built into llbox are listed. Add a catalog's web address below to get more.
            </Empty>
          ) : (
            <ul className="divide-y divide-line rounded-[3px] border border-line">
              {list.map((c) => (
                <li key={c.url} className="flex flex-wrap items-start gap-x-3 gap-y-2 p-3">
                  <div className="min-w-0 flex-1 basis-56">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-[13px] font-medium">{c.name || "Unnamed catalog"}</span>
                      {c.error ? <Badge tone="bad">Problem</Badge> : <Badge tone="ok">{c.recipes} {c.recipes === 1 ? "recipe" : "recipes"}</Badge>}
                    </div>
                    <p className="mt-0.5 font-mono text-xs break-all text-muted">{c.url}</p>
                    {c.error ? (
                      <p className="mt-1 flex items-start gap-1.5 text-xs break-words text-bad">
                        <AlertCircle className="mt-0.5 size-3.5 shrink-0" /> {c.error}
                      </p>
                    ) : null}
                    {c.fetched_at ? <p className="mt-0.5 text-xs text-faint">Updated {timeAgo(c.fetched_at)}</p> : null}
                  </div>
                  {can ? (
                    <Confirm
                      trigger={
                        <Button size="icon-sm" variant="ghost" aria-label={`Remove catalog ${c.name || c.url}`}>
                          <Trash2 />
                        </Button>
                      }
                      danger
                      title="Remove this catalog?"
                      description="Its engines disappear from the Catalog page. Engines you already installed from it keep working."
                      confirmLabel="Remove"
                      onConfirm={() => save.mutateAsync(list.filter((x) => x.url !== c.url).map((x) => x.url)).catch(() => undefined)}
                    />
                  ) : null}
                </li>
              ))}
            </ul>
          )}
          {can ? (
            <form
              className="flex flex-wrap gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                add();
              }}
            >
              <Input aria-label="Catalog web address" className="min-w-0 flex-1 basis-60" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://example.com/catalog/index.yaml" spellCheck={false} />
              <Button type="submit" variant="primary" loading={save.isPending} disabled={!url.trim()}>
                <Plus /> Add catalog
              </Button>
            </form>
          ) : (
            <p className="text-xs text-muted">Only people who can change settings can edit catalogs.</p>
          )}
        </CardBody>
      </Card>
    </div>
  );
}
