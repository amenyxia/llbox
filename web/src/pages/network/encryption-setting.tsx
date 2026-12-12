import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Lock, LockOpen } from "lucide-react";
import { toast } from "sonner";
import { ApiError, api, errorMessage, seg } from "@/lib/api";
import { useManaged } from "@/lib/managed";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";
import { hostOf, isPrivateHost, type Peer } from "./types";

type Mode = "auto" | "always" | "off";

const OPTIONS = [
  { value: "auto", label: "Automatic", hint: "Encrypted when it crosses the internet. Not needed on your home network or VPN." },
  { value: "always", label: "Always encrypted", hint: "Encrypted everywhere, even at home." },
  { value: "off", label: "Never encrypted", hint: "Anyone between these computers can read what is sent." },
];

/** Whether the connection to a computer is encrypted right now, and where it is reached. */
export function EncryptionState({ peer }: { peer: Peer }) {
  if (!peer.in_use) return null;
  const encrypted = peer.in_use_encrypted;
  const priv = isPrivateHost(hostOf(peer.in_use));
  const badge = (
    <Badge tone={encrypted ? "ok" : "neutral"}>
      {encrypted ? <Lock /> : <LockOpen />} {encrypted ? "Encrypted" : "Not encrypted"}
    </Badge>
  );
  if (encrypted) return badge;
  return (
    <Tooltip content={priv ? "Not needed here: this is your own network. Choose “Always encrypted” under Advanced to encrypt it anyway." : "This connection crosses the internet without encryption."}>
      <span>{badge}</span>
    </Tooltip>
  );
}

/** Choose how this computer talks to that one. Turning encryption off across the internet asks first. */
export function EncryptionSetting({ peer, canManage }: { peer: Peer; canManage: boolean }) {
  const qc = useQueryClient();
  const current = (peer.encryption || "auto") as Mode;
  const [asking, setAsking] = useState<{ mode: Mode; message: string } | null>(null);
  const save = useMutation({
    mutationFn: async ({ mode, confirm }: { mode: Mode; confirm: boolean }) => {
      try {
        await api.put(`/mesh/peers/${seg(peer.id)}/encryption`, { mode, confirm });
      } catch (e) {
        if (e instanceof ApiError && e.code === "confirm_needed") {
          setAsking({ mode, message: e.message });
          return false;
        }
        throw e;
      }
      return true;
    },
    onSuccess: (done) => {
      if (!done) return;
      setAsking(null);
      toast.success("Saved");
      void qc.invalidateQueries({ queryKey: ["mesh"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <div className="space-y-1.5">
      <p className="text-xs font-medium text-muted">Encryption</p>
      <p className="text-xs text-muted">
        How this computer talks to {peer.name}. Only changes what this computer sends; {peer.name} chooses for itself.
      </p>
      <Select
        aria-label={`Encryption for ${peer.name}`}
        value={current}
        options={OPTIONS}
        disabled={!canManage || save.isPending}
        onChange={(v) => v !== current && save.mutate({ mode: v as Mode, confirm: false })}
      />
      <Dialog open={asking !== null} onOpenChange={(o) => !o && setAsking(null)}>
        {asking ? (
          <DialogContent
            title={`Send to ${peer.name} without encryption?`}
            description={`${asking.message} This connection crosses the internet.`}
            footer={
              <>
                <Button variant="ghost" onClick={() => setAsking(null)}>
                  Cancel
                </Button>
                <Button variant="danger" loading={save.isPending} onClick={() => save.mutate({ mode: asking.mode, confirm: true })}>
                  Turn encryption off
                </Button>
              </>
            }
          />
        ) : null}
      </Dialog>
    </div>
  );
}

/**
 * Whether this computer accepts unencrypted links from the internet. It can
 * only be changed on this computer itself, so it is hidden while another
 * computer is being managed.
 */
export function ReceiverEncryptionSetting({ canManage }: { canManage: boolean }) {
  const { remote } = useManaged();
  const qc = useQueryClient();
  const [asking, setAsking] = useState<string | null>(null);
  const q = useQuery({ queryKey: ["mesh", "encryption"], queryFn: () => api.get<{ mode: string }>("/mesh/encryption"), enabled: !remote });
  const save = useMutation({
    mutationFn: async ({ mode, confirm }: { mode: string; confirm: boolean }) => {
      try {
        await api.put("/mesh/encryption", { mode, confirm });
      } catch (e) {
        if (e instanceof ApiError && e.code === "confirm_needed") {
          setAsking(e.message);
          return false;
        }
        throw e;
      }
      return true;
    },
    onSuccess: (done) => {
      if (!done) return;
      setAsking(null);
      toast.success("Saved");
      void qc.invalidateQueries({ queryKey: ["mesh"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  if (remote || (q.isError && !q.data)) return null;
  const accepting = q.data?.mode === "optional";
  return (
    <details className="rounded-[3px] border border-line px-3 py-2 text-[13px]">
      <summary className="cursor-pointer select-none text-xs font-medium text-muted">Advanced</summary>
      <div className="mt-2 flex items-start justify-between gap-3">
        {q.isPending ? (
          <Skeleton className="h-10 w-full" />
        ) : (
          <>
            <label htmlFor="accept-plain" className="min-w-0 font-medium">
              Accept unencrypted links from the internet
              <span className="block text-xs font-normal text-muted">
                Off (recommended): other computers must encrypt when they reach this one over the internet. Turn it on only for a computer that can't encrypt. Links on your own
                network are never affected.
              </span>
            </label>
            <Switch
              id="accept-plain"
              checked={accepting}
              disabled={!canManage || save.isPending}
              label="Accept unencrypted links from the internet"
              onChange={(on) => save.mutate({ mode: on ? "optional" : "required", confirm: false })}
            />
          </>
        )}
      </div>
      <Dialog open={asking !== null} onOpenChange={(o) => !o && setAsking(null)}>
        {asking ? (
          <DialogContent
            title="Accept unencrypted links?"
            description={`${asking} Computers on the internet will be able to connect to this one without encryption.`}
            footer={
              <>
                <Button variant="ghost" onClick={() => setAsking(null)}>
                  Cancel
                </Button>
                <Button variant="danger" loading={save.isPending} onClick={() => save.mutate({ mode: "optional", confirm: true })}>
                  Accept unencrypted links
                </Button>
              </>
            }
          />
        ) : null}
      </Dialog>
    </details>
  );
}
