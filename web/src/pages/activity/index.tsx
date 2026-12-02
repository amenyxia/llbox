import { ListChecks, Radio, Globe } from "lucide-react";
import { useCan } from "@/lib/auth";
import { useTabPref } from "@/lib/tab-pref";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { LivePanel } from "./live";
import { RequestsPanel } from "./requests";
import { TasksPanel } from "./tasks";

export function ActivityPage() {
  const canTasks = useCan("installs.read");
  const canHistory = useCan("history.read");
  const first = canTasks ? "tasks" : canHistory ? "requests" : "live";
  const [tab, setTab] = useTabPref("activity", first, [...(canTasks ? ["tasks"] : []), ...(canHistory ? ["requests"] : []), "live"]);
  return (
    <div>
      <PageHeader title="Activity" description="What your node is doing and what has happened lately." />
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
        <TabsContent value="live" className="pt-4">
          <LivePanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}
