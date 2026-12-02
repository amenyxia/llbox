import { CalendarClock, Coins, Palette, Server, Store } from "lucide-react";
import { useCan } from "@/lib/auth";
import { SharedNote } from "@/components/remote";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { AppearancePanel } from "./appearance";
import { CatalogsPanel } from "./catalogs";
import { NodePanel } from "./node";
import { PricingPanel } from "./pricing";
import { SchedulingPanel } from "./scheduling";

export function SettingsPage() {
  const models = useCan("models.read");
  const installs = useCan("installs.read");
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
          {installs ? (
            <TabsTrigger value="catalogs">
              <Store /> Catalogs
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
            <SharedNote />
            <PricingPanel />
          </TabsContent>
        ) : null}
        {installs ? (
          <TabsContent value="catalogs" className="pt-4">
            <SharedNote />
            <CatalogsPanel />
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
