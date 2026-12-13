import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTrigger } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/misc";

type Plan = { from_version: string; to_version: string; changes: string[]; recipe_hash: string; no_rebuild?: boolean; blocked?: string };

/** Where an engine's newer recipe comes from: your shared recipes, a catalog, or nowhere (just rebuild). */
export type UpdateFrom = "library" | "catalog" | undefined;

const WHAT: Record<"library" | "catalog", { who: string; label: string }> = {
  library: { who: "one of your shared recipes, and that recipe has been edited since", label: "Update to the edited recipe" },
  catalog: { who: "a catalog, and the catalog now has a newer recipe", label: "Update to the newer recipe" },
};

export function updateLabel(from: UpdateFrom) {
  return from ? WHAT[from].label : "Update";
}

/**
 * Update an engine. When there is a newer recipe (yours, or from its catalog),
 * the dialog first shows what changes: the versions and a short list of steps
 * and options that differ. Models and settings are kept.
 */
export function UpdateEngine({ id, name, from, trigger }: { id: string; name: string; from: UpdateFrom; trigger: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>{trigger}</DialogTrigger>
      {open ? <Body id={id} name={name} from={from} onClose={() => setOpen(false)} /> : null}
    </Dialog>
  );
}

function Body({ id, name, from, onClose }: { id: string; name: string; from: UpdateFrom; onClose: () => void }) {
  const qc = useQueryClient();
  const plan = useQuery({
    queryKey: ["install", id, "update-plan", from],
    queryFn: () => api.get<Plan>(`/installs/${seg(id)}/update-plan?to=${from}`),
    enabled: !!from,
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
  const update = useMutation({
    mutationFn: () => api.post(`/installs/${seg(id)}/update`, from ? { [from === "library" ? "to_library" : "to_catalog"]: true, reviewed_hash: plan.data?.recipe_hash } : undefined),
    onError: () => void (from && plan.refetch()), // it may have changed: show what it is now
    onSuccess: () => {
      toast.success("Updating. This can take a few minutes.");
      void qc.invalidateQueries({ queryKey: ["install", id] });
      void qc.invalidateQueries({ queryKey: ["installs"] });
      onClose();
    },
  });
  const p = plan.data;
  return (
    <DialogContent
      title={from ? `${updateLabel(from)}: ${name}` : `Update ${name}?`}
      description={
        from
          ? `This engine was installed from ${WHAT[from].who}. llbox switches it to the newer recipe and runs its update steps. It can take several minutes. Models and settings are kept.`
          : "llbox fetches the newest version and rebuilds it if needed. It can take several minutes. Models and settings are kept."
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" loading={update.isPending} disabled={!!from && (plan.isPending || plan.isError || !!p?.blocked)} onClick={() => update.mutate()}>
            <RefreshCw /> Update
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-[13px] leading-relaxed">
        {from && plan.isPending ? <Skeleton className="h-20" /> : null}
        {plan.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 break-words text-bad">{errorMessage(plan.error)}</p> : null}
        {p ? (
          <>
            <p className="flex flex-wrap items-center gap-1.5 font-medium">
              Version <span className="tabular">{p.from_version}</span> <ArrowRight className="size-3.5 text-muted" aria-hidden /> <span className="tabular">{p.to_version}</span>
            </p>
            {p.blocked ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 break-words text-bad">It can't be applied: {p.blocked}</p> : null}
            {p.no_rebuild && !p.blocked ? (
              <p className="rounded-[3px] bg-warn-soft px-3 py-2 text-warn">This recipe has no update steps, so nothing is built again: only how the engine starts and its options change. To rebuild it, remove the engine and install it again.</p>
            ) : null}
            {p.changes.length ? (
              <div>
                <p className="mb-1 text-muted">What's different in the recipe</p>
                <ul className="list-disc space-y-0.5 pl-5">
                  {p.changes.map((c, i) => <li key={i} className="break-words">{c}</li>)}
                </ul>
              </div>
            ) : (
              <p className="text-muted">The steps and options are the same; only the version changed.</p>
            )}
          </>
        ) : null}
        {update.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 break-words text-bad">{errorMessage(update.error)}</p> : null}
      </div>
    </DialogContent>
  );
}
