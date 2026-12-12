import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Check, Copy, Globe, ListChecks, Radio, RefreshCw, ScrollText } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useTabPref } from "@/lib/tab-pref";
import { copyText } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Code, Empty, PageHeader, Skeleton } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { stripAnsi } from "../engines/shared";
import { LivePanel } from "./live";
import { RequestsPanel } from "./requests";
import { TasksPanel } from "./tasks";

function extractLogText(res: unknown): string {
  let raw = "";
  if (typeof res === "string") raw = res;
  else if (Array.isArray(res)) raw = res.map(String).join("\n");
  else if (res && typeof res === "object") {
    const obj = res as { lines?: unknown; text?: unknown; log?: unknown };
    if (Array.isArray(obj.lines)) raw = obj.lines.map(String).join("\n");
    else if (typeof obj.text === "string") raw = obj.text;
    else if (typeof obj.log === "string") raw = obj.log;
  }
  return stripAnsi(raw);
}

function SystemLogPanel() {
  const [copied, setCopied] = useState(false);
  const q = useQuery({
    queryKey: ["system", "logs", 300],
    queryFn: () => api.get<unknown>("/system/logs", { lines: 300 }),
  });
  const text = q.data !== undefined ? extractLogText(q.data) : "";

  const copy = async () => {
    if (await copyText(text)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } else {
      toast.error("Couldn't copy log");
    }
  };

  return (
    <Card>
      <CardHeader
        title="System log"
        description="Latest 300 lines."
        actions={
          <>
            <Button size="sm" variant="outline" loading={q.isFetching} onClick={() => void q.refetch()}>
              <RefreshCw /> Refresh
            </Button>
            <Button size="sm" variant="outline" disabled={!text} onClick={() => void copy()}>
              {copied ? <Check /> : <Copy />} {copied ? "Copied" : "Copy"}
            </Button>
          </>
        }
      />
      <CardBody>
        {q.isLoading ? (
          <Skeleton className="h-72" />
        ) : q.isError ? (
          <Empty title="Couldn't load system log">{errorMessage(q.error)}</Empty>
        ) : (
          <Code className="max-h-[65vh]">{text || "No log output."}</Code>
        )}
      </CardBody>
    </Card>
  );
}

export function ActivityPage() {
  const canTasks = useCan("installs.read");
  const canHistory = useCan("history.read");
  const canSystem = useCan("system.read");
  const first = canTasks ? "tasks" : canHistory ? "requests" : "live";
  const [tab, setTab] = useTabPref("activity", first, [
    ...(canTasks ? ["tasks"] : []),
    ...(canHistory ? ["requests"] : []),
    "live",
    ...(canSystem ? ["logs"] : []),
  ]);
  return (
    <div>
      <PageHeader title="Activity" />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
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
          <TabsTrigger value="live">
            <Radio /> Live
          </TabsTrigger>
          {canSystem ? (
            <TabsTrigger value="logs">
              <ScrollText /> System log
            </TabsTrigger>
          ) : null}
        </TabsList>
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
        <TabsContent value="live" forceMount className="pt-4 data-[state=inactive]:hidden">
          <LivePanel />
        </TabsContent>
        {canSystem ? (
          <TabsContent value="logs" className="pt-4">
            <SystemLogPanel />
          </TabsContent>
        ) : null}
      </Tabs>
    </div>
  );
}
