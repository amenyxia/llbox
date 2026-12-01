import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, AppWindow, ChevronDown, Cpu, ExternalLink, HardDrive, MemoryStick, Monitor, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import type { Hardware } from "@/lib/types";
import { cn, formatBytes, formatDuration, formatDate, timeAgo } from "@/lib/utils";
import { Badge, StatusDot } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/misc";
import { Tooltip } from "@/components/ui/tooltip";
import { isOnline, type Descriptor, type MeshStatus, type Peer } from "./types";

/** The descriptor can list the processor as a card with no video memory; skip those. */
const realGpus = (d: Descriptor) => (d.gpus ?? []).filter((g) => g.vram > 0);

function osName(d: { os: string; arch: string }) {
  const os = ({ linux: "Linux", darwin: "macOS", windows: "Windows" } as Record<string, string>)[d.os] ?? d.os;
  return `${os} · ${d.arch}`;
}

export function SelfCard({ st }: { st: MeshStatus }) {
  return (
    <Card className="p-4">
      <div className="flex flex-wrap items-center gap-2">
        <Monitor className="size-4 text-muted" />
        <h2 className="text-[15px] font-semibold">{st.name || "This computer"}</h2>
        <Badge tone="accent">This computer</Badge>
        {st.self.version ? <Badge>version {st.self.version}</Badge> : null}
      </div>
      <dl className="mt-3 grid gap-x-6 gap-y-3 text-[13px] sm:grid-cols-2">
        <div className="min-w-0">
          <dt className="text-xs text-muted">Address other computers use</dt>
          <dd className="mt-0.5 break-all">
            {st.url ? (
              <span className="font-mono text-[12.5px]">{st.url}</span>
            ) : (
              <span className="text-warn">
                Not set. Other computers can't reach this one until you set <code className="rounded bg-raised px-1 font-mono text-[12px]">mesh.url</code> or{" "}
                <code className="rounded bg-raised px-1 font-mono text-[12px]">network.public_url</code> in config.yaml.
              </span>
            )}
          </dd>
        </div>
        <div className="min-w-0">
          <dt className="text-xs text-muted">Fingerprint</dt>
          <dd className="mt-0.5 font-mono text-[12.5px] break-all">{st.fingerprint}</dd>
          <p className="mt-0.5 text-xs text-muted">When you link computers, check that this matches on both screens.</p>
        </div>
      </dl>
    </Card>
  );
}

export function PeerCard({ peer, canManage, removed }: { peer: Peer; canManage: boolean; removed?: boolean }) {
  const qc = useQueryClient();
  const d = peer.descriptor;
  const online = !removed && isOnline(peer);
  const [open, setOpen] = useState(false);
  const remove = useMutation({
    mutationFn: () => api.del(`/mesh/peers/${seg(peer.id)}`),
    onSuccess: () => {
      toast.success(`${peer.name} was removed`);
      void qc.invalidateQueries({ queryKey: ["mesh"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const models = d?.models ?? [];
  const mounts = d?.mounts ?? [];
  const gpus = d ? realGpus(d) : [];

  return (
    <Card className={cn("flex min-w-0 flex-col p-4", removed && "opacity-75")}>
      <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
        <div className="min-w-0 flex-1 basis-48">
          <div className="flex flex-wrap items-center gap-2">
            {removed ? null : <StatusDot tone={online ? "ok" : "neutral"} pulse={online && (d?.in_flight ?? 0) > 0} />}
            <h3 className="truncate text-[15px] font-semibold">{peer.name}</h3>
            {removed ? <Badge>Removed</Badge> : <Badge tone={online ? "ok" : "neutral"}>{online ? "Online" : "Offline"}</Badge>}
            {d?.version ? <Badge>version {d.version}</Badge> : null}
          </div>
          <p className="mt-1 text-[13px] text-muted">
            {removed
              ? `Removed ${timeAgo(new Date(peer.revoked_at ?? 0).toISOString())}`
              : online
                ? d
                  ? `${osName(d)} · up ${formatDuration(d.uptime * 1000)}`
                  : "Connected"
                : peer.last_seen
                  ? `Last seen ${timeAgo(new Date(peer.last_seen).toISOString())}`
                  : "Not reached yet"}
          </p>
          {!online && !removed && peer.last_error ? (
            <p className="mt-1 flex items-start gap-1.5 text-xs break-words text-faint">
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" /> {peer.last_error}
            </p>
          ) : null}
        </div>
        {!removed ? (
          <div className="flex flex-wrap items-center gap-2">
            {peer.url ? (
              <a href={peer.url} target="_blank" rel="noopener noreferrer">
                <Button size="sm" variant="outline" tabIndex={-1}>
                  Open its llbox <ExternalLink />
                </Button>
              </a>
            ) : null}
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

      {d && !removed ? (
        <div className="mt-3 space-y-3 border-t border-line pt-3 text-[13px]">
          <Hardware d={d} />
          {models.length ? (
            <div className="space-y-1.5">
              <p className="text-xs text-muted">Models available there</p>
              <ul className="space-y-1">
                {models.map((m) => (
                  <li key={`${m.install}/${m.model}`} className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="min-w-0 truncate font-medium">{m.model}</span>
                    {m.loaded ? (
                      <Tooltip content="Ready in memory, so it answers right away.">
                        <Badge tone="ok">Loaded</Badge>
                      </Tooltip>
                    ) : null}
                    {m.busy ? <Badge tone="accent">{m.busy} busy</Badge> : null}
                  </li>
                ))}
              </ul>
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
            </div>
          ) : null}
          {d.in_flight ? <p className="text-xs text-muted tabular">{d.in_flight} requests running right now</p> : null}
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
        </div>
      ) : null}
    </Card>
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
          <span key={i} className="inline-flex min-w-0 items-center gap-1.5 text-muted">
            <Cpu className="size-4 shrink-0" /> <span className="truncate">{g.name}</span>
            <span className="text-faint tabular">{formatBytes(g.vram, 0)}</span>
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
