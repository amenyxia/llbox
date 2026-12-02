import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, Gauge, KeyRound, Pencil, Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useSystem } from "@/lib/queries";
import type { ApiKey } from "@/lib/types";
import { copyText, formatDate, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm, Dialog, DialogClose, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Code, Empty, Skeleton, Table } from "@/components/ui/misc";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";
import { KeyDetailDialog } from "./key-detail";
import { PatternInput } from "./shared";

type Capability = { name: string; description: string };
type Routes = { models: { model: string; name: string; protocols: string[] }[]; mounts: { name: string }[] };

/** A value that follows `value` after it has stopped changing for `ms`. */
function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}

/** The model names a key with these grants can use, as the gateway itself would list them. */
function ModelPreview({ models, protocols, choose }: { models: string[]; protocols: string[]; choose: boolean }) {
  const grants = useDebounced({ models, protocols, mounts: [], nodes: [], capabilities: [], choose_computer: choose }, 300);
  const q = useQuery({
    queryKey: ["status", "key-preview", grants],
    queryFn: async () => (await api.post<{ models: string[] }>("/keys/preview-models", { grants })).models,
    placeholderData: (prev) => prev,
    retry: false,
  });
  const shown = 40;
  const list = q.data ?? [];
  return (
    <div className="space-y-1.5 rounded-xl border border-line bg-raised/40 p-3" aria-live="polite">
      <div className="text-[13px] font-medium">This key can use</div>
      {q.error ? (
        <p className="text-xs text-bad">{errorMessage(q.error)}</p>
      ) : q.isLoading ? (
        <Skeleton className="h-6" />
      ) : list.length === 0 ? (
        <p className="text-xs text-muted">No models right now. Check the patterns above, and that a model is installed.</p>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {list.slice(0, shown).map((m) => (
            <span key={m} className="max-w-full truncate rounded-md border border-line bg-surface px-2 py-0.5 font-mono text-[12px]">
              {m}
            </span>
          ))}
          {list.length > shown ? <span className="px-1 py-0.5 text-xs text-muted">and {list.length - shown} more</span> : null}
        </div>
      )}
    </div>
  );
}

const KEEP = "keep";
const EXPIRY = [
  { v: "30", label: "30 days" },
  { v: "90", label: "90 days" },
  { v: "365", label: "1 year" },
  { v: "never", label: "Never" },
];

function keyStatus(k: ApiKey): { label: string; tone: "ok" | "bad" | "warn" } {
  if (k.revoked_at) return { label: "Revoked", tone: "bad" };
  if (k.expires_at && new Date(k.expires_at) < new Date()) return { label: "Expired", tone: "warn" };
  return { label: "Active", tone: "ok" };
}

function reach(k: ApiKey): string[] {
  const g = k.grants;
  const out: string[] = [];
  if (g.models.length) out.push(g.models.includes("*") ? "All models" : `Models: ${g.models.join(", ")}`);
  if (g.mounts.length) out.push(`Apps: ${g.mounts.join(", ")}`);
  if (g.capabilities.length) out.push(`Can manage llbox (${g.capabilities.length} permissions)`);
  return out;
}

/** "host:port" the gateway is reachable at, from this browser's point of view. */
function gatewayBase(listen: string | undefined): string {
  const port = listen?.split(":").pop();
  const host = window.location.hostname || "localhost";
  return `http://${host.includes(":") ? `[${host}]` : host}${port ? `:${port}` : ""}`;
}

