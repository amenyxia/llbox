import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useMe } from "@/lib/auth";
import { SERVER_FEATURES, useFeatureStates, type FeatureName } from "@/lib/features";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";

/** Settings → Your features: your own switches for the optional things that are hidden until you want them. */
export function FeaturesPanel() {
  const { me } = useMe();
  const isAccount = me.kind === "account";
  const qc = useQueryClient();
  const q = useFeatureStates();
  const set = useMutation({
    mutationFn: (features: Partial<Record<FeatureName, boolean>>) => api.put("/settings/features", { features }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["features"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });

  const canEdit = isAccount && !set.isPending && !!q.data?.length;
  const allEnabled = !!q.data?.every((f) => f.enabled || f.in_use);
  const isMinimal = !!q.data?.every((f) => f.in_use || !f.enabled);

  const applyPreset = (on: boolean) => {
    if (!q.data) return;
    const patch = Object.fromEntries(q.data.filter((f) => !f.in_use).map((f) => [f.name, on])) as Partial<Record<FeatureName, boolean>>;
    if (Object.keys(patch).length > 0) set.mutate(patch);
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="min-w-0 flex-1 basis-72 text-[13px] text-muted">
          llbox starts with just the basics. Turn on what you need and its screens appear. These switches are yours: other people on this llbox keep their own, and you see the same ones on all your computers. Turning
          something off only hides it; nothing stops working, and anything you already use stays visible.
        </p>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button size="sm" variant="outline" disabled={!canEdit || allEnabled} onClick={() => applyPreset(true)}>
            Enable all
          </Button>
          <Button size="sm" variant="outline" disabled={!canEdit || isMinimal} onClick={() => applyPreset(false)}>
            Minimal
          </Button>
        </div>
      </div>
      {q.isLoading ? <Skeleton className="h-64" /> : null}
      {q.error ? <p className="text-[13px] text-bad">{errorMessage(q.error)}</p> : null}
      {q.data ? (
        <Card variant="panel" className="divide-y divide-line overflow-hidden">
          {q.data.map((f) => {
            const on = f.effective;
            return (
              <div key={f.name} className="flex items-start gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <label htmlFor={`feat-${f.name}`} className="text-[14px] font-semibold">
                      {f.title}
                    </label>
                    {f.in_use ? <Badge tone="accent">in use</Badge> : null}
                  </div>
                  <p className="mt-0.5 text-[13px] text-muted">{f.description}</p>
                  {f.in_use ? <p className="mt-1 text-xs text-muted">In use by: {f.reason}. It stays on while that is the case.</p> : null}
                  {f.server_on && SERVER_FEATURES.includes(f.name) && f.server_reason ? <p className="mt-1 text-xs text-muted">{f.server_reason}.</p> : null}
                  {f.name === "linking" && on ? (
                    <p className="mt-1 text-[13px]">
                      <Link to="/network" className="text-accent hover:underline">
                        Open Network to link a computer
                      </Link>
                    </p>
                  ) : null}
                </div>
                <Switch id={`feat-${f.name}`} label={f.title} checked={on} disabled={!isAccount || f.in_use || set.isPending} onChange={(v) => set.mutate({ [f.name]: v })} />
              </div>
            );
          })}
        </Card>
      ) : null}
      {!isAccount ? <p className="text-xs text-muted">Features are switched per person: sign in with your own account to change yours.</p> : null}
    </div>
  );
}
