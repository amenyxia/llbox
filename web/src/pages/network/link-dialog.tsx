import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { LogIn, PlusCircle, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useFeature } from "@/lib/features";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input, Textarea } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { CopyBox } from "../shared/copy";
import type { MeshStatus, Peer } from "./types";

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

export function useCountdown(expires: string | undefined) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (!expires) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [expires]);
  return expires ? Math.max(0, Math.round((new Date(expires).getTime() - now) / 1000)) : 0;
}

export type Invited = { code: string; expires_at: string; command?: string; name?: string; worker?: boolean };

/** "worker", or "worker-2", "worker-3"… when those names are taken. */
function freeWorkerName(taken: string[]): string {
  const used = new Set(taken.map((n) => n.toLowerCase()));
  if (!used.has("worker")) return "worker";
  for (let i = 2; ; i++) if (!used.has(`worker-${i}`)) return `worker-${i}`;
}

/** What the person runs on the new machine, with the time the code still works. */
export function JoinLine({ made, worker, label }: { made: Invited; worker?: boolean; label?: string }) {
  const left = useCountdown(made.expires_at);
  const line = made.command ?? `llbox join ${made.code}`;
  if (left === 0) return <p className="text-[13px] text-muted">That line expired. Make a new one.</p>;
  return (
    <div className="space-y-2">
      <CopyBox value={line} label={label ?? "Line to run on the new machine"} />
      <p className="text-xs text-muted tabular">
        Works once, for {Math.floor(left / 60)}:{String(left % 60).padStart(2, "0")} more. Only share it with {worker ? "the machine you are adding" : "a computer you own"}.
      </p>
    </div>
  );
}

const WEB_PAGE_OPTIONS = [
  { value: "same", label: "Like this computer" },
  { value: "on", label: "On, for anyone who can reach it" },
  { value: "local", label: "Only on that computer" },
  { value: "off", label: "Off (manage it from here)" },
];

function Invite() {
  const workersOn = useFeature("workers");
  const [worker, setWorker] = useState(false);
  const [name, setName] = useState("");
  const [address, setAddress] = useState("");
  const [webPage, setWebPage] = useState("same");
  const mesh = useQuery({ queryKey: ["mesh"], queryFn: () => api.get<MeshStatus>("/mesh") });
  const taken = [mesh.data?.name ?? "", ...(mesh.data?.peers ?? []).filter((p) => !p.revoked_at).map((p) => p.name)];
  const suggested = freeWorkerName(taken);
  const make = useMutation({
    mutationFn: () =>
      api.post<Invited>("/mesh/invite", {
        worker,
        name: name.trim() || (worker ? suggested : undefined),
        address: address.trim() || undefined,
        ui: !worker && webPage !== "same" ? webPage : undefined,
      }),
  });
  const reset = () => make.reset();
  return (
    <div className="space-y-4">
      {workersOn ? (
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
          <label key={String(o.value)} className="flex cursor-pointer items-start gap-2 rounded-[3px] border border-line p-3 text-[13px]">
            <input type="radio" name="link-kind" className="mt-1" checked={worker === o.value} onChange={() => { setWorker(o.value); reset(); }} />
            <span>
              <span className="block font-medium">{o.title}</span>
              <span className="block text-muted">{o.body}</span>
            </span>
          </label>
        ))}
      </fieldset>
      ) : null}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Name (optional)" htmlFor="link-name" help="Letters, digits, dashes and underscores.">
          <Input id="link-name" value={name} placeholder={worker ? suggested : "its own name"} autoComplete="off" onChange={(e) => { setName(e.target.value); reset(); }} />
        </Field>
        <Field
          label="Address your computers use to reach it (optional)"
          htmlFor="link-address"
          help={worker ? "Leave empty to use the address it connects from." : "Leave empty if it can't be reached from outside; it connects to your computers instead."}
        >
          <Input id="link-address" value={address} placeholder="203.0.113.5" spellCheck={false} autoComplete="off" onChange={(e) => { setAddress(e.target.value); reset(); }} />
        </Field>
        {!worker ? (
          <Field label="Web page on the new computer" htmlFor="link-web-page" help="Who can open llbox's web page on it.">
            <Select id="link-web-page" value={webPage} onChange={(v) => { setWebPage(v); reset(); }} options={WEB_PAGE_OPTIONS} />
          </Field>
        ) : null}
      </div>
      <ol className="space-y-1.5 text-[13px] text-muted">
        <li>1. Create the line here.</li>
        <li>2. Paste it into a terminal on the new machine. That's all: it sets itself up, starts and links.</li>
      </ol>
      {make.isError ? <p className="rounded-lg bg-warn-soft px-3 py-2 text-[13px] break-words text-warn">{errorMessage(make.error)}</p> : null}
      {make.data ? <JoinLine made={make.data} worker={worker} /> : null}
      <Button variant={make.data ? "ghost" : "primary"} loading={make.isPending} onClick={() => make.mutate()}>
        {make.data ? "Create a new line" : "Create the line"}
      </Button>
    </div>
  );
}

function Join({ onDone }: { onDone: () => void }) {
  const qc = useQueryClient();
  const [code, setCode] = useState("");
  const [ok, setOk] = useState(false);
  const join = useMutation({
    mutationFn: () => api.post<{ peer: Peer; restore?: { attention?: string[] }; restore_problem?: string }>("/mesh/join", { code: code.trim().replace(/^llbox\s+(link\s+)?join\s+/, "") }),
    onSuccess: (r) => {
      const todo = r.restore?.attention?.length ? ` ${r.restore.attention.join(" ")}` : r.restore_problem ? ` ${r.restore_problem}` : "";
      toast.success(`Linked with ${r.peer?.name ?? "the other computer"}`, { description: `Sign in again with an account from that computer.${todo}` });
      onDone();
      // This computer's accounts were replaced, so the session is gone: re-check who we are.
      void qc.invalidateQueries({ queryKey: ["auth"] });
    },
  });
  return (
    <div className="space-y-4">
      <p className="text-[13px] text-muted">This is for a computer that is already running llbox. On a new machine, run the one line that Add another computer gives you instead: it sets everything up. To use a code here, make it on the other computer under Link a computer → Add another computer (the part after <code>llbox join</code>), then paste it here.</p>
      <Field label="Code" htmlFor="join-code">
        <Textarea id="join-code" rows={3} value={code} spellCheck={false} autoComplete="off" className="font-mono text-[12.5px] break-all" onChange={(e) => setCode(e.target.value)} placeholder="Paste the code…" />
      </Field>
      <div className="flex items-start gap-2 rounded-[3px] border border-warn/30 bg-warn-soft p-3 text-[13px] text-warn">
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
