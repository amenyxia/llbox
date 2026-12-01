import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Loader2, Play, RotateCcw, Square } from "lucide-react";
import { toast } from "sonner";
import { ApiError, api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstances } from "@/lib/queries";
import type { Instance, Plan } from "@/lib/types";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { PlanView } from "./plan-view";

export type RunState = "loaded" | "loading" | "idle" | "failed" | "stopped";

export type ModelRun = { state: RunState; instance?: Instance };

/** Resolve a model's live state from the instance list. */
export function runOf(instances: Instance[] | undefined, modelId: string): ModelRun {
  const x = instances?.find((i) => i.model?.id === modelId && i.state !== "stopped");
  if (!x) return { state: "stopped" };
  if (x.state === "starting") return { state: "loading", instance: x };
  if (x.state === "stopping") return { state: "loading", instance: x };
  if (x.state === "failed") return { state: "failed", instance: x };
  if (x.freed) return { state: "idle", instance: x };
  return { state: "loaded", instance: x };
}

const stateText: Record<RunState, { label: string; tone: "ok" | "accent" | "neutral" | "bad" | "warn"; hint: string }> = {
  loaded: { label: "Loaded", tone: "ok", hint: "Ready to answer requests." },
  loading: { label: "Loading", tone: "accent", hint: "Starting up; this can take a minute for large models." },
  idle: { label: "Idle", tone: "warn", hint: "Loaded, but its memory was freed while nobody uses it." },
  failed: { label: "Failed", tone: "bad", hint: "The last start failed." },
  stopped: { label: "Not loaded", tone: "neutral", hint: "Not using any memory. It loads automatically on the first request." },
};

export function StateBadge({ state }: { state: RunState }) {
  const s = stateText[state];
  return (
    <Badge tone={s.tone} title={s.hint}>
      <StatusDot tone={s.tone} pulse={state === "loading"} />
      {s.label}
    </Badge>
  );
}

export function useModelRun(modelId: string): ModelRun {
  const { data } = useInstances();
  return runOf(data, modelId);
}

type StartResult = { plan?: Plan };

/** Load or unload a model, with the plan toast and the "Load anyway" flow. */
export function useModelControls(modelId: string) {
  const qc = useQueryClient();
  const [blocked, setBlocked] = useState<Plan | null>(null);
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["instances"] });
    qc.invalidateQueries({ queryKey: ["scheduler"] });
  };
  const load = useMutation({
    mutationFn: async (force: boolean) => {
      try {
        return await api.post<StartResult>(`/models/${seg(modelId)}/start`, undefined, force ? { force: 1 } : undefined);
      } catch (e) {
        if (e instanceof ApiError && e.status === 409 && e.code === "wont_fit") {
          const plan = (e.body as { plan?: Plan })?.plan;
          if (plan) {
            setBlocked(plan);
            return null;
          }
        }
        throw e;
      }
    },
    onSuccess: (r) => {
      if (!r) return;
      setBlocked(null);
      const p = r.plan;
      if (p?.already_loaded) toast.info(`${modelId} is already loaded.`);
      else {
        const dl = p?.notes?.find((n) => n.includes("downloaded first"));
        toast.success(dl ? `Downloading and loading ${modelId}` : `Loading ${modelId}`, {
          description: [dl, p?.summary || "It will be ready in a moment."].filter(Boolean).join(" "),
        });
      }
      refresh();
    },
    onError: (e) => toast.error(`Couldn't load ${modelId}`, { description: errorMessage(e) }),
  });
  const unload = useMutation({
    mutationFn: (instanceId: string) => api.post(`/instances/${instanceId.split("/").map(seg).join("/")}/stop`),
    onSuccess: () => {
      toast.success(`Unloaded ${modelId}`);
      refresh();
    },
    onError: (e) => toast.error(`Couldn't unload ${modelId}`, { description: errorMessage(e) }),
  });
  const dialog = (
    <Dialog open={!!blocked} onOpenChange={(o) => !o && setBlocked(null)}>
      <DialogContent
        title="This model won't fit right now"
        description="llbox estimates there isn't enough free memory. You can still try; it may be slow or fail to start."
        footer={
          <>
            <Button variant="ghost" onClick={() => setBlocked(null)}>
              Cancel
            </Button>
            <Button variant="danger" loading={load.isPending} onClick={() => load.mutate(true)}>
              Load anyway
            </Button>
          </>
        }
      >
        {blocked ? <PlanView plan={blocked} /> : null}
      </DialogContent>
    </Dialog>
  );
  return { load, unload, dialog };
}

/** The Load / Unload button for one model. */
export function LoadButton({ modelId, size = "sm" }: { modelId: string; size?: "sm" | "md" }) {
  const can = useCan("models.load");
  const run = useModelRun(modelId);
  const { load, unload, dialog } = useModelControls(modelId);
  if (!can) return null;
  const busy = run.state === "loading";
  return (
    <>
      {run.state === "failed" ? (
        <Button size={size} variant="primary" loading={load.isPending} onClick={() => load.mutate(false)}>
          <RotateCcw /> Try again
        </Button>
      ) : run.state === "loaded" || run.state === "idle" || (busy && run.instance) ? (
        <Button
          size={size}
          variant="outline"
          loading={unload.isPending}
          disabled={busy && run.instance?.state === "stopping"}
          onClick={() => run.instance && unload.mutate(run.instance.id)}
        >
          {busy ? <Loader2 className="animate-spin" /> : <Square />} {busy ? "Cancel" : "Unload"}
        </Button>
      ) : (
        <Button size={size} variant="primary" loading={load.isPending} onClick={() => load.mutate(false)}>
          <Play /> Load
        </Button>
      )}
      {dialog}
    </>
  );
}
