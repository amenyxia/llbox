import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Server, User } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useMe } from "@/lib/auth";
import {
  SERVER_FEATURES,
  featureScope,
  useFeatureStates,
  type FeatureName,
  type FeatureScope,
  type FeatureState,
} from "@/lib/features";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Switch } from "@/components/ui/switch";

/** Settings → Features: personal view toggles and server-wide capabilities, separated visually. */
export function FeaturesPanel() {
  const { me } = useMe();
  const isAccount = me.kind === "account";
  const qc = useQueryClient();
  const q = useFeatureStates();
  const [mobileScope, setMobileScope] = useState<FeatureScope>("personal");

  const set = useMutation({
    mutationFn: (features: Partial<Record<FeatureName, boolean>>) => api.put("/settings/features", { features }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["features"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });

  const all = q.data ?? [];
  const personal = all.filter((f) => featureScope(f.name) === "personal");
  const server = all.filter((f) => featureScope(f.name) === "server");

  const canEdit = isAccount && !set.isPending && all.length > 0;
  const allEnabled = all.length > 0 && all.every((f) => f.enabled || f.in_use);
  const isMinimal = all.length > 0 && all.every((f) => f.in_use || !f.enabled);

  const applyPreset = (list: FeatureState[], on: boolean) => {
    const patch = Object.fromEntries(list.filter((f) => !f.in_use).map((f) => [f.name, on])) as Partial<Record<FeatureName, boolean>>;
    if (Object.keys(patch).length > 0) set.mutate(patch);
  };

  const personalOnCount = personal.filter((f) => f.effective).length;
  const serverOnCount = server.filter((f) => f.effective).length;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="min-w-0 flex-1 basis-72 text-[13px] text-muted">
          llbox starts with just the basics. Turn on what you need and its screens appear. Turning something off only hides it; nothing stops working, and anything already in use stays visible.
        </p>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button size="sm" variant="outline" disabled={!canEdit || allEnabled} onClick={() => applyPreset(all, true)}>
            Enable all
          </Button>
          <Button size="sm" variant="outline" disabled={!canEdit || isMinimal} onClick={() => applyPreset(all, false)}>
            Minimal
          </Button>
        </div>
      </div>

      {q.isLoading ? <Skeleton className="h-64" /> : null}
      {q.error ? <p className="text-[13px] text-bad">{errorMessage(q.error)}</p> : null}

      {q.data ? (
        <>
          <div className="lg:hidden">
            <SegmentedControl
              label="Feature scope"
              value={mobileScope}
              onChange={setMobileScope}
              options={[
                { value: "personal", label: `Your view (${personalOnCount}/${personal.length})` },
                { value: "server", label: `Server-wide (${serverOnCount}/${server.length})` },
              ]}
            />
          </div>

          <div className="grid gap-4 lg:grid-cols-2 lg:items-start">
            <FeatureGroupColumn
              scope="personal"
              title="Your view"
              badge="Per account"
              description="Only changes what your account sees — other people keep their own switches, synced across your computers."
              features={personal}
              visibleOnMobile={mobileScope === "personal"}
              isAccount={isAccount}
              isPending={set.isPending}
              onToggle={(name, v) => set.mutate({ [name]: v })}
              onPreset={(on) => applyPreset(personal, on)}
            />
            <FeatureGroupColumn
              scope="server"
              title="Server-wide"
              badge="Cluster & server"
              description="Cluster, routing, and admin tools. Your switches control what you see, and items active on the server are marked below."
              features={server}
              visibleOnMobile={mobileScope === "server"}
              isAccount={isAccount}
              isPending={set.isPending}
              onToggle={(name, v) => set.mutate({ [name]: v })}
              onPreset={(on) => applyPreset(server, on)}
            />
          </div>
        </>
      ) : null}

      {!isAccount ? <p className="text-xs text-muted">Features are switched per person: sign in with your own account to change yours.</p> : null}
    </div>
  );
}

function FeatureGroupColumn({
  scope,
  title,
  badge,
  description,
  features,
  visibleOnMobile,
  isAccount,
  isPending,
  onToggle,
  onPreset,
}: {
  scope: FeatureScope;
  title: string;
  badge: string;
  description: string;
  features: FeatureState[];
  visibleOnMobile: boolean;
  isAccount: boolean;
  isPending: boolean;
  onToggle: (name: FeatureName, value: boolean) => void;
  onPreset: (on: boolean) => void;
}) {
  const isServer = scope === "server";
  const onCount = features.filter((f) => f.effective).length;
  const canEdit = isAccount && !isPending && features.length > 0;
  const allOn = features.length > 0 && features.every((f) => f.enabled || f.in_use);
  const allMin = features.length > 0 && features.every((f) => f.in_use || !f.enabled);

  return (
    <section
      aria-label={title}
      className={cn(!visibleOnMobile && "hidden lg:block")}
    >
      <Card
        variant="panel"
        className={cn(
          "overflow-hidden",
          isServer && "border-l-2 border-l-accent/70",
        )}
      >
        <div
          className={cn(
            "border-b border-line px-4 py-3",
            isServer ? "bg-accent/5" : "bg-surface/60",
          )}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              {isServer ? (
                <Server className="size-4 shrink-0 text-accent" aria-hidden />
              ) : (
                <User className="size-4 shrink-0 text-muted" aria-hidden />
              )}
              <h2 className="text-[14px] font-semibold tracking-tight">{title}</h2>
              <Badge tone={isServer ? "accent" : "neutral"}>{badge}</Badge>
            </div>
            <div className="flex items-center gap-1.5">
              <span className="font-mono text-[11px] text-muted">
                {onCount}/{features.length}
              </span>
              <Button size="sm" variant="ghost" className="h-6 px-1.5 text-[11px]" disabled={!canEdit || allOn} onClick={() => onPreset(true)}>
                All
              </Button>
              <Button size="sm" variant="ghost" className="h-6 px-1.5 text-[11px]" disabled={!canEdit || allMin} onClick={() => onPreset(false)}>
                Min
              </Button>
            </div>
          </div>
          <p className="mt-1 text-xs text-muted">{description}</p>
        </div>

        <div className="divide-y divide-line">
          {features.map((f) => {
            const on = f.effective;
            const showServerStatus = f.server_on && (isServer || SERVER_FEATURES.includes(f.name)) && f.server_reason;
            return (
              <div key={f.name} className="flex items-start gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <label htmlFor={`feat-${f.name}`} className="text-[14px] font-semibold">
                      {f.title}
                    </label>
                    {f.in_use ? <Badge tone="accent">in use</Badge> : null}
                    {!f.in_use && f.server_on && isServer ? <Badge tone="neutral">active on server</Badge> : null}
                  </div>
                  <p className="mt-0.5 text-[13px] text-muted">{f.description}</p>
                  {f.in_use ? <p className="mt-1 text-xs text-muted">In use by: {f.reason}. It stays on while that is the case.</p> : null}
                  {showServerStatus ? <p className="mt-1 text-xs text-muted">{f.server_reason}.</p> : null}
                  {f.name === "linking" && on ? (
                    <p className="mt-1 text-[13px]">
                      <Link to="/network" className="text-accent hover:underline">
                        Open Network to link a computer
                      </Link>
                    </p>
                  ) : null}
                </div>
                <Switch
                  id={`feat-${f.name}`}
                  label={f.title}
                  checked={on}
                  disabled={!isAccount || f.in_use || isPending}
                  onChange={(v) => onToggle(f.name, v)}
                />
              </div>
            );
          })}
        </div>
      </Card>
    </section>
  );
}
