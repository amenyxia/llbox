import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { LogIn, PlusCircle, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Textarea } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { CopyBox } from "../shared/copy";
import type { Peer } from "./types";

export function LinkDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open ? (
        <DialogContent
          title="Link a computer"
          description="Linking connects two computers so they share accounts, keys and models. It takes a one-time code from one of them."
        >
          <Tabs defaultValue="invite">
            <TabsList>
              <TabsTrigger value="invite">
                <PlusCircle /> Add another computer
              </TabsTrigger>
              <TabsTrigger value="join">
                <LogIn /> Join
              </TabsTrigger>
            </TabsList>
            <TabsContent value="invite" className="pt-4">
              <Invite />
            </TabsContent>
            <TabsContent value="join" className="pt-4">
              <Join onDone={() => onOpenChange(false)} />
            </TabsContent>
          </Tabs>
        </DialogContent>
      ) : null}
    </Dialog>
  );
}

function useCountdown(expires: string | undefined) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (!expires) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [expires]);
  return expires ? Math.max(0, Math.round((new Date(expires).getTime() - now) / 1000)) : 0;
}

function Invite() {
  const [worker, setWorker] = useState(false);
  const make = useMutation({ mutationFn: () => api.post<{ code: string; expires_at: string }>("/mesh/invite", { worker }) });
  const left = useCountdown(make.data?.expires_at);
  const expired = !!make.data && left === 0;
  return (
    <div className="space-y-4">
      <fieldset className="space-y-2">
        <legend className="sr-only">What kind of computer</legend>
        {[
          { value: false, title: "One of my computers", body: "It shares your accounts, keys and settings." },
          {
            value: true,
            title: "A worker (a machine I don't fully trust, like a rented server)",
            body: "It can run models and recipes for you, but gets no accounts, keys or settings, can't reach your other computers, and has no web interface; you manage it from here.",
          },
        ].map((o) => (
          <label key={String(o.value)} className="flex cursor-pointer items-start gap-2 rounded-xl border border-line p-3 text-[13px]">
            <input type="radio" name="link-kind" className="mt-1" checked={worker === o.value} onChange={() => { setWorker(o.value); make.reset(); }} />
            <span>
              <span className="block font-medium">{o.title}</span>
              <span className="block text-muted">{o.body}</span>
            </span>
          </label>
        ))}
      </fieldset>
      <ol className="space-y-1.5 text-[13px] text-muted">
        <li>1. Create a code here.</li>
        <li>
          {worker
            ? "2. On the worker, run llbox link join with the code in its console (a worker has no web interface)."
            : "2. On the other computer, open llbox → Network → Link a computer → Join, and paste the code."}
        </li>
      </ol>
      {make.isError ? <p className="rounded-lg bg-warn-soft px-3 py-2 text-[13px] break-words text-warn">{errorMessage(make.error)}</p> : null}
      {make.data && !expired ? (
        <div className="space-y-2">
          <CopyBox value={make.data.code} label="Pairing code" />
          <p className="text-xs text-muted tabular">
            Works once, for {Math.floor(left / 60)}:{String(left % 60).padStart(2, "0")} more. Only share it with {worker ? "the machine you are adding" : "a computer you own"}.
          </p>
        </div>
      ) : null}
      {expired ? <p className="text-[13px] text-muted">That code expired.</p> : null}
      <Button variant={make.data && !expired ? "ghost" : "primary"} loading={make.isPending} onClick={() => make.mutate()}>
        {make.data ? "Create a new code" : "Create a code"}
      </Button>
    </div>
  );
}

function Join({ onDone }: { onDone: () => void }) {
  const qc = useQueryClient();
  const [code, setCode] = useState("");
  const [ok, setOk] = useState(false);
  const join = useMutation({
    mutationFn: () => api.post<{ peer: Peer }>("/mesh/join", { code: code.trim() }),
    onSuccess: (r) => {
      toast.success(`Linked with ${r.peer?.name ?? "the other computer"}`, { description: "Sign in again with an account from that computer." });
      onDone();
      // This computer's accounts were replaced, so the session is gone: re-check who we are.
      void qc.invalidateQueries({ queryKey: ["auth"] });
    },
  });
  return (
    <div className="space-y-4">
      <p className="text-[13px] text-muted">On the other computer, create a code under Link a computer → Add another computer, then paste it here.</p>
      <p className="text-[13px] text-muted">A worker (a rented server, say) has no web interface: it joins from its console with <code>llbox link join</code>.</p>
      <Field label="Code" htmlFor="join-code">
        <Textarea id="join-code" rows={3} value={code} spellCheck={false} autoComplete="off" className="font-mono text-[12.5px] break-all" onChange={(e) => setCode(e.target.value)} placeholder="Paste the code…" />
      </Field>
      <div className="flex items-start gap-2 rounded-xl border border-warn/30 bg-warn-soft p-3 text-[13px] text-warn">
        <TriangleAlert className="mt-0.5 size-4 shrink-0" />
        <p>
          This computer will use the accounts, keys and settings of the computers you join. Its own accounts are replaced. You'll sign in again with an account from the other computer.
        </p>
      </div>
      <label className="flex cursor-pointer items-start gap-2.5 text-[13px]">
        <input type="checkbox" checked={ok} onChange={(e) => setOk(e.target.checked)} className="mt-0.5 size-4 accent-[var(--color-accent)]" />
        <span>I understand, replace this computer's accounts</span>
      </label>
      {join.isError ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(join.error)}</p> : null}
      <Button variant="primary" loading={join.isPending} disabled={!code.trim() || !ok} onClick={() => join.mutate()}>
        Join
      </Button>
    </div>
  );
}
