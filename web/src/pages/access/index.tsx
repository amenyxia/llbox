import { BarChart3, KeyRound, Link2, Monitor, Users } from "lucide-react";
import { useCan, useMe } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useTabPref } from "@/lib/tab-pref";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { AccountsPanel } from "./accounts";
import { KeysPanel } from "./keys";
import { SharedLinksPanel } from "./shared-links";
import { SessionsPanel } from "./sessions";
import { UsagePanel } from "./usage";

export function AccessPage() {
  const { me } = useMe();
  const keys = useCan("keys.manage");
  const accounts = useCan("accounts.manage");
  const usage = useCan("keys.admin");
  const opsOn = useFeature("ops");
  const shares = useCan("shares.create") && opsOn;
  const isAccount = me.kind === "account";
  const first = keys ? "keys" : accounts ? "accounts" : shares ? "shared" : isAccount ? "sessions" : "usage";
  const [tab, setTab] = useTabPref("access", first, [
    ...(keys ? ["keys"] : []), ...(accounts ? ["accounts"] : []), ...(shares ? ["shared"] : []), ...(isAccount ? ["sessions"] : []), ...(usage ? ["usage"] : []),
  ]);
  return (
    <div>
      <PageHeader title="Access" description="Who and what can use this node: API keys for apps, accounts for people, and your own sign-ins." />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          {keys ? (
            <TabsTrigger value="keys">
              <KeyRound /> API keys
            </TabsTrigger>
          ) : null}
          {accounts ? (
            <TabsTrigger value="accounts">
              <Users /> People & roles
            </TabsTrigger>
          ) : null}
          {shares ? (
            <TabsTrigger value="shared">
              <Link2 /> Shared links
            </TabsTrigger>
          ) : null}
          {isAccount ? (
            <TabsTrigger value="sessions">
              <Monitor /> My sign-ins
            </TabsTrigger>
          ) : null}
          {usage ? (
            <TabsTrigger value="usage">
              <BarChart3 /> Usage
            </TabsTrigger>
          ) : null}
        </TabsList>
        {keys ? (
          <TabsContent value="keys" className="pt-4">
            <KeysPanel />
          </TabsContent>
        ) : null}
        {accounts ? (
          <TabsContent value="accounts" className="pt-4">
            <AccountsPanel />
          </TabsContent>
        ) : null}
        {shares ? (
          <TabsContent value="shared" className="pt-4">
            <SharedLinksPanel />
          </TabsContent>
        ) : null}
        {isAccount ? (
          <TabsContent value="sessions" className="pt-4">
            <SessionsPanel />
          </TabsContent>
        ) : null}
        {usage ? (
          <TabsContent value="usage" className="pt-4">
            <UsagePanel />
          </TabsContent>
        ) : null}
      </Tabs>
    </div>
  );
}
