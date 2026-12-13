import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, ChevronRight, Copy, Gauge, KeyRound, Pencil, Plus, Search, Trash2, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useSystem } from "@/lib/queries";
import type { Account, ApiKey } from "@/lib/types";
import { cn, copyText, formatDate, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm, Dialog, DialogClose, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Code, Empty, Skeleton, Table } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";
import { KeyDetailDialog } from "./key-detail";
import { ModelPreview } from "./key-preview";
import { PatternInput } from "./shared";

type Capability = { name: string; description: string };
type Routes = { models: { model: string; name: string; protocols: string[] }[]; mounts: { name: string }[] };
type StatusFilter = "active" | "inactive" | "all";
type TemplateId = "chat" | "mcp" | "readonly" | "admin";
type McpSnippetTab = "http" | "stdio";

const MCP_SNIPPET_TABS: readonly { value: McpSnippetTab; label: string }[] = [
  { value: "http", label: "Streamable HTTP" },
  { value: "stdio", label: "Desktop / CLI (stdio)" },
];

const STATUS_OPTIONS: readonly { value: StatusFilter; label: string }[] = [
  { value: "active", label: "Active" },
  { value: "inactive", label: "Revoked / Expired" },
  { value: "all", label: "All" },
];

const MCP_CAPS = ["system.read", "models.read", "models.edit", "models.load", "installs.read", "files.read", "history.read"] as const;
const READ_ONLY_CAPS = ["system.read", "models.read", "installs.read", "files.read", "history.read"] as const;
const KEY_TEMPLATES: { id: TemplateId; label: string; hint: string }[] = [
  { id: "chat", label: "Chat / Gateway only", hint: "Models only, no management access" },
  { id: "mcp", label: "MCP", hint: "Models + MCP tools for Claude Desktop, Cursor & Windsurf" },
  { id: "readonly", label: "Read-only", hint: "Inspect status, models and history" },
  { id: "admin", label: "Full admin", hint: "All models and management scopes" },
];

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
  const local = host === "127.0.0.1" || host === "localhost" || host === "::1";
  const proto = local ? "http:" : window.location.protocol;
  return `${proto}//${host.includes(":") ? `[${host}]` : host}${port ? `:${port}` : ""}`;
}

