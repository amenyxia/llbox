import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { cn, formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTrigger } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/misc";

type Plan = {
  id: string;
  name: string;
  dir: string;
  size_bytes: number;
  size_exact: boolean;
  busy: boolean;
  running: string[];
  models: { id: string; name: string }[];
};

/**
 * Remove an engine, saying exactly what goes: it is stopped if it's running,
 * its folder is deleted, and models that use it are deleted or kept as you
 * choose. The model files themselves are never touched.
 */
export function RemoveEngine({ id, name, onRemoved, trigger }: { id: string; name: string; onRemoved: () => void; trigger: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>{trigger}</DialogTrigger>
      {open ? <Body id={id} name={name} onClose={() => setOpen(false)} onRemoved={onRemoved} /> : null}
    </Dialog>
  );
}

function Item({ children }: { children: ReactNode }) {
  return <li className="flex gap-2"><span aria-hidden className="mt-2 size-1 shrink-0 rounded-full bg-muted" /><span className="min-w-0 break-words">{children}</span></li>;
}

function Body({ id, name, onClose, onRemoved }: { id: string; name: string; onClose: () => void; onRemoved: () => void }) {
  const qc = useQueryClient();
  const plan = useQuery({ queryKey: ["install", id, "removal"], queryFn: () => api.get<Plan>(`/installs/${seg(id)}/removal`), staleTime: 0, gcTime: 0 });
  const [models, setModels] = useState<"keep" | "delete">("keep");
  const p = plan.data;
  const n = p?.models.length ?? 0;
  const remove = useMutation({
    mutationFn: () => api.del<{ leftovers?: string[] } | undefined>(`/installs/${seg(id)}${n > 0 ? `?models=${models}` : ""}`),
    onSuccess: (r) => {
      toast.success(`Removed ${name}`, r?.leftovers?.length ? { description: `Couldn't clear ${r.leftovers.join(", ")}.` } : undefined);
      for (const k of ["installs", "install", "instances", "models", "scheduler"]) void qc.invalidateQueries({ queryKey: [k] });
      onRemoved();
    },
  });

  return (
    <DialogContent
      title={`Remove ${name}?`}
      description="This can't be undone, but you can install it again from the catalog."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="danger" loading={remove.isPending} disabled={!p || p.busy} onClick={() => remove.mutate()}>
            <Trash2 /> Remove
          </Button>
        </>
      }
    >
      <div className="space-y-4 text-[13px] leading-relaxed">
        {plan.isPending ? <Skeleton className="h-32" /> : null}
        {plan.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-bad">{errorMessage(plan.error)}</p> : null}
        {p?.busy ? (
          <p className="rounded-[3px] bg-warn-soft px-3 py-2 text-warn">It's still being installed or updated. Cancel that under Activity first, then remove it.</p>
        ) : null}
        {p ? (
          <>
            <div>
              <p className="mb-1 font-medium">What goes</p>
              <ul className="space-y-1 text-muted">
                {p.running.length ? <Item>It's running ({p.running.join(", ")}). It is stopped first.</Item> : null}
                <Item>
                  Its folder, <span className="font-mono break-all text-fg">{p.dir}</span> ({p.size_exact ? "" : "at least "}
                  {formatBytes(p.size_bytes)}): the program and everything it installed.
                </Item>
                <Item>Its panel layout and anything its panels saved, and its install and update history under Activity.</Item>
              </ul>
            </div>
            {n > 0 ? (
              <fieldset className="space-y-2">
                <legend className="mb-1 font-medium">
                  {n} model{n === 1 ? "" : "s"} use{n === 1 ? "s" : ""} this engine: {p.models.slice(0, 4).map((m) => m.name).join(", ")}
                  {n > 4 ? ` and ${n - 4} more` : ""}
                </legend>
                {(
                  [
                    { v: "keep", title: "Keep them", text: "They stay in your list and show as needing an engine until you install one again." },
                    { v: "delete", title: `Delete ${n === 1 ? "it" : "them"} too`, text: `Removes ${n === 1 ? "the model" : "the models"} and ${n === 1 ? "its" : "their"} settings from llbox.` },
                  ] as const
                ).map((o) => (
                  <label
                    key={o.v}
                    className={cn("flex cursor-pointer items-start gap-2.5 rounded-[3px] border p-3", models === o.v ? "border-accent bg-accent-soft" : "border-line hover:bg-raised")}
                  >
                    <input type="radio" name="models" className="mt-1 accent-[var(--color-accent)]" checked={models === o.v} onChange={() => setModels(o.v)} />
                    <span>
                      <span className="block font-medium">{o.title}</span>
                      <span className="block text-muted">{o.text}</span>
                    </span>
                  </label>
                ))}
              </fieldset>
            ) : null}
            <p className="text-muted">Your downloaded model files stay where they are.</p>
          </>
        ) : null}
        {remove.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 break-words text-bad">{errorMessage(remove.error)}</p> : null}
      </div>
    </DialogContent>
  );
}