export function KeysPanel() {
  const { me } = useMe();
  const admin = useCan("keys.admin");
  const limitsOn = useFeature("limits");
  const [all, setAll] = useState(false);
  const [detail, setDetail] = useState<ApiKey | null>(null);
  const [editing, setEditing] = useState<ApiKey | null>(null);
  const [created, setCreated] = useState<{ key: ApiKey; secret: string } | null>(null);
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["keys", all],
    queryFn: async () => (await api.get<{ keys: ApiKey[] }>("/keys", all ? { all: 1 } : undefined)).keys,
  });
  const revoke = useMutation({
    mutationFn: (id: string) => api.del(`/keys/${seg(id)}`),
    onSuccess: () => {
      toast.success("Key revoked. It stops working immediately.");
      qc.invalidateQueries({ queryKey: ["keys"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const keys = q.data ?? [];
  const mine = (k: ApiKey) => k.owner_id === me.account?.id;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <p className="min-w-0 basis-full text-[13px] text-muted lg:basis-0 lg:flex-1">
          An API key is a password for programs and apps — chat tools, scripts, coding assistants — so they can use your models without your own login.
        </p>
        {admin ? (
          <label className="flex items-center gap-2 text-[13px]">
            <Switch checked={all} onChange={setAll} label="Show everyone's keys" /> Everyone's keys
          </label>
        ) : null}
        <CreateKeyDialog onCreated={(r) => setCreated(r)} />
      </div>
      <Card>
        {q.isLoading ? (
          <div className="space-y-2 p-4">
            <Skeleton className="h-10" />
            <Skeleton className="h-10" />
          </div>
        ) : q.error ? (
          <Empty title="Couldn't load keys">{errorMessage(q.error)}</Empty>
        ) : keys.length === 0 ? (
          <Empty icon={<KeyRound />} title="No API keys yet">
            Create one to connect an app, script or chat tool to your models.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <th>Name</th>
                <th className="hidden md:table-cell">Can reach</th>
                <th className="hidden sm:table-cell">Expires</th>
                <th className="hidden lg:table-cell">Last used</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => {
                const st = keyStatus(k);
                const r = reach(k);
                return (
                  <tr key={k.id}>
                    <td className="max-w-48">
                      <div className="truncate font-medium">
                        {k.name}
                        {all && !mine(k) ? <Badge className="ml-2">someone else's</Badge> : null}
                      </div>
                      <div className="truncate font-mono text-xs text-faint">{k.prefix.replace(/…+$/, "")}…</div>
                    </td>
                    <td className="hidden max-w-64 md:table-cell">
                      <div className="truncate text-muted">{r.length ? r.join(" · ") : "Nothing"}</div>
                      {k.allow_cidrs.length ? <div className="truncate text-xs text-faint">Only from {k.allow_cidrs.join(", ")}</div> : null}
                    </td>
                    <td className="hidden whitespace-nowrap text-muted sm:table-cell">{k.expires_at ? formatDate(k.expires_at).split(",")[0] : "Never"}</td>
                    <td className="hidden whitespace-nowrap text-muted lg:table-cell">
                      {k.last_used_at ? (
                        <Tooltip content={k.last_used_ip}>
                          <span>{timeAgo(k.last_used_at)}</span>
                        </Tooltip>
                      ) : (
                        "Never"
                      )}
                    </td>
                    <td>
                      <Badge tone={st.tone}>{st.label}</Badge>
                    </td>
                    <td className="whitespace-nowrap text-right">
                      {!k.revoked_at ? (
                        <>
                          <Button size="sm" variant="ghost" aria-label={`${limitsOn ? "Usage and limits" : "Usage"} for ${k.name}`} onClick={() => setDetail(k)}>
                            <Gauge /> <span className="hidden sm:inline">{limitsOn ? "Usage & limits" : "Usage"}</span>
                          </Button>
                          <Button size="sm" variant="ghost" aria-label={`Edit ${k.name}`} onClick={() => setEditing(k)}>
                            <Pencil /> <span className="hidden sm:inline">Edit</span>
                          </Button>
                          <Confirm
                            trigger={
                              <Button size="icon-sm" variant="ghost" aria-label={`Revoke ${k.name}`}>
                                <Trash2 />
                              </Button>
                            }
                            title={`Revoke "${k.name}"?`}
                            description="Anything using this key stops working right away. This can't be undone — create a new key if you need one again."
                            confirmLabel="Revoke key"
                            danger
                            onConfirm={() => revoke.mutateAsync(k.id)}
                          />
                        </>
                      ) : null}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        )}
      </Card>
      <Dialog open={!!detail} onOpenChange={(o) => !o && setDetail(null)}>
        {detail ? <KeyDetailDialog apiKey={detail} /> : null}
      </Dialog>
      {editing ? <KeyDialog key={editing.id} open onOpenChange={(o) => !o && setEditing(null)} existing={editing} /> : null}
      <Dialog open={!!created} onOpenChange={(o) => !o && setCreated(null)}>
        {created ? <SecretBody apiKey={created.key} secret={created.secret} /> : null}
      </Dialog>
    </div>
  );
}

function SecretBody({ apiKey, secret }: { apiKey: ApiKey; secret: string }) {
  const sys = useSystem();
  const [done, setDone] = useState<string>("");
  const base = gatewayBase(sys.data?.listen.gateway);
  const model = apiKey.grants.models.find((m) => !m.startsWith("re:") && !/[*?[]/.test(m)) ?? "MODEL_NAME";
  const curl = `curl ${base}/v1/chat/completions \\\n  -H "Authorization: Bearer ${secret}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model": "${model}", "messages": [{"role": "user", "content": "Hello!"}]}'`;
  const copy = async (what: string, text: string) => {
    if (await copyText(text)) {
      setDone(what);
      setTimeout(() => setDone(""), 1800);
    } else toast.error("Couldn't copy — select the text and copy it by hand.");
  };
  return (
    <DialogContent
      wide
      title="Your new API key"
      description="Copy it now. For your safety it is shown only once — if you lose it, create a new key."
      footer={
        <DialogClose asChild>
          <Button variant="primary">I've saved it</Button>
        </DialogClose>
      }
    >
      <div className="space-y-4">
        <div className="space-y-1.5">
          <div className="text-[13px] font-medium">Secret key for “{apiKey.name}”</div>
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 rounded-lg border border-line bg-raised px-3 py-2 font-mono text-[12.5px] break-all">{secret}</code>
            <Button variant="outline" onClick={() => copy("secret", secret)} aria-label="Copy key">
              {done === "secret" ? <Check /> : <Copy />} {done === "secret" ? "Copied" : "Copy"}
            </Button>
          </div>
        </div>
        <div className="space-y-1.5">
          <div className="flex items-center justify-between">
            <div className="text-[13px] font-medium">Try it from a terminal</div>
            <Button size="sm" variant="ghost" onClick={() => copy("curl", curl)}>
              {done === "curl" ? <Check /> : <Copy />} Copy
            </Button>
          </div>
          <Code>{curl}</Code>
          <p className="text-xs leading-relaxed text-muted">
            Most apps ask for a "base URL" and a "key": use <code className="font-mono">{base}/v1</code> and the secret above. The address uses this browser's view of the
            node; from another computer, swap in this machine's name or IP.
          </p>
        </div>
      </div>
    </DialogContent>
  );
}

function CreateKeyDialog({ onCreated }: { onCreated: (r: { key: ApiKey; secret: string }) => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="primary" onClick={() => setOpen(true)}>
        <Plus /> New key
      </Button>
      {open ? <KeyDialog open onOpenChange={setOpen} onCreated={onCreated} /> : null}
    </>
  );
}

/** Create a key, or (with `existing`) change what one can do. A key's secret is never shown again. */
function KeyDialog({
  open,
  onOpenChange,
  existing,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  existing?: ApiKey;
  onCreated?: (r: { key: ApiKey; secret: string }) => void;
}) {
  const { me } = useMe();
  const canModels = useCan("models.read");
  const qc = useQueryClient();
  const g = existing?.grants;

  const [name, setName] = useState(existing?.name ?? "");
  const [models, setModels] = useState<string[]>(g ? g.models : ["*"]);
  const [mounts, setMounts] = useState<string[]>(g?.mounts ?? []);
  const [protocols, setProtocols] = useState<string[]>(g?.protocols ?? []);
  const [choose, setChoose] = useState(g?.choose_computer ?? true);
  const [caps, setCaps] = useState<string[]>(g?.capabilities ?? []);
  const [manage, setManage] = useState((g?.capabilities.length ?? 0) > 0);
  const [expiry, setExpiry] = useState(existing ? KEEP : "90");
  const [cidrs, setCidrs] = useState((existing?.allow_cidrs ?? []).join(", "));

  const routes = useQuery({ queryKey: ["status", "routes"], queryFn: () => api.get<Routes>("/routes"), enabled: open && canModels });
  const capList = useQuery({
    queryKey: ["capabilities"],
    queryFn: async () => (await api.get<{ capabilities: Capability[] }>("/capabilities")).capabilities,
    enabled: open,
    staleTime: 5 * 60_000,
  });
  const mine = useMemo(() => (capList.data ?? []).filter((c) => me.capabilities.includes(c.name)), [capList.data, me.capabilities]);

  const create = useMutation({
    mutationFn: async () => {
      const body = {
        name: name.trim(),
        grants: { models, protocols, mounts, nodes: g?.nodes ?? [], choose_computer: choose, capabilities: manage ? caps : [] },
        allow_cidrs: cidrs
          .split(/[\s,]+/)
          .filter(Boolean)
          .map((a) => (a.includes("/") ? a : `${a}/${a.includes(":") ? 128 : 32}`)),
        ...(expiry === KEEP ? {} : { expires_at: expiry === "never" ? null : new Date(Date.now() + Number(expiry) * 86400e3).toISOString() }),
      };
      if (existing) {
        await api.patch(`/keys/${seg(existing.id)}`, body);
        return null;
      }
      return api.post<{ key: ApiKey; secret: string }>("/keys", body);
    },
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ["keys"] });
      onOpenChange(false);
      if (r) onCreated?.(r);
      else toast.success("Key updated. The change applies right away.");
    },
    onError: (e) => {
      const m = errorMessage(e);
      toast.error(m.startsWith("allow_cidrs") ? "One of the addresses isn't valid. Use something like 192.168.1.0/24 or 10.0.0.5." : m);
    },
  });

  const nothing = models.length === 0 && mounts.length === 0 && !(manage && caps.length);
  const toggle = <T,>(list: T[], v: T) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        wide
        title={existing ? `Edit “${existing.name}”` : "Create an API key"}
        description={existing ? "Change what this key may use. The secret stays the same and isn't shown again." : "Choose what this key may use. You can always revoke it later."}
        footer={
          <>
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button variant="primary" loading={create.isPending} disabled={!name.trim() || nothing} onClick={() => create.mutate()}>
              {existing ? "Save changes" : "Create key"}
            </Button>
          </>
        }
      >
        <div className="space-y-5">
          <Field label="Name" htmlFor="key-name" help="Something that tells you where it's used, like “Laptop chat app”.">
            <Input id="key-name" value={name} onChange={(e) => setName(e.target.value)} autoFocus placeholder="My chat app" />
          </Field>

          <Field
            label="Models it can use"
            help="Names or patterns. “*” means every model, “qwen*” every model starting with qwen. Start a pattern with re: to write a regular expression, like re:^qwen3-(8|14)b$. A pattern can name a computer: “d:qwen*” means only on the computer whose prefix is d. Leave empty to allow none."
          >
            <PatternInput
              label="Model pattern"
              value={models}
              onChange={setModels}
              placeholder="e.g. qwen*"
              suggestions={["*", ...(routes.data?.models.map((m) => m.model) ?? [])].slice(0, 12)}
            />
          </Field>

          {models.length > 0 ? <ModelPreview models={models} protocols={protocols} choose={choose} /> : null}

          <div className="flex items-start justify-between gap-3 rounded-xl border border-line p-3">
            <label htmlFor="key-choose" className="min-w-0 text-[13px] font-medium">
              Let apps pick which computer runs the model
              <span className="block text-xs font-normal text-muted">
                With this on, an app can ask for “d:qwen3” to use one computer (its prefix is on the Network page), and gets an error if that computer is offline. Off: it only
                names the model, and llbox picks a computer that has it and moves on to another if one is down.
              </span>
            </label>
            <Switch id="key-choose" checked={choose} onChange={setChoose} label="Let apps pick which computer runs the model" />
          </div>

          {(routes.data?.mounts.length ?? 0) > 0 || mounts.length > 0 ? (
            <Field label="Apps it can open" help="Web apps installed on this node (like an image tool).">
              <PatternInput label="App name" value={mounts} onChange={setMounts} placeholder="app name" suggestions={routes.data?.mounts.map((m) => m.name)} />
            </Field>
          ) : null}

          <Field label="Which kinds of clients" help="Leave both off to allow any. OpenAI-style covers most apps; Anthropic-style is for Claude-compatible tools.">
            <div className="flex flex-wrap gap-4 text-[13px]">
              {[
                ["openai", "OpenAI-style apps"],
                ["anthropic", "Anthropic-style apps"],
              ].map(([v, l]) => (
                <label key={v} className="flex items-center gap-2">
                  <input type="checkbox" className="size-4 accent-[var(--color-accent)]" checked={protocols.includes(v!)} onChange={() => setProtocols(toggle(protocols, v!))} /> {l}
                </label>
              ))}
            </div>
          </Field>

          <Field label="Expires">
            <div className="flex flex-wrap gap-2">
              {(existing ? [{ v: KEEP, label: existing.expires_at ? `Keep (${formatDate(existing.expires_at).split(",")[0]})` : "Keep (never)" }, ...EXPIRY] : EXPIRY).map((e) => (
                <Button key={e.v} type="button" size="sm" variant={expiry === e.v ? "primary" : "outline"} onClick={() => setExpiry(e.v)}>
                  {e.label}
                </Button>
              ))}
            </div>
            {expiry === "never" ? <p className="text-xs text-warn">A key that never expires is risky if it leaks. Prefer a limit you can renew.</p> : null}
          </Field>

          <Field label="Only from these addresses (optional)" htmlFor="key-cidr" help="Lock the key to your network, e.g. 192.168.1.0/24, 10.0.0.5. Leave empty to allow any address.">
            <Input id="key-cidr" value={cidrs} onChange={(e) => setCidrs(e.target.value)} placeholder="192.168.1.0/24" />
          </Field>

          {mine.length > 0 ? (
            <div className="space-y-2 rounded-xl border border-line p-3">
              <label className="flex items-center justify-between gap-3 text-[13px] font-medium">
                <span>
                  Let it manage llbox itself
                  <span className="block text-xs font-normal text-muted">For automation that loads models, installs engines and so on. Most keys don't need this.</span>
                </span>
                <Switch checked={manage} onChange={setManage} label="Let it manage llbox" />
              </label>
              {manage ? (
                <div className="grid gap-1.5 pt-1 sm:grid-cols-2">
                  {mine.map((c) => (
                    <label key={c.name} className="flex items-start gap-2 text-[13px]">
                      <input type="checkbox" className="mt-0.5 size-4 accent-[var(--color-accent)]" checked={caps.includes(c.name)} onChange={() => setCaps(toggle(caps, c.name))} />
                      <span>
                        {c.description}
                        <span className="block font-mono text-[11px] text-faint">{c.name}</span>
                      </span>
                    </label>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}

          {nothing ? <p className="text-xs text-warn">This key couldn't reach anything yet. Add at least one model, app or permission.</p> : null}
        </div>
      </DialogContent>
    </Dialog>
  );
}
