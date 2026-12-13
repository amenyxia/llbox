import { useEffect, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Download, Link2, Share2, Code2, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useInstalls } from "@/lib/queries";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { CodeEditor } from "@/components/code-editor";
import { CopyBox, Notes, downloadText } from "./copy";

export type ShareKind = "recipe" | "bundle" | "model";
type Bundled = { bundle: unknown; yaml: string; notes: string[]; code?: string };
type Created = { share: { id: string; title: string }; url: string; notes: string[] };

const EXPIRY = [
  { value: "3600", label: "1 hour" },
  { value: "86400", label: "24 hours" },
  { value: "604800", label: "7 days" },
  { value: "2592000", label: "30 days" },
];

/** A "Share" button that opens the share dialog for an engine or a model. */
export function ShareButton({ kind, installId, modelId, label = "Share" }: { kind: ShareKind; installId?: string; modelId?: string; label?: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="outline" onClick={() => setOpen(true)}>
        <Share2 /> {label}
      </Button>
      <ShareDialog open={open} onOpenChange={setOpen} kind={kind} installId={installId} modelId={modelId} />
    </>
  );
}

function ShareDialog({
  open,
  onOpenChange,
  kind,
  installId,
  modelId,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  kind: ShareKind;
  installId?: string;
  modelId?: string;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open ? <Body kind={kind} installId={installId} modelId={modelId} /> : null}
    </Dialog>
  );
}

function Body({ kind, installId, modelId }: { kind: ShareKind; installId?: string; modelId?: string }) {
  const canLink = useCan("shares.create");
  const canModels = useCan("models.read");
  const canInstalls = useCan("installs.read");
  const installs = useInstalls(canInstalls).data;
  const runner = installs?.find((i) => i.id === installId)?.kind === "runner";
  const isModel = kind === "model";
  const [withModels, setWithModels] = useState(kind === "bundle");
  useEffect(() => {
    if (kind !== "model" && runner && canModels) setWithModels(true);
  }, [kind, runner, canModels]);
  const canToggle = !isModel && runner && canModels;

  const noun = isModel ? "this model's settings" : "this engine's recipe";
  return (
    <DialogContent
      wide
      title={isModel ? "Share this model" : "Share this engine"}
      description={
        isModel
          ? "Send someone this model's settings. They still need the model file itself. Passwords, keys and folder paths on your computer are removed."
          : "Send someone a recipe so they can install the same engine. Passwords, keys and folder paths on your computer are removed."
      }
    >
      <div className="space-y-4">
        {canToggle ? (
          <label className="flex items-start gap-3 text-[13px]">
            <Switch checked={withModels} onChange={setWithModels} label="Include model settings" />
            <span>
              <span className="font-medium">Include the models set up on it</span>
              <span className="block text-muted">Adds the names and settings of your models, so they get the same setup. Model files are not included.</span>
            </span>
          </label>
        ) : null}
        <Tabs defaultValue="code">
          <TabsList>
            <TabsTrigger value="code">
              <Code2 /> Copy as code
            </TabsTrigger>
            {canLink ? (
              <TabsTrigger value="link">
                <Link2 /> Share link
              </TabsTrigger>
            ) : null}
          </TabsList>
          <TabsContent value="code" className="pt-4">
            <CodeTab kind={kind} installId={installId} modelId={modelId} withModels={canToggle && withModels} noun={noun} />
          </TabsContent>
          {canLink ? (
            <TabsContent value="link" className="pt-4">
              <LinkTab kind={kind} installId={installId} modelId={modelId} withModels={canToggle && withModels} />
            </TabsContent>
          ) : null}
        </Tabs>
      </div>
    </DialogContent>
  );
}

