import { CalendarClock, Coins, Palette, Server } from "lucide-react";
import { useCan } from "@/lib/auth";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { AppearancePanel } from "./appearance";
import { NodePanel } from "./node";
import { PricingPanel } from "./pricing";
import { SchedulingPanel } from "./scheduling";

export function SettingsPage() {
  const models = useCan("models.read");
  const first = models ? "scheduling" : "node";
  return (
    <div>
      <PageHeader title="Settings" description="How this node shares its memory, what it charges, and how it looks." />
      <Tabs defaultValue={first}>
        <TabsList>
          {models ? (
            <TabsTrigger value="scheduling">
              <CalendarClock /> Scheduling
            </TabsTrigger>
          ) : null}
          {models ? (
            <TabsTrigger value="pricing">
              <Coins /> Pricing
            </TabsTrigger>
          ) : null}
          <TabsTrigger value="node">
            <Server /> This node
          </TabsTrigger>
          <TabsTrigger value="appearance">
            <Palette /> Appearance
          </TabsTrigger>
        </TabsList>
        {models ? (
          <TabsContent value="scheduling" className="pt-4">
            <SchedulingPanel />
          </TabsContent>
        ) : null}
        {models ? (
          <TabsContent value="pricing" className="pt-4">
            <PricingPanel />
          </TabsContent>
        ) : null}
        <TabsContent value="node" className="pt-4">
          <NodePanel />
        </TabsContent>
        <TabsContent value="appearance" className="pt-4">
          <AppearancePanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}
