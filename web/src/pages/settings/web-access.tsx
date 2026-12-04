import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/misc";

type Mode = "on" | "local" | "off";

const OPTIONS = [
  { value: "on", label: "On", hint: "Anyone who can reach this computer's address sees the sign-in page." },
  { value: "local", label: "Only from this computer", hint: "The web interface only answers when you open it on this machine." },
  { value: "off", label: "Off", hint: "No web interface here. Manage it from another linked computer, or from a terminal." },
];

/** Who can open this computer's web interface. */
export function WebAccessCard() {
  const canRead = useCan("system.read");
  const can = useCan("settings.manage");
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["status", "ui"], queryFn: () => api.get<{ mode: Mode }>("/system/ui"), enabled: canRead });
  const [pending, setPending] = useState<Mode | null>(null);
  const save = useMutation({
    mutationFn: (mode: Mode) => api.put<{ mode: Mode }>("/system/ui", { mode }),
    onSuccess: (_d, mode) => {
      qc.invalidateQueries({ queryKey: ["status"] });
      setPending(null);
      toast.success(mode === "on" ? "Web access is on" : mode === "local" ? "Web access limited to this computer" : "Web access is off");
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const mode = q.data?.mode;
  const current = OPTIONS.find((o) => o.value === mode);

  return (
    <Card>
      <CardHeader title="Web access" description="Who can open this web interface." />
      <CardBody>
        {!canRead ? (
          <p className="text-[13px] text-muted">You don't have permission to view web access settings.</p>
        ) : q.isError ? (
          <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>
        ) : !mode ? (
          <Skeleton className="h-16" />
        ) : (
          <div className="space-y-3">
            <Select
              aria-label="Web access"
              value={mode}
              disabled={!can || save.isPending}
              options={OPTIONS.map(({ value, label }) => ({ value, label }))}
              onChange={(v) => (v === "on" ? save.mutate("on") : v !== mode ? setPending(v as Mode) : undefined)}
            />
            <p className="text-[13px] leading-relaxed text-muted">{current?.hint}</p>
            {!can ? <p className="text-[13px] text-muted">You need permission to change settings to change this.</p> : null}
          </div>
        )}
      </CardBody>
      <Dialog open={pending !== null} onOpenChange={(o) => !o && setPending(null)}>
        <DialogContent
          title={pending === "off" ? "Turn the web interface off?" : "Limit the web interface to this computer?"}
          description={
            <>
              You will lose access from this browser unless you are using it on this computer. To get back in, run <code>llbox ui on</code> on this
              computer, or change it from another linked computer. Linking with other computers keeps working.
            </>
          }
          footer={
            <>
              <Button variant="ghost" onClick={() => setPending(null)}>
                Cancel
              </Button>
              <Button variant="danger" loading={save.isPending} onClick={() => pending && save.mutate(pending)}>
                {pending === "off" ? "Turn off" : "Limit access"}
              </Button>
            </>
          }
        />
      </Dialog>
    </Card>
  );
}