function CodeTab({ kind, installId, modelId, withModels, noun }: { kind: ShareKind; installId?: string; modelId?: string; withModels: boolean; noun: string }) {
  const q = useQuery({
    queryKey: ["share-bundle", kind, installId ?? "", modelId ?? "", withModels],
    queryFn: () =>
      kind === "model"
        ? api.get<Bundled>(`/models/${seg(modelId ?? "")}/bundle`, { code: 1 })
        : api.get<Bundled>(`/installs/${seg(installId ?? "")}/bundle`, { code: 1, models: withModels ? 1 : undefined }),
    retry: false,
    gcTime: 0,
  });
  if (q.isPending)
    return (
      <div className="space-y-3">
        <Skeleton className="h-16" />
        <Skeleton className="h-40" />
      </div>
    );
  if (q.isError) return <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(q.error)}</p>;
  const b = q.data;
  return (
    <div className="space-y-4">
      <div className="space-y-1.5">
        <p className="text-[13px] font-medium">Code</p>
        <p className="text-xs text-muted">Paste this into Import on another llbox to get {noun}.</p>
        <CopyBox value={b.code ?? ""} label="Share code" />
      </div>
      <details className="group">
        <summary className="cursor-pointer text-[13px] font-medium text-muted select-none hover:text-fg">Show the full text (YAML)</summary>
        <div className="mt-2 space-y-2">
          <CodeEditor value={b.yaml} readOnly minHeight={160} />
          <Button size="sm" variant="outline" onClick={() => downloadText("llbox-share.yaml", b.yaml)}>
            <Download /> Download as file
          </Button>
        </div>
      </details>
      <Notes notes={b.notes} />
    </div>
  );
}

function LinkTab({ kind, installId, modelId, withModels }: { kind: ShareKind; installId?: string; modelId?: string; withModels: boolean }) {
  const [title, setTitle] = useState("");
  const [expires, setExpires] = useState("86400");
  const [max, setMax] = useState("");
  const [made, setMade] = useState<Created | null>(null);
  const create = useMutation({
    mutationFn: () =>
      api.post<Created>("/shares", {
        kind: kind === "model" ? "model" : withModels ? "bundle" : "recipe",
        install_id: kind === "model" ? undefined : installId,
        model_id: kind === "model" ? modelId : undefined,
        include_models: kind === "model" ? undefined : withModels,
        title: title.trim() || undefined,
        expires_in: Number(expires),
        max_downloads: max ? Number(max) : 0,
      }),
    onSuccess: (r) => setMade(r),
    onError: (e) => toast.error("Couldn't create the link", { description: errorMessage(e) }),
  });

  if (made)
    return (
      <div className="space-y-4">
        <div className="space-y-1.5">
          <p className="text-[13px] font-medium">Your link</p>
          <CopyBox value={made.url} label="Share link" />
        </div>
        <p className="flex items-start gap-2 rounded-[3px] bg-warn-soft px-3 py-2 text-[13px] text-warn">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" />
          <span>This link is shown only once. Copy it now. You can turn it off any time under Access → Shared links.</span>
        </p>
        {isLocalOnly(made.url) ? (
          <p className="text-[13px] text-muted">
            This address only works on this computer. To share with other people, set the public address (the one they reach llbox on) under{" "}
            <Link to="/network" className="text-accent underline underline-offset-2">Network</Link>.
          </p>
        ) : null}
        <Notes notes={made.notes} />
        <Button variant="ghost" onClick={() => setMade(null)}>Make another link</Button>
      </div>
    );

  const maxBad = max !== "" && (!/^\d+$/.test(max) || Number(max) < 1);
  return (
    <div className="space-y-4">
      <p className="text-[13px] text-muted">Anyone with the link can download this, until it expires. They can't see anything else on your computer.</p>
      <Field label="Name (optional)" htmlFor="share-title" help="Shown to whoever opens the link.">
        <Input id="share-title" value={title} maxLength={100} onChange={(e) => setTitle(e.target.value)} placeholder="e.g. My llama.cpp setup" />
      </Field>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Expires after" htmlFor="share-exp">
          <Select id="share-exp" value={expires} onChange={setExpires} options={EXPIRY} />
        </Field>
        <Field label="Limit downloads (optional)" htmlFor="share-max" error={maxBad ? "Enter a whole number, 1 or more." : undefined}>
          <Input id="share-max" inputMode="numeric" value={max} onChange={(e) => setMax(e.target.value.trim())} placeholder="No limit" />
        </Field>
      </div>
      <Button variant="primary" loading={create.isPending} disabled={maxBad} onClick={() => create.mutate()}>
        <Link2 /> Create link
      </Button>
    </div>
  );
}

/** Whether a link points at a loopback address (unreachable from other machines). */
function isLocalOnly(url: string): boolean {
  try {
    const h = new URL(url).hostname;
    return h === "localhost" || h === "[::1]" || h.startsWith("127.");
  } catch {
    return false;
  }
}
