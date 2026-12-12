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
  const first = models ? "scheduling" : "node";
  const [tab, setTab] = useTabPref("settings", first, [
    ...(models ? ["scheduling"] : []), ...(models && costs ? ["pricing"] : []), ...(installs ? ["catalogs"] : []), "node", "system", "features", "appearance",
  ]);
  return (
    <div>
      <PageHeader title="Settings" description="How this node shares its memory, which optional features show, and how it looks." />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          {models ? (
            <TabsTrigger value="scheduling">
              <CalendarClock /> Scheduling
            </TabsTrigger>
          ) : null}
          {models && costs ? (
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
          <TabsTrigger value="system">
            <Terminal /> System
          </TabsTrigger>
          <TabsTrigger value="features">
            <SlidersHorizontal /> Your features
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
        {models && costs ? (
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
        <TabsContent value="system" className="pt-4">
          <SystemTab />
        </TabsContent>
        <TabsContent value="features" className="pt-4">
          <FeaturesPanel />
        </TabsContent>
        <TabsContent value="appearance" className="pt-4">
          <AppearancePanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}