export function KeysPanel() {
  const { me } = useMe();
  const admin = useCan("keys.admin");
  const canAccounts = useCan("accounts.manage");
  const canManageSettings = useCan("settings.manage");
  const limitsOn = useFeature("limits");
  const opsOn = useFeature("ops");
  const [all, setAll] = useState(false);
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState<StatusFilter>("active");
  const [detail, setDetail] = useState<ApiKey | null>(null);
  const [editing, setEditing] = useState<ApiKey | null>(null);
  const [created, setCreated] = useState<{ key: ApiKey; secret: string } | null>(null);
  const [prefixDraft, setPrefixDraft] = useState<string | null>(null);
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["keys", all],
    queryFn: async () => (await api.get<{ keys: ApiKey[] }>("/keys", all ? { all: 1 } : undefined)).keys,
  });
  const accountsQ = useQuery({
    queryKey: ["accounts"],
    queryFn: async () => (await api.get<{ accounts: Account[] }>("/accounts")).accounts,
    enabled: all && canAccounts,
    staleTime: 60_000,
  });
  const prefixQ = useQuery({
    queryKey: ["keys", "prefix"],
    enabled: canManageSettings && opsOn,
    queryFn: () => api.get<{ prefix: string; default: string }>("/keys/prefix"),
  });
  const savePrefix = useMutation({
    mutationFn: (prefix: string) => api.put<{ prefix: string }>("/keys/prefix", { prefix }),
    onSuccess: (res) => {
      toast.success(`Key prefix set to ${res.prefix}`);
      setPrefixDraft(null);
      qc.invalidateQueries({ queryKey: ["keys"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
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
  const ownerNames = useMemo(() => {
    const m = new Map<string, string>();
    if (me.account) m.set(me.account.id, me.account.username);
    for (const a of accountsQ.data ?? []) m.set(a.id, a.username);
    return m;
  }, [accountsQ.data, me.account]);
  const query = search.trim().toLowerCase();
  const filteredKeys = useMemo(
    () =>
      keys.filter((k) => {
        const st = keyStatus(k);
        if (status === "active" && st.label !== "Active") return false;
        if (status === "inactive" && st.label === "Active") return false;
        if (!query) return true;
        const owner = (ownerNames.get(k.owner_id) ?? "").toLowerCase();
        return (
          k.name.toLowerCase().includes(query) ||
          k.prefix.toLowerCase().includes(query) ||
          owner.includes(query) ||
          k.owner_id.toLowerCase().includes(query)
        );
      }),
    [keys, status, query, ownerNames],
  );
  const savedPrefix = prefixQ.data?.prefix ?? "llb_";
  const prefixValue = prefixDraft ?? savedPrefix;
  const prefixDirty = prefixDraft !== null && prefixDraft.trim() !== savedPrefix;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2.5">
          <div className="relative w-full sm:w-56">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint" />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search name, prefix, owner…"
              aria-label="Search API keys"
              className="h-8 pr-7 pl-8 text-[13px]"
            />
            {search ? (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => setSearch("")}
                className="absolute top-1/2 right-1.5 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
              >
                <X className="size-3.5" />
              </button>
            ) : null}
          </div>
          <SegmentedControl label="Filter keys by status" value={status} onChange={setStatus} options={STATUS_OPTIONS} />
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {canManageSettings && opsOn ? (
            <form
              className="flex items-center gap-1.5"
              onSubmit={(e) => {
                e.preventDefault();
                savePrefix.mutate(prefixValue.trim());
              }}
            >
              <label htmlFor="key-prefix-input" className="text-[12.5px] text-muted">
                Prefix
              </label>
              <Input
                id="key-prefix-input"
                value={prefixValue}
                onChange={(e) => setPrefixDraft(e.target.value)}
                placeholder="llb_"
                className="h-8 w-24 font-mono text-xs"
                aria-label="API key prefix"
              />
              {prefixDirty ? (
                <Button size="sm" type="submit" disabled={savePrefix.isPending}>
                  Save
                </Button>
              ) : null}
            </form>
          ) : null}
          {admin ? (
            <label className="flex items-center gap-2 text-[13px]">
              <Switch checked={all} onChange={setAll} label="Show everyone's keys" /> Everyone's keys
            </label>
          ) : null}
          <CreateKeyDialog onCreated={(r) => setCreated(r)} />
        </div>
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
            Create a key to connect an app or script.
          </Empty>
        ) : filteredKeys.length === 0 ? (
          <Empty
            icon={<Search />}
            title={query ? "No matching keys" : status === "active" ? "No active keys" : "No revoked or expired keys"}
            action={
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  setSearch("");
                  setStatus("all");
                }}
              >
                {query ? "Clear filters" : "Show all keys"}
              </Button>
            }
          >
            {query ? "Try a different name, prefix, or owner." : status === "active" ? "All existing keys are revoked or expired." : "Revoked and expired keys will appear here."}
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
              {filteredKeys.map((k) => {
                const st = keyStatus(k);
                const r = reach(k);
                return (
                  <tr key={k.id}>
                    <td className="max-w-48">
                      <div className="truncate font-medium">
                        {k.name}
                        {all && !mine(k) ? <Badge className="ml-2">{ownerNames.get(k.owner_id) ?? "someone else's"}</Badge> : null}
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
                        <div className="inline-flex items-center gap-1">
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
                            description="Takes effect immediately and cannot be undone."
                            confirmLabel="Revoke key"
                            danger
                            onConfirm={() => revoke.mutateAsync(k.id)}
                          />
                        </div>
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
  const canSystem = useCan("system.read");
  const sys = useSystem(canSystem);
  const [done, setDone] = useState<string>("");
  const [mcpTab, setMcpTab] = useState<McpSnippetTab>("http");
  const base = gatewayBase(sys.data?.listen.gateway);
  const hasModels = apiKey.grants.models.length > 0;
  const hasCaps = apiKey.grants.capabilities.length > 0;
  const model = apiKey.grants.models.find((m) => !m.startsWith("re:") && !/[*?[]/.test(m)) ?? "MODEL_NAME";
  const curl = `curl ${base}/v1/chat/completions \\\n  -H "Authorization: Bearer ${secret}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model": "${model}", "messages": [{"role": "user", "content": "Hello!"}]}'`;
  const origin = typeof window !== "undefined" ? window.location.origin : "http://localhost:8470";
  const host = typeof window !== "undefined" ? window.location.hostname : "localhost";
  const isLocalhost = host === "127.0.0.1" || host === "localhost" || host === "::1";
  const mcpHttpJson = JSON.stringify(
    {
      mcpServers: {
        llbox: {
          type: "http",
          url: `${origin}/mcp`,
          headers: {
            Authorization: `Bearer ${secret}`,
          },
        },
      },
    },
    null,
    2,
  );
  const mcpStdioJson = JSON.stringify(
    {
      mcpServers: {
        llbox: {
          command: "llbox",
          args: isLocalhost ? ["mcp"] : ["mcp", "--url", origin],
          env: {
            LLBOX_API_KEY: secret,
          },
        },
      },
    },
    null,
    2,
  );
  const mcpSnippet = mcpTab === "http" ? mcpHttpJson : mcpStdioJson;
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
      description="Shown once — copy it now."
      footer={
        <DialogClose asChild>
          <Button variant="primary">I've saved it</Button>
        </DialogClose>
      }
    >
      <div className="space-y-4">
        <div className="space-y-1.5">
          <div className="text-[13px] font-medium">Secret key for “{apiKey.name}”</div>
          <div className="flex flex-wrap items-center gap-2">
            <code className="min-w-0 flex-1 rounded-[3px] border border-line bg-raised px-3 py-2 font-mono text-[12.5px] break-all">{secret}</code>
            <Button variant="outline" onClick={() => copy("secret", secret)} aria-label="Copy key">
              {done === "secret" ? <Check /> : <Copy />} {done === "secret" ? "Copied" : "Copy"}
            </Button>
          </div>
        </div>
        {hasModels ? (
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <div className="text-[13px] font-medium">Try it from a terminal</div>
              <Button size="sm" variant="ghost" onClick={() => copy("curl", curl)}>
                {done === "curl" ? <Check /> : <Copy />} Copy
              </Button>
            </div>
            <Code>{curl}</Code>
            <p className="text-xs text-muted">
              Base URL: <code className="font-mono">{base}/v1</code>
            </p>
          </div>
        ) : null}
        {hasCaps ? (
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-[13px] font-medium">MCP client setup</div>
              <Button size="sm" variant="ghost" onClick={() => copy(`mcp-${mcpTab}`, mcpSnippet)}>
                {done === `mcp-${mcpTab}` ? <Check /> : <Copy />} {done === `mcp-${mcpTab}` ? "Copied" : "Copy"}
              </Button>
            </div>
            <SegmentedControl label="MCP client transport" value={mcpTab} onChange={setMcpTab} options={MCP_SNIPPET_TABS} />
            <Code>{mcpSnippet}</Code>
            <p className="text-xs text-muted">
              {mcpTab === "http" ? (
                <>
                  Endpoint: <code className="font-mono">{origin}/mcp</code>
                </>
              ) : (
                <>
                  Requires the <code className="font-mono">llbox</code> CLI on your PATH.
                </>
              )}
            </p>
          </div>
        ) : null}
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
  const admin = useCan("keys.admin");
  const limitsOn = useFeature("limits");
  const linkingOn = useFeature("linking");
  const opsOn = useFeature("ops");
  const qc = useQueryClient();
  const g = existing?.grants;

  const hasAdvancedSet =
    Boolean(existing) &&
    ((g?.mounts.length ?? 0) > 0 ||
      (g?.protocols.length ?? 0) > 0 ||
      (g?.capabilities.length ?? 0) > 0 ||
      (existing?.allow_cidrs.length ?? 0) > 0 ||
      g?.choose_computer === false);

  const [name, setName] = useState(existing?.name ?? "");
  const [models, setModels] = useState<string[]>(g ? g.models : ["*"]);
  const [mounts, setMounts] = useState<string[]>(g?.mounts ?? []);
  const [protocols, setProtocols] = useState<string[]>(g?.protocols ?? []);
  const [choose, setChoose] = useState(g?.choose_computer ?? true);
  const [caps, setCaps] = useState<string[]>(g?.capabilities ?? []);
  const [manage, setManage] = useState((g?.capabilities.length ?? 0) > 0);
  const [expiry, setExpiry] = useState(existing ? KEEP : "90");
  const [cidrs, setCidrs] = useState((existing?.allow_cidrs ?? []).join(", "));
  const [rpm, setRpm] = useState("");
  const [conc, setConc] = useState("");
  const [advancedOpen, setAdvancedOpen] = useState(() => opsOn || hasAdvancedSet);

  const routes = useQuery({ queryKey: ["status", "routes"], queryFn: () => api.get<Routes>("/routes"), enabled: open && canModels });
  const capList = useQuery({
    queryKey: ["capabilities"],
    queryFn: async () => (await api.get<{ capabilities: Capability[] }>("/capabilities")).capabilities,
    enabled: open,
    staleTime: 5 * 60_000,
  });
  const mine = useMemo(() => (capList.data ?? []).filter((c) => me.capabilities.includes(c.name)), [capList.data, me.capabilities]);
  const mcpCaps = useMemo(() => MCP_CAPS.filter((c) => me.capabilities.includes(c)), [me.capabilities]);
  const readOnlyCaps = useMemo(() => READ_ONLY_CAPS.filter((c) => me.capabilities.includes(c)), [me.capabilities]);
  const adminCaps = useMemo(() => (mine.length ? mine.map((c) => c.name) : [...me.capabilities]), [mine, me.capabilities]);

  const activeTemplate: TemplateId | null = useMemo(() => {
    if (existing || protocols.length > 0 || mounts.length > 0) return null;
    if (models.length === 1 && models[0] === "*" && choose && !manage && caps.length === 0) return "chat";
    if (models.length === 1 && models[0] === "*" && choose && manage && mcpCaps.length > 0 && caps.length === mcpCaps.length && mcpCaps.every((c) => caps.includes(c))) {
      return "mcp";
    }
    if (models.length === 0 && !choose && manage && readOnlyCaps.length > 0 && caps.length === readOnlyCaps.length && readOnlyCaps.every((c) => caps.includes(c))) {
      return "readonly";
    }
    if (models.length === 1 && models[0] === "*" && choose && manage && adminCaps.length > 0 && adminCaps.every((c) => caps.includes(c))) {
      return "admin";
    }
    return null;
  }, [existing, protocols.length, mounts.length, models, choose, manage, caps, mcpCaps, readOnlyCaps, adminCaps]);

  const applyTemplate = (id: TemplateId) => {
    if (id === "chat") {
      setModels(["*"]);
      setMounts([]);
      setProtocols([]);
      setChoose(true);
      setManage(false);
      setCaps([]);
    } else if (id === "mcp") {
      setModels(["*"]);
      setMounts([]);
      setProtocols([]);
      setChoose(true);
      setManage(true);
      setCaps([...mcpCaps]);
    } else if (id === "readonly") {
      setModels([]);
      setMounts([]);
      setProtocols([]);
      setChoose(false);
      setManage(true);
      setCaps([...readOnlyCaps]);
    } else {
      setModels(["*"]);
      setMounts((routes.data?.mounts.length ?? 0) > 0 ? ["*"] : []);
      setProtocols([]);
      setChoose(true);
      setManage(true);
      setCaps([...adminCaps]);
    }
  };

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
      const createdKey = await api.post<{ key: ApiKey; secret: string }>("/keys", body);
      const rpmVal = Math.max(0, Math.floor(Number(rpm) || 0));
      const concVal = Math.max(0, Math.floor(Number(conc) || 0));
      if (limitsOn && admin && (rpmVal > 0 || concVal > 0)) {
        try {
          await api.put(`/keys/${seg(createdKey.key.id)}/limits`, {
            rpm: rpmVal,
            concurrent: concVal,
            warn_at: 0,
            quotas: [],
          });
        } catch (limitErr) {
          toast.error(`Key created, but failed to set limits: ${errorMessage(limitErr)}`);
        }
      }
      return createdKey;
    },
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ["keys"] });
      if (r) qc.invalidateQueries({ queryKey: ["keys", "limits", r.key.id] });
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
  const showAdvanced = opsOn || advancedOpen;

  const templatePicker = !existing ? (
    <Field label="Key template" help="Quickly pre-fill scopes, or customize below.">
      <div className="flex flex-wrap gap-1.5">
        {KEY_TEMPLATES.map((t) => {
          const active = activeTemplate === t.id;
          return (
            <button
              key={t.id}
              type="button"
              aria-pressed={active}
              title={t.hint}
              onClick={() => applyTemplate(t.id)}
              className={cn(
                "inline-flex h-7 items-center rounded-[3px] border px-2.5 text-[12.5px] font-medium transition-colors",
                active ? "border-accent bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
              )}
            >
              {t.label}
            </button>
          );
        })}
      </div>
    </Field>
  ) : null;

  const advancedFields = (
    <>
      {!opsOn ? templatePicker : null}

      {linkingOn ? (
        <div className="flex items-start justify-between gap-3 rounded-[3px] border border-line p-3">
          <label htmlFor="key-choose" className="min-w-0 text-[13px] font-medium">
            Let apps pick which computer runs the model
            <span className="block text-xs font-normal text-muted">
              Allow computer-prefixed requests (e.g. d:qwen3) instead of auto-routing.
            </span>
          </label>
          <Switch id="key-choose" checked={choose} onChange={setChoose} label="Let apps pick which computer runs the model" />
        </div>
      ) : null}

      {(routes.data?.mounts.length ?? 0) > 0 || mounts.length > 0 ? (
        <Field label="Apps it can open" help="Installed web apps.">
          <PatternInput label="App name" value={mounts} onChange={setMounts} placeholder="app name" suggestions={routes.data?.mounts.map((m) => m.name)} />
        </Field>
      ) : null}

      <Field label="Which kinds of clients" help="Leave both unchecked to allow any protocol.">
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

      <Field label="Only from these addresses (optional)" htmlFor="key-cidr" help="Optional CIDR or IP allowlist (comma-separated).">
        <Input id="key-cidr" value={cidrs} onChange={(e) => setCidrs(e.target.value)} placeholder="192.168.1.0/24" />
      </Field>

      {!existing && limitsOn && admin ? (
        <div className="grid gap-4 rounded-[3px] border border-line p-3 sm:grid-cols-2">
          <Field label="Rate limit (RPM)" htmlFor="key-rpm" help="Optional requests per minute.">
            <Input id="key-rpm" type="number" min={0} step={1} value={rpm} onChange={(e) => setRpm(e.target.value)} placeholder="No limit" />
          </Field>
          <Field label="Max concurrent" htmlFor="key-conc" help="Optional max requests running at once.">
            <Input id="key-conc" type="number" min={0} step={1} value={conc} onChange={(e) => setConc(e.target.value)} placeholder="No limit" />
          </Field>
        </div>
      ) : null}

      {mine.length > 0 ? (
        <div className="space-y-2 rounded-[3px] border border-line p-3">
          <label className="flex items-center justify-between gap-3 text-[13px] font-medium">
            <span>
              Let it manage llbox itself
              <span className="block text-xs font-normal text-muted">Allow management API &amp; MCP calls.</span>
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
    </>
  );

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        wide
        title={existing ? `Edit “${existing.name}”` : "Create an API key"}
        description={existing ? "Update scopes and limits." : "Configure scopes and limits."}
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
          {opsOn ? templatePicker : null}

          <Field label="Name" htmlFor="key-name">
            <Input id="key-name" value={name} onChange={(e) => setName(e.target.value)} autoFocus placeholder="My chat app" />
          </Field>

          <Field
            label="Models it can use"
            help={linkingOn ? "Exact names, globs (*, qwen*), or re: regex. Prefix node:model to target a computer." : "Exact names, globs (*, qwen*), or re: regex."}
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

          <Field label="Expires">
            <div className="flex flex-wrap gap-2">
              {(existing ? [{ v: KEEP, label: existing.expires_at ? `Keep (${formatDate(existing.expires_at).split(",")[0]})` : "Keep (never)" }, ...EXPIRY] : EXPIRY).map((e) => (
                <Button key={e.v} type="button" size="sm" variant={expiry === e.v ? "primary" : "outline"} onClick={() => setExpiry(e.v)}>
                  {e.label}
                </Button>
              ))}
            </div>
            {expiry === "never" ? <p className="text-xs text-warn">No expiry — revoke manually if leaked.</p> : null}
          </Field>

          {!opsOn ? (
            <div className="space-y-4">
              <button
                type="button"
                aria-expanded={advancedOpen}
                onClick={() => setAdvancedOpen((o) => !o)}
                className="flex w-full items-center gap-2 rounded-[3px] border border-line bg-surface px-3 py-2 text-left text-[13px] font-medium text-muted transition-colors hover:border-line-strong hover:text-fg"
              >
                {advancedOpen ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
                <span>Advanced permissions</span>
                <span className="ml-auto hidden text-xs font-normal text-faint sm:inline">Templates, MCP, protocols, IP allowlist</span>
              </button>
              {showAdvanced ? <div className="space-y-5">{advancedFields}</div> : null}
            </div>
          ) : (
            advancedFields
          )}

          {nothing ? <p className="text-xs text-warn">This key couldn't reach anything yet. Add at least one model, app or permission.</p> : null}
        </div>
      </DialogContent>
    </Dialog>
  );
}
