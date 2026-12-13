import { agoText, fullTime, offlineSince } from "@/lib/since";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { AlertCircle, AppWindow, ArrowRight, ChevronDown, Cpu, ExternalLink, HardDrive, MemoryStick, Monitor, Pencil, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg, setTarget } from "@/lib/api";
import type { Hardware } from "@/lib/types";
import { cn, formatBytes, formatDuration, formatDate, timeAgo } from "@/lib/utils";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/misc";
import { Tooltip } from "@/components/ui/tooltip";
import { AddressesDialog } from "./addresses-dialog";
import { AddressList } from "./address-list";
import { EncryptionSetting, EncryptionState, ReceiverEncryptionSetting } from "./encryption-setting";
import { PrefixSetting } from "./prefix-setting";
import { BackupLine, ReplaceButton } from "./backup";
import { ComputerCostRow } from "@/components/computer-cost";
import { useCan } from "@/lib/auth";
import { useSystem } from "@/lib/queries";
import { hostOf, isOnline, type Descriptor, type MeshStatus, type Peer } from "./types";

/** The descriptor can list the processor as a card with no video memory; skip those. */
const realGpus = (d: Descriptor) => (d.gpus ?? []).filter((g) => g.vram > 0);

function osName(d: { os: string; arch: string }) {
  const os = ({ linux: "Linux", darwin: "macOS", windows: "Windows" } as Record<string, string>)[d.os] ?? d.os;
  return `${os} · ${d.arch}`;
}

export function SelfCard({ st, canManage }: { st: MeshStatus; canManage: boolean }) {
  const [editing, setEditing] = useState(false);
  const addresses = st.addresses ?? [];
  return (
    <Card variant="panel" className="p-4">
      <div className="flex flex-wrap items-center gap-2">
        <Monitor className="size-4 text-muted" />
        <h2 className="text-[15px] font-semibold">{st.name || "This computer"}</h2>
        <Badge tone="accent">This computer</Badge>
        {st.self.version ? <Badge>Version {st.self.version}</Badge> : null}
      </div>
      <dl className="mt-3 grid gap-x-6 gap-y-3 text-[13px] sm:grid-cols-2">
        <div className="min-w-0">
          <dt className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
            <span>Addresses other computers use</span>
            {canManage ? (
              <Button size="sm" variant="ghost" onClick={() => setEditing(true)}>
                <Pencil /> Edit addresses
              </Button>
            ) : null}
          </dt>
          <dd className="mt-0.5">
            {addresses.length ? (
              <ol className="space-y-0.5">
                {addresses.map((a, i) => (
                  <li key={a} className="flex items-baseline gap-2 break-all">
                    <span className="font-mono text-[12.5px]">{a}</span>
                    {i === 0 && addresses.length > 1 ? <span className="shrink-0 text-xs text-faint">tried first</span> : null}
                  </li>
                ))}
              </ol>
            ) : (
              <span className="text-warn">Not set. Other computers can't reach this one until you add an address.</span>
            )}
          </dd>
        </div>
        {st.prefix ? <PrefixSetting id={st.id} name={st.name || "this computer"} prefix={st.prefix} canManage={canManage} /> : null}
        <div className="min-w-0">
          <dt className="text-xs text-muted">Fingerprint</dt>
          <dd className="mt-0.5 font-mono text-[12.5px] break-all">{st.fingerprint}</dd>
          <p className="mt-0.5 text-xs text-muted">When you link computers, check that this matches on both screens.</p>
        </div>
        <div className="min-w-0 sm:col-span-2">
          <ReceiverEncryptionSetting canManage={canManage} />
        </div>
      </dl>
      <ComputerCostRow id={st.id} name={st.name || "this computer"} />
      <BackupLine id={st.id} backup={st.backup} canManage={canManage} self />
      <AddressesDialog open={editing} onOpenChange={setEditing} current={addresses} />
    </Card>
  );
}

