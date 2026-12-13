import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, Download, RefreshCw, RotateCw, Search, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useSystem } from "@/lib/queries";
import type { SystemInfo } from "@/lib/types";
import { cn, copyText, formatDate, formatDuration } from "@/lib/utils";
import { stripAnsi } from "@/pages/engines/shared";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Switch } from "@/components/ui/switch";

type LogLevel = "all" | "info" | "warn" | "error";
type LogLineCount = "200" | "500" | "1000";

type SystemLogsResponse = {
  text: string;
  lines: number;
};

type HotswapResponse = {
  ok: boolean;
  preserving_instances: boolean;
};

type MemoryCacheState = {
  enabled: boolean;
  count: number;
};

type ExtendedSystemInfo = SystemInfo & {
  data_dir?: string;
  go_version?: string;
};

const LEVEL_OPTIONS: readonly { value: LogLevel; label: string }[] = [
  { value: "all", label: "All" },
  { value: "info", label: "Info" },
  { value: "warn", label: "Warn" },
  { value: "error", label: "Error" },
];

const LINE_OPTIONS: readonly { value: LogLineCount; label: string }[] = [
  { value: "200", label: "200" },
  { value: "500", label: "500" },
  { value: "1000", label: "1000" },
];

function extractLogLines(res: unknown): string[] {
  let raw = "";
  if (typeof res === "string") {
    raw = res;
  } else if (Array.isArray(res)) {
    raw = res.map(String).join("\n");
  } else if (res && typeof res === "object") {
    const obj = res as { lines?: unknown; text?: unknown; log?: unknown };
    if (typeof obj.text === "string") raw = obj.text;
    else if (Array.isArray(obj.lines)) raw = obj.lines.map(String).join("\n");
    else if (typeof obj.log === "string") raw = obj.log;
  }
  const clean = stripAnsi(raw).replace(/\r\n/g, "\n").replace(/\n+$/, "");
  return clean ? clean.split("\n") : [];
}

function detectLogLevel(line: string): "info" | "warn" | "error" | "other" {
  if (/\blevel=ERROR\b/i.test(line) || /\[ERROR\]/i.test(line) || /\bERROR\b/.test(line)) return "error";
  if (/\blevel=WARN(?:ING)?\b/i.test(line) || /\[WARN(?:ING)?\]/i.test(line) || /\bWARN(?:ING)?\b/.test(line)) return "warn";
  if (/\blevel=INFO\b/i.test(line) || /\[INFO\]/i.test(line) || /\bINFO\b/.test(line)) return "info";
  return "other";
}

function RuntimeField({ label, value, hint, mono }: { label: string; value: string; hint?: string; mono?: boolean }) {
  return (
    <div className="min-w-0 border-l border-line pl-3">
      <dt className="text-[11.5px] font-medium text-muted">{label}</dt>
      <dd className={cn("mt-0.5 truncate text-[13px] text-fg", mono && "font-mono text-[12.5px]")} title={value}>
        {value}
      </dd>
      {hint ? <dd className="mt-0.5 truncate text-[11px] text-faint">{hint}</dd> : null}
    </div>
  );
}

