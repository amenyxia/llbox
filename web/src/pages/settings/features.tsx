import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useMe } from "@/lib/auth";
import { SERVER_FEATURES, useFeatureStates, type FeatureName } from "@/lib/features";
import { Badge } from "@/components/ui/badge";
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
    mutationFn: (v: { name: FeatureName; on: boolean }) => api.put("/settings/features", { features: { [v.name]: v.on } }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["features"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });

  return (
    <div className="space-y-4">
      <p className="text-[13px] text-muted">
        llbox starts with just the basics. Turn on what you need and its screens appear. These switches are yours: other people on this llbox keep their own, and you see the same ones on all your computers. Turning
        something off only hides it; nothing stops working, and anything you already use stays visible.
      </p>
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
                <Switch id={`feat-${f.name}`} label={f.title} checked={on} disabled={!isAccount || f.in_use || set.isPending} onChange={(v) => set.mutate({ name: f.name, on: v })} />
              </div>
            );
          })}
        </Card>
      ) : null}
      {!isAccount ? <p className="text-xs text-muted">Features are switched per person: sign in with your own account to change yours.</p> : null}
    </div>
  );
}
