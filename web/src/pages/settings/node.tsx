import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, CheckCircle2, Info, XCircle } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useSystem } from "@/lib/queries";
import { formatDate, formatDuration } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/misc";
import { WebAccessCard } from "./web-access";

type Bind = { addr: string; loopback: boolean };
type Exposure = { llbox: Bind; gateway: Bind; findings: { level: "ok" | "info" | "warn" | "fail"; code: string; message: string }[] };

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
  const sys = useSystem(canSystem);
  const canExpose = useCan("settings.manage");
  const exp = useQuery({ queryKey: ["status", "exposure"], queryFn: () => api.get<Exposure>("/system/exposure"), enabled: canExpose });
  const s = sys.data;
  return (
    <div className="grid items-start gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader title="About this node" />
        <CardBody>
          {!canSystem ? (
            <p className="text-[13px] text-muted">You don't have permission to view node details.</p>
          ) : sys.isError ? (
            <p className="text-[13px] text-bad">{errorMessage(sys.error)}</p>
          ) : !s ? (
            <Skeleton className="h-32" />
          ) : (
            <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-[13px]">
              <Row k="Name">{s.node}</Row>
              <Row k="llbox version">{s.version}</Row>
              <Row k="Running for">{formatDuration(s.uptime_seconds * 1000)}</Row>
              <Row k="Started">{formatDate(s.started)}</Row>
              <Row k="System">
                {s.os} / {s.arch}
              </Row>
              <Row k="Admin address">
                <code className="font-mono text-[12.5px]">{s.listen.llbox}</code> <span className="text-muted">— this web page and the management API</span>
              </Row>
              <Row k="Model address">
                <code className="font-mono text-[12.5px]">{s.listen.gateway}</code> <span className="text-muted">— where apps connect with an API key</span>
              </Row>
              <Row k="Base domain">{s.base_domain ? s.base_domain : <span className="text-muted">Not set</span>}</Row>
            </dl>
          )}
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
