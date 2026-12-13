import { CalendarClock, Coins, Palette, Server, SlidersHorizontal, Store, Terminal } from "lucide-react";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useTabPref } from "@/lib/tab-pref";
import { SharedNote } from "@/components/remote";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { AppearancePanel } from "./appearance";
import { CatalogsPanel } from "./catalogs";
import { FeaturesPanel } from "./features";
import { NodePanel } from "./node";
import { PricingPanel } from "./pricing";
import { SchedulingPanel } from "./scheduling";
import { SystemTab } from "./system";

export function SettingsPage() {
  const models = useCan("models.read");
  const installs = useCan("installs.read");
  const costs = useFeature("costs");
  const ops = useFeature("ops");
  const [tab, setTab] = useTabPref("settings", "node", [
    "node",
    "features",
    "appearance",
    ...(models && ops ? ["scheduling"] : []),
    ...(models && costs ? ["pricing"] : []),
    ...(installs && ops ? ["catalogs"] : []),
    ...(ops ? ["system"] : []),
  ]);
  return (
    <div>
      <PageHeader title="Settings" description="Manage this node, choose which optional features show, and customize appearance." />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="node">
            <Server /> This node
          </TabsTrigger>
          <TabsTrigger value="features">
            <SlidersHorizontal /> Features
          </TabsTrigger>
          <TabsTrigger value="appearance">
            <Palette /> Appearance
          </TabsTrigger>
          {models && ops ? (
            <TabsTrigger value="scheduling">
              <CalendarClock /> Scheduling
            </TabsTrigger>
          ) : null}
          {models && costs ? (
            <TabsTrigger value="pricing">
              <Coins /> Pricing
            </TabsTrigger>
          ) : null}
          {installs && ops ? (
            <TabsTrigger value="catalogs">
              <Store /> Catalogs
            </TabsTrigger>
          ) : null}
          {ops ? (
            <TabsTrigger value="system">
              <Terminal /> System
            </TabsTrigger>
          ) : null}
        </TabsList>
        <TabsContent value="node" className="pt-4">
          <NodePanel />
        </TabsContent>
        <TabsContent value="features" className="pt-4">
          <FeaturesPanel />
        </TabsContent>
        <TabsContent value="appearance" className="pt-4">
          <AppearancePanel />
        </TabsContent>
        {models && ops ? (
          <TabsContent value="scheduling" className="pt-4">
            <SchedulingPanel />
          </TabsContent>
        ) : null}
        {models && costs ? (
          <TabsContent value="pricing" className="pt-4">
            <SharedNote />
            <PricingPanel />
          </TabsContent>
        ) : null}
        {installs && ops ? (
          <TabsContent value="catalogs" className="pt-4">
            <SharedNote />
            <CatalogsPanel />
          </TabsContent>
        ) : null}
        {ops ? (
          <TabsContent value="system" className="pt-4">
            <SystemTab />
          </TabsContent>
        ) : null}
      </Tabs>
    </div>
  );
}
