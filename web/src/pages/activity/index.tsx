import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { BarChart3, Check, Copy, Globe, ListChecks, Radio, RefreshCw, ScrollText, Search, X } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useTabPref } from "@/lib/tab-pref";
import { cn, copyText } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { stripAnsi } from "../engines/shared";
import { LivePanel } from "./live";
import { RequestsPanel } from "./requests";
import { StatsPanel } from "./stats";
import { TasksPanel } from "./tasks";

type LogLevel = "all" | "info" | "warn" | "error";

const LEVEL_OPTIONS: readonly { value: LogLevel; label: string }[] = [
  { value: "all", label: "All" },
  { value: "info", label: "Info" },
  { value: "warn", label: "Warn" },
  { value: "error", label: "Error" },
];

const LINE_COUNT_OPTIONS = [
  { value: "200", label: "200 lines" },
  { value: "500", label: "500 lines" },
  { value: "1000", label: "1000 lines" },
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

function SystemLogPanel() {
  const [autoRefresh, setAutoRefresh] = useState(false);
  const [level, setLevel] = useState<LogLevel>("all");
  const [search, setSearch] = useState("");
  const [lineCount, setLineCount] = useState("200");
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    };
  }, []);

  const lines = Number(lineCount) || 200;
  const q = useQuery({
    queryKey: ["system", "logs", lines],
    queryFn: () => api.get<unknown>("/system/logs", { lines }),
    refetchInterval: autoRefresh ? 3_000 : false,
  });

  const allLines = useMemo(() => (q.data !== undefined ? extractLogLines(q.data) : []), [q.data]);

  const filteredLines = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return allLines.filter((line) => {
      if (level !== "all" && detectLogLevel(line) !== level) return false;
      if (needle && !line.toLowerCase().includes(needle)) return false;
      return true;
    });
  }, [allLines, level, search]);

  const filteredText = useMemo(() => filteredLines.join("\n"), [filteredLines]);

  const copy = async () => {
    if (!filteredText) return;
    if (await copyText(filteredText)) {
      setCopied(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(false), 1800);
    } else {
      toast.error("Couldn't copy log");
    }
  };

  return (
    <Card>
      <CardHeader
        title="System log"
        description={
          allLines.length > 0
            ? `Showing ${filteredLines.length} of ${allLines.length} latest lines.`
            : `Latest ${lines} lines from the daemon log.`
        }
        actions={
          <div className="flex flex-wrap items-center gap-1.5 sm:justify-end">
            <div className="mr-1 flex items-center gap-2">
              <Switch
                id="activity-logs-autorefresh"
                label="Auto-refresh every 3s"
                checked={autoRefresh}
                onChange={setAutoRefresh}
              />
              <label
                htmlFor="activity-logs-autorefresh"
                className="cursor-pointer text-[12.5px] font-medium whitespace-nowrap text-muted select-none"
              >
                Auto (3s)
              </label>
            </div>
            <div className="w-28">
              <Select
                aria-label="Line count"
                value={lineCount}
                onChange={setLineCount}
                options={LINE_COUNT_OPTIONS}
                className="h-8 px-2.5 text-[12.5px]"
              />
            </div>
            <Button size="sm" variant="outline" loading={q.isFetching} onClick={() => void q.refetch()}>
              <RefreshCw /> Refresh
            </Button>
            <Button size="sm" variant="outline" disabled={!filteredText} onClick={() => void copy()}>
              {copied ? <Check /> : <Copy />} {copied ? "Copied" : "Copy"}
            </Button>
          </div>
        }
      />
      <CardBody className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <SegmentedControl label="Log level" value={level} onChange={setLevel} options={LEVEL_OPTIONS} />
          <div className="relative min-w-[200px] flex-1 sm:max-w-xs">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted" />
            <Input
              aria-label="Filter system logs"
              placeholder="Search log lines…"
              value={search}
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

        {q.isLoading ? (
          <Skeleton className="h-80" />
        ) : q.isError ? (
          <Empty title="Couldn't load system log">{errorMessage(q.error)}</Empty>
        ) : (
          <div className="max-h-[65vh] overflow-auto rounded-[3px] border border-line bg-surface p-3 font-mono text-[12px] leading-relaxed">
            {filteredLines.length === 0 ? (
              <p className="text-muted">
                {allLines.length === 0 ? "No log output." : "No log lines match the current filter."}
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
  );
}

export function ActivityPage() {
  const canModels = useCan("models.read");
  const canTasks = useCan("installs.read");
  const canHistory = useCan("history.read");
  const canSystem = useCan("system.read");
  const ops = useFeature("ops");
  const available = [
    ...(canModels ? ["stats"] : []),
    ...(canTasks ? ["tasks"] : []),
    ...(canHistory ? ["requests"] : []),
    ...(ops ? ["live"] : []),
    ...(ops && canSystem ? ["logs"] : []),
  ];
  const first = available[0] ?? "stats";
  const [tab, setTab] = useTabPref("activity", first, available);
  return (
    <div>
      <PageHeader title="Activity" />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          {canModels ? (
            <TabsTrigger value="stats">
              <BarChart3 /> Stats
            </TabsTrigger>
          ) : null}
          {canTasks ? (
            <TabsTrigger value="tasks">
              <ListChecks /> Tasks
            </TabsTrigger>
          ) : null}
          {canHistory ? (
            <TabsTrigger value="requests">
              <Globe /> Requests
            </TabsTrigger>
          ) : null}
          {ops ? (
            <TabsTrigger value="live">
              <Radio /> Live
            </TabsTrigger>
          ) : null}
          {ops && canSystem ? (
            <TabsTrigger value="logs">
              <ScrollText /> System log
            </TabsTrigger>
          ) : null}
        </TabsList>
        {canModels ? (
          <TabsContent value="stats" className="pt-4">
            <StatsPanel />
          </TabsContent>
        ) : null}
        {canTasks ? (
          <TabsContent value="tasks" className="pt-4">
            <TasksPanel />
          </TabsContent>
        ) : null}
        {canHistory ? (
          <TabsContent value="requests" className="pt-4">
            <RequestsPanel />
          </TabsContent>
        ) : null}
        {ops ? (
          <TabsContent value="live" forceMount className="pt-4 data-[state=inactive]:hidden">
            <LivePanel />
          </TabsContent>
        ) : null}
        {ops && canSystem ? (
          <TabsContent value="logs" className="pt-4">
            <SystemLogPanel />
          </TabsContent>
        ) : null}
      </Tabs>
    </div>
  );
}