/** Node runtime summary, zero-downtime hotswap action, and live daemon log viewer. */
export function SystemTab() {
  const canSystem = useCan("system.read");
  const canManage = useCan("settings.manage");
  const qc = useQueryClient();

  const sys = useSystem(canSystem);
  const info = sys.data as ExtendedSystemInfo | undefined;

  const [confirmOpen, setConfirmOpen] = useState(false);
  const reloadTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (reloadTimerRef.current !== null) window.clearTimeout(reloadTimerRef.current);
    };
  }, []);

  const hotswap = useMutation({
    mutationFn: () => api.post<HotswapResponse>("/system/hotswap"),
    onSuccess: (res) => {
      setConfirmOpen(false);
      toast.success(
        res?.preserving_instances
          ? "Hotswap triggered — reloading binary and re-adopting running models"
          : "Hotswap triggered — reloading daemon",
      );
      if (reloadTimerRef.current !== null) window.clearTimeout(reloadTimerRef.current);
      reloadTimerRef.current = window.setTimeout(() => {
        void qc.invalidateQueries({ queryKey: ["status"] });
        void qc.invalidateQueries({ queryKey: ["system", "logs"] });
      }, 1500);
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const [autoRefresh, setAutoRefresh] = useState(false);
  const [lineCount, setLineCount] = useState<LogLineCount>("200");
  const [level, setLevel] = useState<LogLevel>("all");
  const [search, setSearch] = useState("");
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    };
  }, []);

  const linesParam = Number(lineCount);
  const logs = useQuery({
    enabled: canSystem,
    queryKey: ["system", "logs", linesParam],
    queryFn: () => api.get<SystemLogsResponse | string>("/system/logs", { lines: linesParam }),
    refetchInterval: autoRefresh ? 3_000 : false,
  });

  const memoryCache = useQuery({
    enabled: canManage,
    queryKey: ["system", "memory-cache"],
    queryFn: () => api.get<MemoryCacheState>("/system/memory-cache"),
  });

  const setMemoryCache = useMutation({
    mutationFn: (enabled: boolean) => api.put<MemoryCacheState>("/system/memory-cache", { enabled }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["models"] });
      void qc.invalidateQueries({ queryKey: ["system", "memory-cache"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const clearMemoryCache = useMutation({
    mutationFn: () => api.del<{ ok: boolean }>("/system/memory-cache"),
    onSuccess: () => {
      toast.success("Cleared cached model memory");
      void qc.invalidateQueries({ queryKey: ["models"] });
      void qc.invalidateQueries({ queryKey: ["system", "memory-cache"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const allLines = useMemo(() => (logs.data !== undefined ? extractLogLines(logs.data) : []), [logs.data]);

  const filteredLines = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allLines.filter((line) => {
      if (level !== "all" && detectLogLevel(line) !== level) return false;
      if (q && !line.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [allLines, level, search]);

  const filteredText = useMemo(() => filteredLines.join("\n"), [filteredLines]);

  const copyLogs = async () => {
    if (!filteredText) return;
    if (await copyText(filteredText)) {
      setCopied(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(false), 1800);
    } else {
      toast.error("Couldn't copy daemon logs");
    }
  };

  const downloadLogs = () => {
    if (!filteredText) return;
    const nodeSlug = (info?.node || "llbox").replace(/[^a-zA-Z0-9._-]+/g, "-");
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    const blob = new Blob([`${filteredText}\n`], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${nodeSlug}-daemon-${stamp}.log`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader
          title="Node runtime"
          description="Live daemon process metadata and zero-downtime binary hotswap."
          actions={
            <Button
              size="sm"
              variant="outline"
              disabled={!canManage}
              title={!canManage ? "Requires settings.manage permission" : undefined}
              onClick={() => setConfirmOpen(true)}
            >
              <RotateCw /> Hotswap / Restart
            </Button>
          }
        />
        <CardBody>
          {!canSystem ? (
            <p className="text-[13px] text-muted">You don't have permission to view node runtime details.</p>
          ) : sys.isError ? (
            <p className="text-[13px] text-bad">{errorMessage(sys.error)}</p>
          ) : !info ? (
            <Skeleton className="h-24" />
          ) : (
            <dl className="grid gap-x-6 gap-y-4 sm:grid-cols-2 lg:grid-cols-5">
              <RuntimeField
                label="Version"
                value={info.version || "—"}
                hint={[`${info.os}/${info.arch}`, info.go_version].filter(Boolean).join(" · ")}
                mono
              />
              <RuntimeField
                label="Uptime"
                value={formatDuration(info.uptime_seconds * 1000)}
                hint={`Started ${formatDate(info.started)}`}
              />
              <RuntimeField
                label="Data directory"
                value={info.data_dir ?? "—"}
                hint={info.data_dir ? undefined : "Managed by daemon"}
                mono
              />
              <RuntimeField
                label="Web UI address"
                value={info.listen.llbox || "—"}
                mono
              />
              <RuntimeField
                label="Gateway address"
                value={info.listen.gateway || "Disabled"}
                mono
              />
            </dl>
          )}
          {canSystem && !canManage ? (
            <p className="mt-3 text-[12px] text-muted">You need permission to manage settings to trigger a binary hotswap.</p>
          ) : null}
          {canManage ? (
            <div className="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-line pt-4">
              <div className="min-w-0">
                <label htmlFor="memory-cache-switch" className="text-[13px] font-medium text-fg">
                  Cache measured model memory
                </label>
                <p className="text-[12px] text-muted">
                  Remember real VRAM &amp; RAM usage from previous loads for each model
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-3 break-words">
                {memoryCache.isError ? (
                  <span className="text-[12px] break-words text-bad">{errorMessage(memoryCache.error)}</span>
                ) : (
                  <>
                    {(memoryCache.data?.count ?? 0) > 0 ? (
                      <div className="flex items-center gap-2">
                        <span className="font-mono text-[12px] text-muted">{memoryCache.data!.count} cached</span>
                        <Button
                          size="sm"
                          variant="outline"
                          loading={clearMemoryCache.isPending}
                          disabled={setMemoryCache.isPending}
                          onClick={() => clearMemoryCache.mutate()}
                        >
                          Clear
                        </Button>
                      </div>
                    ) : null}
                    <Switch
                      id="memory-cache-switch"
                      label="Cache measured model memory"
                      checked={memoryCache.data?.enabled ?? false}
                      disabled={memoryCache.isLoading || setMemoryCache.isPending || clearMemoryCache.isPending}
                      onChange={(checked) => setMemoryCache.mutate(checked)}
                    />
                  </>
                )}
              </div>
            </div>
          ) : null}
        </CardBody>
      </Card>

      <Card>
        <CardHeader
          title="System logs"
          description={
            canSystem && allLines.length > 0
              ? `Showing ${filteredLines.length} of ${allLines.length} latest lines.`
              : `Latest ${linesParam} lines from the daemon log.`
          }
          actions={
            <div className="flex flex-wrap items-center justify-end gap-1.5">
              <div className="mr-1 flex items-center gap-2">
                <Switch
                  id="daemon-logs-autorefresh"
                  label="Auto-refresh every 3s"
                  checked={autoRefresh}
                  disabled={!canSystem}
                  onChange={setAutoRefresh}
                />
                <label
                  htmlFor="daemon-logs-autorefresh"
                  className="cursor-pointer text-[12.5px] font-medium whitespace-nowrap text-muted select-none"
                >
                  Auto (3s)
                </label>
              </div>
              <Button size="sm" variant="outline" loading={logs.isFetching} disabled={!canSystem} onClick={() => void logs.refetch()}>
                <RefreshCw /> Refresh
              </Button>
              <Button size="sm" variant="outline" disabled={!filteredText} onClick={() => void copyLogs()}>
                {copied ? <Check /> : <Copy />} {copied ? "Copied" : "Copy"}
              </Button>
              <Button size="sm" variant="outline" disabled={!filteredText} onClick={downloadLogs}>
                <Download /> Download .log
              </Button>
            </div>
          }
        />
        <CardBody className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-2.5">
              <SegmentedControl
                label="Log level"
                value={level}
                onChange={setLevel}
                options={LEVEL_OPTIONS}
                disabled={!canSystem}
              />
              <div className="flex items-center gap-1.5">
                <span className="text-[12px] text-muted">Lines</span>
                <SegmentedControl
                  label="Log line count"
                  value={lineCount}
                  onChange={setLineCount}
                  options={LINE_OPTIONS}
                  disabled={!canSystem}
                />
              </div>
            </div>
            <div className="relative min-w-[200px] flex-1 sm:max-w-xs">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted" />
              <Input
                aria-label="Filter daemon logs"
                placeholder="Search log lines…"
                value={search}
                disabled={!canSystem}
                onChange={(e) => setSearch(e.target.value)}
                className="h-8 pr-8 pl-8 text-[13px]"
              />
              {search ? (
                <button
                  type="button"
                  aria-label="Clear log search"
                  onClick={() => setSearch("")}
                  className="absolute top-1/2 right-2 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:text-fg"
                >
                  <X className="size-3.5" />
                </button>
              ) : null}
            </div>
          </div>

          {!canSystem ? (
            <p className="text-[13px] text-muted">You don't have permission to view daemon logs.</p>
          ) : logs.isLoading ? (
            <Skeleton className="h-80" />
          ) : logs.isError ? (
            <p className="text-[13px] text-bad">{errorMessage(logs.error)}</p>
          ) : (
            <div className="max-h-[58vh] overflow-auto rounded-[3px] border border-line bg-surface p-3 font-mono text-[12px] leading-relaxed">
              {filteredLines.length === 0 ? (
                <p className="text-muted">
                  {allLines.length === 0 ? "No daemon log output yet." : "No log lines match the current filter."}
                </p>
              ) : (
                filteredLines.map((line, idx) => {
                  const lvl = detectLogLevel(line);
                  return (
                    <div
                      key={idx}
                      className={cn(
                        "whitespace-pre-wrap break-all",
                        lvl === "error" ? "text-bad" : lvl === "warn" ? "text-warn" : "text-fg",
                      )}
                    >
                      {line}
                    </div>
                  );
                })
              )}
            </div>
          )}
        </CardBody>
      </Card>

      <Dialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <DialogContent
          title="Hotswap / Restart llbox"
          description="llbox will reload its binary and re-adopt running models without dropping them. Active model instances stay running across the handoff."
          footer={
            <>
              <Button variant="ghost" onClick={() => setConfirmOpen(false)} disabled={hotswap.isPending}>
                Cancel
              </Button>
              <Button variant="primary" loading={hotswap.isPending} onClick={() => hotswap.mutate()}>
                <RotateCw /> Hotswap now
              </Button>
            </>
          }
        />
      </Dialog>
    </div>
  );
}
