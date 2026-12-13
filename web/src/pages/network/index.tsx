import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, Link2, Network, TriangleAlert } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { LinkDialog } from "./link-dialog";
import { PeerCard, SelfCard } from "./peer-card";
import { PublicAddressCard } from "./public-address-card";
import type { MeshStatus } from "./types";

export function NetworkPage() {
  const canSystem = useCan("system.read");
  const canManage = useCan("mesh.manage");
  const [linking, setLinking] = useState(false);
  const [showRemoved, setShowRemoved] = useState(false);
  const q = useQuery({
    enabled: canSystem,
    queryKey: ["mesh"],
    queryFn: () => api.get<MeshStatus>("/mesh"),
    refetchInterval: 5000,
  });
  const st = q.data;
  const peers = (st?.peers ?? []).filter((p) => !p.revoked_at);
  const removed = (st?.peers ?? []).filter((p) => p.revoked_at);

  return (
    <div>
      <PageHeader
        title="Network"
        description="Link your computers so models and apps on any of them are available from one place, with one set of accounts and keys."
        actions={
          canManage && st ? (
            <Button variant="primary" onClick={() => setLinking(true)}>
              <Link2 /> Link a computer
            </Button>
          ) : undefined
        }
      />
      {!canSystem ? (
        <p className="rounded-[3px] bg-raised px-3 py-2 text-[13px] text-muted">You don&apos;t have permission to view network status.</p>
      ) : q.isPending ? (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <Skeleton className="h-48" />
          <Skeleton className="h-48" />
        </div>
      ) : q.isError || !st ? (
        <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(q.error)}</p>
      ) : (
        <div className="space-y-5">
          {st.revoked ? (
            <div className="flex items-start gap-2 rounded-[3px] bg-warn-soft px-4 py-3 text-[13px] text-warn">
              <TriangleAlert className="mt-0.5 size-4 shrink-0" />
              <span>This computer was removed from its group. It no longer shares accounts or models with the others. You can link it again with a new code.</span>
            </div>
          ) : null}
          <SelfCard st={st} canManage={canManage} />
          <PublicAddressCard />
          {peers.length ? (
            <section className="space-y-3">
              <h2 className="text-[13px] font-medium text-muted">Linked computers</h2>
              <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                {peers.map((p) => (
                  <PeerCard key={p.id} peer={p} canManage={canManage} />
                ))}
              </div>
            </section>
          ) : (
            <Card>
              <Empty
                icon={<Network />}
                title="This is your only computer so far"
                action={
                  canManage ? (
                    <Button variant="primary" onClick={() => setLinking(true)}>
                      <Link2 /> Link a computer
                    </Button>
                  ) : undefined
                }
              >
                Link another computer to use models on any of them from one place. They share one set of accounts and keys, so you sign in once.
              </Empty>
            </Card>
          )}
          {removed.length ? (
            <section className="space-y-3">
              <button
                type="button"
                className="flex items-center gap-1.5 text-[13px] font-medium text-muted hover:text-fg"
                aria-expanded={showRemoved}
                onClick={() => setShowRemoved(!showRemoved)}
              >
                <ChevronDown className={cn("size-4 transition-transform", !showRemoved && "-rotate-90")} /> Removed ({removed.length})
              </button>
              {showRemoved ? (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                  {removed.map((p) => (
                    <PeerCard key={p.id} peer={p} canManage={false} removed />
                  ))}
                </div>
              ) : null}
            </section>
          ) : null}
        </div>
      )}
      <LinkDialog open={linking} onOpenChange={setLinking} />
    </div>
  );
}
