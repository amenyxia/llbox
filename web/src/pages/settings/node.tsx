import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, ArrowRight, CheckCircle2, Info, XCircle } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { setPref } from "@/lib/prefs";
import { useHardware, useSystem } from "@/lib/queries";
import type { SystemInfo } from "@/lib/types";
import { formatBytes } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/misc";
import { WebAccessCard } from "./web-access";

type Bind = { addr: string; loopback: boolean };
type Exposure = { llbox: Bind; gateway: Bind; findings: { level: "ok" | "info" | "warn" | "fail"; code: string; message: string }[] };
type FilesUsage = { dir: string; total: number };
type ExtendedSystemInfo = SystemInfo & { data_dir?: string };

const ICON = {
  ok: <CheckCircle2 className="text-ok" />,
  info: <Info className="text-muted" />,
  warn: <AlertTriangle className="text-warn" />,
  fail: <XCircle className="text-bad" />,
};

function Row({ k, children }: { k: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted">{k}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </>
  );
}

export function NodePanel() {
  const canSystem = useCan("system.read");
  const canFiles = useCan("files.read");
  const canExpose = useCan("settings.manage");
  const sys = useSystem(canSystem);
  const hw = useHardware(canSystem);
  const filesUsage = useQuery({
    queryKey: ["files", "usage"],
    queryFn: () => api.get<FilesUsage>("/files/usage"),
    enabled: canFiles,
  });
  const exp = useQuery({ queryKey: ["status", "exposure"], queryFn: () => api.get<Exposure>("/system/exposure"), enabled: canExpose });
  const s = sys.data as ExtendedSystemInfo | undefined;
  return (
    <div className="grid items-start gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader title="About this node" description="Identity, domain, and local storage paths." />
        <CardBody>
          {!canSystem ? (
            <p className="text-[13px] text-muted">You don't have permission to view node details.</p>
          ) : sys.isError ? (
            <p className="text-[13px] text-bad">{errorMessage(sys.error)}</p>
          ) : !s ? (
            <Skeleton className="h-32" />
          ) : (
            <>
              <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-[13px]">
                <Row k="Name">{s.node}</Row>
                <Row k="Version">
                  <code className="font-mono text-[12.5px]">{s.version || "—"}</code>
                </Row>
                <Row k="Platform">
                  {s.os} / {s.arch}
                </Row>
                <Row k="Base domain">
                  {s.base_domain ? <code className="font-mono text-[12.5px]">{s.base_domain}</code> : <span className="text-muted">Not set</span>}
                </Row>
              </dl>

              <div className="mt-4 border-t border-line pt-3">
                <div className="mb-2 text-[12px] font-medium text-muted">Storage paths</div>
                <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-[13px]">
                  <Row k="Data directory">
                    {s.data_dir ? <code className="font-mono text-[12.5px] break-all">{s.data_dir}</code> : <span className="text-muted">Managed by daemon</span>}
                  </Row>
                  {canFiles ? (
                    <Row k="Models folder">
                      {filesUsage.data?.dir ? (
                        <span className="space-x-2">
                          <code className="font-mono text-[12.5px] break-all">{filesUsage.data.dir}</code>
                          <span className="text-xs text-muted">({formatBytes(filesUsage.data.total)} used)</span>
                        </span>
                      ) : filesUsage.isLoading ? (
                        <span className="text-muted">Loading…</span>
                      ) : (
                        <span className="text-muted">—</span>
                      )}
                    </Row>
                  ) : null}
                  {hw.data?.disk_free !== undefined ? (
                    <Row k="Free disk">
                      <span className="font-mono text-[12.5px] tabular">{formatBytes(hw.data.disk_free)}</span>
                    </Row>
                  ) : null}
                </dl>
              </div>
            </>
          )}
          <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-line pt-3 text-[12.5px] text-muted">
            <span>Runtime uptime, addresses, daemon logs, and binary hotswap live in System.</span>
            <button
              type="button"
              onClick={() => setPref("tab.settings", "system")}
              className="inline-flex items-center gap-1 rounded-[2px] font-medium text-accent hover:underline"
            >
              Open System <ArrowRight className="size-3.5" />
            </button>
          </div>
        </CardBody>
      </Card>
      <WebAccessCard />
      {canExpose ? (
        <Card>
          <CardHeader title="Who can reach this node?" description="A quick safety check of how the node is exposed." />
          <CardBody>
            {exp.isLoading ? (
              <Skeleton className="h-32" />
            ) : exp.error ? (
              <p className="text-[13px] text-bad">{errorMessage(exp.error)}</p>
            ) : (
              <div className="space-y-3">
                <div className="flex flex-wrap gap-2 text-[13px]">
                  {([["Admin", exp.data!.llbox], ["Gateway", exp.data!.gateway]] as const).map(([n, b]) => (
                    <Badge key={n} tone={b.loopback ? "ok" : "warn"}>
                      {n}: {b.loopback ? "this machine only" : "reachable from the network"}
                    </Badge>
                  ))}
                </div>
                <ul className="space-y-2.5">
                  {exp.data!.findings.map((f) => (
                    <li key={f.code} className="flex gap-2.5 text-[13px] leading-relaxed [&_svg]:mt-0.5 [&_svg]:size-4 [&_svg]:shrink-0">
                      {ICON[f.level]}
                      <span>{f.message}</span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </CardBody>
        </Card>
      ) : null}
    </div>
  );
}
