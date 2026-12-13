import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { api, getTarget, setTarget } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useManaged } from "@/lib/managed";
import { cn } from "@/lib/utils";
import { StatusDot } from "@/components/ui/badge";
import { isOnline, type MeshStatus } from "@/pages/network/types";

type ClusterNode = {
  id: string;
  target: string;
  name: string;
  prefix?: string;
  role?: string;
  online: boolean;
  loadedCount: number;
  isSelf: boolean;
};

/**
 * Open horizontal cluster strip shown when at least one peer is linked.
 * Lists the local node and every linked peer with prefix badge, status dot,
 * loaded model count, and one-click target switching.
 */
export function ClusterStrip({ localLoadedCount }: { localLoadedCount?: number }) {
  const canSystem = useCan("system.read");
  const navigate = useNavigate();
  const qc = useQueryClient();
  const managed = useManaged();

  const mesh = useQuery({
    enabled: canSystem,
    queryKey: ["mesh"],
    queryFn: () => api.get<MeshStatus>("/mesh"),
    refetchInterval: 5_000,
  });

  if (!canSystem || !mesh.data) return null;

  const peers = (mesh.data.peers ?? []).filter((p) => !p.revoked_at);
  if (peers.length === 0) return null;

  const activeTarget = managed.id || getTarget();
  const selfLoaded = (mesh.data.self?.models ?? []).filter((m) => m.loaded).length;

  const nodes: ClusterNode[] = [
    {
      id: mesh.data.id,
      target: "",
      name: mesh.data.name || "This computer",
      prefix: mesh.data.prefix,
      online: true,
      loadedCount: !activeTarget && localLoadedCount != null ? localLoadedCount : selfLoaded,
      isSelf: true,
    },
    ...peers.map((p) => ({
      id: p.id,
      target: p.id,
      name: p.name,
      prefix: p.prefix,
      role: p.role,
      online: isOnline(p),
      loadedCount: (p.descriptor?.models ?? []).filter((m) => m.loaded).length,
      isSelf: false,
    })),
  ];

  const onlineCount = nodes.filter((n) => n.online).length;

  const switchTarget = (nextTarget: string) => {
    setTarget(nextTarget);
    void qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== "auth" && q.queryKey[0] !== "mesh" });
    void navigate({ to: ".", search: (p: { on?: string }) => ({ ...p, on: nextTarget || undefined }) });
  };

  return (
    <section aria-label="Cluster nodes" className="mb-6 border-b border-line pb-5">
      <div className="mb-2.5 flex items-center justify-between gap-2">
        <span className="text-[11px] font-medium tracking-[0.06em] text-muted uppercase">Cluster</span>
        <span className="font-mono text-[11px] text-faint tabular">
          {onlineCount}/{nodes.length} online
        </span>
      </div>
      <div className="flex flex-nowrap items-stretch gap-1.5 overflow-x-auto sm:flex-wrap [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
        {nodes.map((node) => {
          const active = activeTarget === node.target;
          return (
            <button
              key={node.id}
              type="button"
              disabled={!node.online}
              onClick={() => switchTarget(node.target)}
              aria-current={active ? "true" : undefined}
              title={
                node.online
                  ? `Manage ${node.name}`
                  : `${node.name} is offline`
              }
              className={cn(
                "flex min-w-0 shrink-0 items-center gap-2 whitespace-nowrap rounded-t-[3px] border-b-2 px-3 py-2 text-left transition-colors",
                active
                  ? "border-accent bg-raised/60 text-fg"
                  : node.online
                    ? "border-transparent text-muted hover:bg-raised/40 hover:text-fg"
                    : "cursor-not-allowed border-transparent text-muted opacity-50",
              )}
            >
              <StatusDot tone={node.online ? "ok" : "neutral"} />
              <span className="max-w-36 truncate text-[13px] font-medium">{node.name}</span>
              {node.prefix ? (
                <span className="rounded-[2px] bg-raised px-1 py-0.5 font-mono text-[10.5px] leading-none text-muted">
                  {node.prefix}:
                </span>
              ) : null}
              <span className="font-mono text-[11.5px] text-muted tabular">
                {node.online ? `${node.loadedCount} loaded` : "offline"}
              </span>
            </button>
          );
        })}
      </div>
    </section>
  );
}
