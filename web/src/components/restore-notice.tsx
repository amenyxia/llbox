import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, RotateCcw } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";

export type RestoreNoticeData = {
  from: string;
  at: number;
  failed: { id: string; reason: string; can_retry: boolean; not_reinstalled?: boolean }[];
  pending: number;
  attention: string[];
};

/**
 * What is left after this computer took over from another one: engines that
 * didn't come back (with the reason and a way to try again) and the things the
 * person has to do. It stays until dismissed and survives a restart. Shown for
 * whichever computer is being managed, so a worker's notice is seen too.
 */
export function RestoreNotice() {
  const qc = useQueryClient();
  const canRead = useCan("installs.read");
  const canManage = useCan("installs.manage");
  const q = useQuery({
    queryKey: ["restore"],
    queryFn: async () => (await api.get<{ notice: RestoreNoticeData | null }>("/restore")).notice,
    enabled: canRead,
    refetchInterval: (query) => ((query.state.data?.pending ?? 0) > 0 ? 5000 : false),
  });
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["restore"] });
    qc.invalidateQueries({ queryKey: ["installs"] });
  };
  const retry = useMutation({
    mutationFn: (id: string) => api.post("/restore/retry", { id }),
    onSuccess: refresh,
    onError: (e) => {
      toast.error(errorMessage(e));
      refresh();
    },
  });
  const dismiss = useMutation({ mutationFn: () => api.del("/restore"), onSuccess: refresh, onError: (e) => toast.error(errorMessage(e)) });

  const n = q.data;
  if (!n) return null;
  return (
    <Card role="region" aria-label="After taking over from another computer">
      <CardHeader
        icon={<AlertTriangle className="text-warn" />}
        title={n.failed.length > 0 ? "Some engines didn't come back" : "A few things are left to do"}
        description={`This computer took over from ${n.from}. Its settings are back; these are the parts that need you.`}
        actions={
          canManage ? (
            <Button size="sm" variant="ghost" disabled={dismiss.isPending} onClick={() => dismiss.mutate()}>
              Dismiss
            </Button>
          ) : null
        }
      />
      <CardBody className="space-y-4 text-[13px]">
        {n.failed.length > 0 ? (
          <ul className="divide-y divide-line rounded-[3px] border border-line">
            {n.failed.map((f) => (
              <li key={f.id} className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3 py-2">
                <div className="min-w-0 flex-1">
                  <div className="font-medium">{f.id}</div>
                  <div className="break-words text-muted">{f.not_reinstalled ? "Not reinstalled: " : "Couldn't be reinstalled: "}{f.reason}</div>
                </div>
                {canManage && f.can_retry ? (
                  <Button size="sm" variant="outline" disabled={retry.isPending} onClick={() => retry.mutate(f.id)} aria-label={`Try again: ${f.id}`}>
                    <RotateCcw /> Try again
                  </Button>
                ) : null}
              </li>
            ))}
          </ul>
        ) : null}
        {n.pending > 0 ? (
          <p className="text-muted">
            {n.pending === 1 ? "1 more engine is" : `${n.pending} more engines are`} still being reinstalled. You can follow it in Activity.
          </p>
        ) : null}
        {n.attention.length > 0 ? (
          <div>
            <div className="mb-1 font-medium">Still to do</div>
            <ul className="list-disc space-y-0.5 pl-5 text-muted">
              {n.attention.map((a) => (
                <li key={a}>{a}</li>
              ))}
            </ul>
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}