export function PeerCard({ peer, canManage, removed }: { peer: Peer; canManage: boolean; removed?: boolean }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const d = peer.descriptor;
  const online = !removed && isOnline(peer);
  const [open, setOpen] = useState(false);
  const [showAllModels, setShowAllModels] = useState(false);
  const managePeer = () => {
    setTarget(peer.id);
    void qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== "auth" && q.queryKey[0] !== "mesh" });
    void navigate({ to: "/", search: (p: { on?: string }) => ({ ...p, on: peer.id }) });
  };
  const remove = useMutation({
    mutationFn: () => api.del(`/mesh/peers/${seg(peer.id)}`),
    onSuccess: () => {
      toast.success(`${peer.name} was removed`);
      void qc.invalidateQueries({ queryKey: ["mesh"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const canSystem = useCan("system.read");
  const baseDomain = (useSystem(canSystem).data as { base_domain?: string } | undefined)?.base_domain;
  const models = d?.models ?? [];
  const mounts = d?.mounts ?? [];
  const gpus = d ? realGpus(d) : [];

  return (
    <Card variant="panel" className={cn("flex min-w-0 flex-col p-4", removed && "opacity-75")}>
      <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
        <div className="min-w-0 flex-1 basis-48">
          <div className="flex flex-wrap items-center gap-2">
            {removed ? null : <StatusDot tone={online ? "ok" : "neutral"} />}
            <h3 className="truncate text-[15px] font-semibold">{peer.name}</h3>
            {removed ? <Badge>Removed</Badge> : <Badge tone={online ? "ok" : "neutral"}>{online ? "Online" : "Offline"}</Badge>}
            {peer.role === "worker" ? <Badge tone="accent">Worker</Badge> : null}
            {d?.version ? <Badge>Version {d.version}</Badge> : null}
          </div>
          <p className="mt-1 text-[13px] text-muted">
            {removed
              ? `Removed ${timeAgo(new Date(peer.revoked_at ?? 0).toISOString())}`
              : online
                ? d
                  ? `${osName(d)} · up ${formatDuration(d.uptime * 1000)}`
                  : "Connected"
                : peer.last_seen
                  ? offlineSince(peer.last_seen)
                  : "Not reached yet"}
          </p>
          {!removed && peer.relay && (peer.via === "relay" || (!peer.in_use && !peer.reverse_in)) ? (
            <p className="mt-0.5 text-xs text-muted">Reached through {peer.relay}</p>
          ) : !removed && peer.via === "reverse" && peer.reverse_in ? (
            <p className="mt-0.5 text-xs text-muted">It connects to this computer</p>
          ) : !removed && peer.in_use ? (
            <p className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
              <span>
                Reached at <span className="font-mono">{hostOf(peer.in_use)}</span>
              </span>
              <EncryptionState peer={peer} />
              {peer.reverse_out ? <span>· this computer keeps a connection open to it</span> : null}
            </p>
          ) : !removed && peer.reverse_in ? (
            <p className="mt-0.5 text-xs text-muted">It connects to this computer</p>
          ) : null}
          {!online && !removed && peer.last_error ? (
            <p className="mt-1 flex items-start gap-1.5 text-xs break-words text-faint">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" /> {peer.last_error}
            </p>
          ) : null}
        </div>
        {!removed ? (
          <div className="flex flex-wrap items-center gap-2">
            {online ? (
              <Button size="sm" variant="secondary" onClick={managePeer}>
                Manage <ArrowRight />
              </Button>
            ) : null}
            {peer.url && peer.role !== "worker" ? ( // a worker has no web interface
              <a href={peer.url} target="_blank" rel="noopener noreferrer" className={buttonClass("outline", "sm")}>
                Open its llbox <ExternalLink />
              </a>
            ) : null}
            {canManage && !online ? <ReplaceButton peer={peer} /> : null}
            {canManage ? (
              <Confirm
                trigger={
                  <Button size="sm" variant="ghost" aria-label={`Remove ${peer.name}`}>
                    <Trash2 /> Remove
                  </Button>
                }
                danger
                title={`Remove ${peer.name}?`}
                description={`${peer.name} will stop being able to use or reach this computer. To link it again, reset it.`}
                confirmLabel="Remove"
                onConfirm={() => remove.mutateAsync().catch(() => undefined)}
              />
            ) : null}
          </div>
        ) : null}
      </div>

      {!removed && peer.prefix ? (
        <div className="mt-3 w-full">
          <PrefixSetting id={peer.id} name={peer.name} prefix={peer.prefix} canManage={canManage} />
        </div>
      ) : null}
      {removed ? null : <ComputerCostRow id={peer.id} name={peer.name} />}
      {removed ? null : <BackupLine id={peer.id} backup={peer.backup} canManage={canManage} />}
      {d && !removed ? (
        <div className="mt-3 space-y-3 border-t border-line pt-3 text-[13px]">
          {!online && peer.descriptor_at ? (
            <p className="text-xs text-muted" title={fullTime(peer.descriptor_at)}>
              Last known, as of {agoText(peer.descriptor_at)}. It may have changed since.
            </p>
          ) : null}
          <Hardware d={d} />
          {models.length ? (
            <div className="space-y-1.5">
              <p className="text-xs text-muted">Models available there</p>
              <ul className="space-y-1">
                {(showAllModels ? models : models.slice(0, 6)).map((m) => (
                  <li key={`${m.install}/${m.model}`} className="flex max-w-full flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="max-w-full min-w-0 truncate font-medium">{m.model}</span>
                    {online && m.loaded ? (
                      <Tooltip content="Ready in memory, so it answers right away.">
                        <Badge tone="ok">Loaded</Badge>
                      </Tooltip>
                    ) : null}
                    {online && m.busy ? <Badge tone="accent">{m.busy} busy</Badge> : null}
                  </li>
                ))}
              </ul>
              {models.length > 6 ? (
                <button
                  type="button"
                  onClick={() => setShowAllModels((v) => !v)}
                  aria-expanded={showAllModels}
                  className="inline-flex h-6 items-center gap-1 rounded-[2px] border border-line bg-raised px-2 text-xs font-medium text-muted transition-colors hover:border-line-strong hover:text-fg"
                >
                  {showAllModels ? "Show less" : `+${models.length - 6} more`}
                </button>
              ) : null}
            </div>
          ) : (
            <p className="text-xs text-muted">No models are set up there yet.</p>
          )}
          {mounts.length ? (
            <div className="space-y-1.5">
              <p className="text-xs text-muted">Apps</p>
              <div className="flex flex-wrap gap-1.5">
                {mounts.map((m) => (
                  <Badge key={m.name} tone={m.running ? "ok" : "neutral"}>
                    <AppWindow /> {m.name}
                    {m.running ? "" : " (stopped)"}
                  </Badge>
                ))}
              </div>
              {peer.role === "worker" && !baseDomain && mounts.some((m) => m.ui === "prefix") ? (
                <p className="text-xs text-muted">Web apps on workers need their own address. Set a base domain in Settings → Gateway.</p>
              ) : null}
            </div>
          ) : null}
          {online && d.in_flight ? <p className="text-xs text-muted tabular">{d.in_flight} requests running right now</p> : null}
        </div>
      ) : null}

      {!removed ? (
        <div className="mt-3 border-t border-line pt-2">
          <button
            type="button"
            className="flex items-center gap-1.5 py-1 text-[13px] font-medium text-muted hover:text-fg"
            aria-expanded={open}
            onClick={() => setOpen(!open)}
          >
            <ChevronDown className={cn("size-4 transition-transform", !open && "-rotate-90")} /> Live details
          </button>
          {open ? <Live peer={peer} online={online} gpuCount={gpus.length} /> : null}
          <Advanced peer={peer} canManage={canManage} />
        </div>
      ) : null}
    </Card>
  );
}

/** How this computer reaches that one: its addresses, which one works, and a way to choose others. */
function Advanced({ peer, canManage }: { peer: Peer; canManage: boolean }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const advertised = peer.addresses ?? [];
  const pinned = peer.pinned ?? [];
  const [list, setList] = useState(pinned);
  const save = useMutation({
    mutationFn: (addresses: string[]) => api.put<{ addresses: string[] }>(`/mesh/peers/${seg(peer.id)}/addresses`, { addresses }),
    onSuccess: (r) => {
      toast.success(r.addresses.length ? `Now reaching ${peer.name} at the addresses you chose` : `Back to the addresses ${peer.name} gives`);
      setList(r.addresses);
      void qc.invalidateQueries({ queryKey: ["mesh"] });
    },
  });
  const errors = peer.address_errors ?? {};
  const tried = pinned.length ? pinned : advertised;
  const same = list.length === pinned.length && list.every((a, i) => a === pinned[i]);
  return (
    <div>
      <button
        type="button"
        className="flex items-center gap-1.5 py-1 text-[13px] font-medium text-muted hover:text-fg"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <ChevronDown className={cn("size-4 transition-transform", !open && "-rotate-90")} /> Advanced
      </button>
      {open ? (
        <div className="space-y-4 pt-2 pb-1 text-[13px]">
          <EncryptionSetting peer={peer} canManage={canManage} />
          <div className="space-y-1.5">
            <p className="text-xs text-muted">
              {pinned.length ? "Addresses you chose for reaching it (it advertises others, but they're not used)" : "Addresses it gives, tried in this order"}
            </p>
            {tried.length ? (
              <ul className="space-y-1">
                {tried.map((a) => (
                  <li key={a} className="flex flex-wrap items-baseline gap-x-2">
                    <span className="font-mono text-[12.5px] break-all">{a}</span>
                    {a === peer.in_use ? <Badge tone="ok">in use</Badge> : null}
                    {errors[a] ? (
                      <Tooltip content={errors[a]}>
                        <span className="inline-flex items-center gap-1 text-xs text-bad">
                          <AlertCircle className="size-3.5" /> didn't work
                        </span>
                      </Tooltip>
                    ) : null}
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-muted">It hasn't given an address yet.</p>
            )}
            {pinned.length && advertised.length ? (
              <p className="text-xs text-faint break-all">It advertises: {advertised.join(", ")}</p>
            ) : null}
          </div>
          {canManage ? (
            <div className="space-y-2">
              <p className="text-xs font-medium text-muted">Reach it at…</p>
              <p className="text-xs text-muted">
                Only needed when the addresses it gives don't work from this computer, for example a VPN address only you can use. Other computers aren't affected.
              </p>
              <AddressList label={`Address to reach ${peer.name} at`} value={list} onChange={setList} placeholder="e.g. 10.8.0.3" />
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="primary" loading={save.isPending} disabled={same} onClick={() => save.mutate(list)}>
                  Save
                </Button>
                {pinned.length ? (
                  <Button size="sm" variant="ghost" disabled={save.isPending} onClick={() => save.mutate([])}>
                    Use the addresses it gives
                  </Button>
                ) : null}
              </div>
              {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-xs break-words text-bad">{errorMessage(save.error)}</p> : null}
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

function Hardware({ d }: { d: Descriptor }) {
  const gpus = realGpus(d);
  return (
    <div className="flex flex-wrap gap-x-5 gap-y-1.5">
      <span className="inline-flex items-center gap-1.5 text-muted">
        <MemoryStick className="size-4" /> {formatBytes(d.ram, 0)} memory
      </span>
      {gpus.length ? (
        gpus.map((g, i) => (
          <span key={i} className="inline-flex max-w-full min-w-0 items-center gap-1.5 text-muted">
            <Cpu className="size-4 shrink-0" /> <span className="truncate">{g.name}</span>
            <span className="shrink-0 text-faint tabular">{formatBytes(g.vram, 0)}</span>
          </span>
        ))
      ) : (
        <span className="inline-flex items-center gap-1.5 text-faint">
          <Cpu className="size-4" /> No graphics card
        </span>
      )}
    </div>
  );
}

/** This peer's own hardware report, fetched through the cross-node API. */
function Live({ peer, online, gpuCount }: { peer: Peer; online: boolean; gpuCount: number }) {
  const q = useQuery({
    queryKey: ["mesh-hardware", peer.id],
    queryFn: () => api.get<Hardware>(`/nodes/${seg(peer.id)}/system/hardware`),
    enabled: online,
    retry: false,
    staleTime: 30_000,
  });
  if (!online) return <p className="pt-2 text-[13px] text-muted">This computer is offline, so there's nothing live to show.</p>;
  if (q.isPending) return <Skeleton className="mt-2 h-20" />;
  if (q.isError) return <p className="pt-2 text-[13px] break-words text-bad">{errorMessage(q.error)}</p>;
  const h = q.data;
  return (
    <dl className="grid gap-x-6 gap-y-2 pt-2 text-[13px] sm:grid-cols-2">
      <Row label="Processor" value={`${h.cpu.model} (${h.cpu.threads} threads)`} />
      <Row label="Memory" value={formatBytes(h.ram, 0)} />
      <Row label="Graphics" value={h.gpus.length ? h.gpus.map((g) => `${g.name} (${formatBytes(g.vram, 0)})`).join(", ") : gpuCount ? "—" : "None"} />
      <Row label="Free disk space" value={formatBytes(h.disk_free, 0)} icon={<HardDrive className="size-3.5" />} />
      <Row label="Linked since" value={formatDate(new Date(peer.added_at).toISOString())} />
      {h.warnings?.length ? <Row label="Notes" value={h.warnings.join(" ")} /> : null}
    </dl>
  );
}

function Row({ label, value, icon }: { label: string; value: string; icon?: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="flex items-center gap-1 text-xs text-muted">{icon}{label}</dt>
      <dd className="break-words">{value}</dd>
    </div>
  );
}
