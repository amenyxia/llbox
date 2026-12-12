import { Link } from "@tanstack/react-router";
import { AlertTriangle, Cpu, ExternalLink, Play, Plus, RotateCw, Square } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { isLive, useInstalls, useInstances } from "@/lib/queries";
import type { Install, Instance } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { Tooltip } from "@/components/ui/tooltip";
import { InstallStatus, TaskProgress, instanceTone, mountUrl, useGateway, useRoutes, useServiceActions, type MountRoute } from "./shared";

export function EnginesPage() {
  const installs = useInstalls();
  const instances = useInstances();
  const routes = useRoutes();
  const canManage = useCan("installs.manage");

  const install = (
    <Link to="/catalog" className={buttonClass("primary")}>
        <Plus /> Install an engine
      </Link>
  );

  if (installs.isPending) {
    return (
      <>
        <PageHeader title="Engines" />
        <div className="space-y-3">
          <Skeleton className="h-28" />
          <Skeleton className="h-28" />
        </div>
      </>
    );
  }
  if (installs.isError) {
    return (
      <>
        <PageHeader title="Engines" />
        <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(installs.error)}</p>
      </>
    );
  }

  const list = installs.data;
  const runners = list.filter((i) => i.kind === "runner");
  const services = list.filter((i) => i.kind === "service");
  const group = (title: string, items: Install[]) =>
    items.length ? (
      <section className="space-y-2.5">
        <h2 className="text-[12px] font-semibold tracking-wide text-muted uppercase">{title}</h2>
        <div className="space-y-3">
          {items.map((i) => (
            <EngineRow key={i.id} install={i} instances={(instances.data ?? []).filter((x) => x.install_id === i.id)} mounts={(routes.data?.mounts ?? []).filter((m) => m.install === i.id)} />
          ))}
        </div>
      </section>
    ) : null;

  return (
    <>
      <PageHeader title="Engines" actions={canManage ? install : undefined} />
      {list.length === 0 ? (
        <Card>
          <Empty icon={<Cpu />} title="No engines installed yet" action={canManage ? install : undefined}>
            Install a runner or service from the catalog.
          </Empty>
        </Card>
      ) : (
        <div className="space-y-7">
          {group("Runners", runners)}
          {group("Services", services)}
        </div>
      )}
    </>
  );
}

function EngineRow({ install, instances, mounts }: { install: Install; instances: Instance[]; mounts: MountRoute[] }) {
  const canLoad = useCan("models.load");
  const gw = useGateway();
  const { start, restart, stop } = useServiceActions();
  const live = instances.filter(isLive);
  const busy = install.status === "installing" || install.status === "updating";
  const ready = install.status === "ready";
  const links = mounts.map((m) => ({ m, url: mountUrl(m, gw) })).filter((x) => x.url);
  const primaryLink = live.length > 0 && links.length === 1 ? links[0].url : null;
  const footerLinks = primaryLink ? [] : links;

  return (
    <Card variant="panel" className="p-4">
      <div className="flex flex-wrap items-start gap-x-4 gap-y-3">
        <div className="min-w-0 flex-1 basis-60">
          <div className="flex flex-wrap items-center gap-2">
            <Link to="/engines/$id" params={{ id: install.id }} className="truncate text-[15px] font-semibold hover:text-accent">
              {install.name}
            </Link>
            <InstallStatus status={install.status} />
            {install.update_available ? <Badge tone="accent">{install.update_from === "library" ? "Your recipe was edited" : install.update_from === "catalog" ? "Newer recipe in the catalog" : "Update available"}{install.latest_version ? ` (v${install.latest_version})` : ""}</Badge> : null}
          </div>
          <p className="mt-0.5 text-[13px] text-muted">
            {install.recipe_id} · v{install.recipe_version}
            {install.recipe_source === "import" ? " · imported" : ""}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {install.kind === "service" && ready && canLoad ? (
            live.length ? (
              <>
                {primaryLink ? (
                  <a href={primaryLink} target="_blank" rel="noopener noreferrer" className={buttonClass("primary", "sm")}>
                    <ExternalLink /> Open
                  </a>
                ) : null}
                <Button
                  size="sm"
                  variant="outline"
                  loading={restart.isPending}
                  disabled={stop.isPending}
                  onClick={() => live.forEach((x) => restart.mutate(x.id))}
                >
                  <RotateCw /> Restart
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  loading={stop.isPending}
                  disabled={restart.isPending}
                  onClick={() => live.forEach((x) => stop.mutate(x.id))}
                >
                  <Square /> Stop
                </Button>
              </>
            ) : (
              <Button size="sm" variant="primary" loading={start.isPending} onClick={() => start.mutate(install.id)}>
                <Play /> Start
              </Button>
            )
          ) : primaryLink ? (
            <a href={primaryLink} target="_blank" rel="noopener noreferrer" className={buttonClass("primary", "sm")}>
              <ExternalLink /> Open
            </a>
          ) : null}
          <Link to="/engines/$id" params={{ id: install.id }} className={buttonClass("outline", "sm")}>
            Details
          </Link>
        </div>
      </div>

      {busy ? (
        <div className="mt-3">
          <TaskProgress taskId={install.task_id} fallbackLabel={install.status === "updating" ? "Updating…" : "Installing…"} />
        </div>
      ) : null}
      {install.status === "failed" ? (
        <div className="mt-3 flex items-start gap-2 rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span className="min-w-0 break-words">{install.error || "Install failed. Open Details for the log."}</span>
        </div>
      ) : null}

      {live.length || footerLinks.length ? (
        <div className="mt-3 space-y-2 border-t border-line pt-3">
          {live.map((x) => {
            const s = instanceTone(x);
            return (
              <div key={x.id} className="flex items-center gap-2 text-[13px]">
                <Badge tone={s.tone}>{s.label}</Badge>
                <span className="min-w-0 flex-1 truncate">{x.model?.id ?? "Service"}</span>
                {x.port ? <span className="hidden text-xs text-faint tabular sm:inline">port {x.port}</span> : null}
                {canLoad && install.kind === "runner" ? (
                  <Button size="sm" variant="ghost" loading={stop.isPending && stop.variables === x.id} onClick={() => stop.mutate(x.id)}>
                    Stop
                  </Button>
                ) : null}
              </div>
            );
          })}
          {footerLinks.map(({ m, url }) => (
            <div key={m.name} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
              <a href={url!} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1.5 font-medium text-accent hover:underline">
                <ExternalLink className="size-3.5" /> Open {m.name}
              </a>
              {gw.localOnly ? (
                <Tooltip content="The gateway only listens on this computer. Change its address in Network to reach it remotely.">
                  <span className="text-xs text-muted">localhost only</span>
                </Tooltip>
              ) : null}
            </div>
          ))}
        </div>
      ) : null}
    </Card>
  );
}
