import { BarChart3, KeyRound, Monitor, Users } from "lucide-react";
import { useCan, useMe } from "@/lib/auth";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { AccountsPanel } from "./accounts";
import { KeysPanel } from "./keys";
import { SessionsPanel } from "./sessions";
import { UsagePanel } from "./usage";

export function AccessPage() {
  const { me } = useMe();
  const accounts = useCan("accounts.manage");
  const usage = useCan("keys.admin");
  const isAccount = me.kind === "account";
  return (
    <div>
      <PageHeader title="Access" description="Who and what can use this node: API keys for apps, accounts for people, and your own sign-ins." />
      <Tabs defaultValue="keys">
        <TabsList>
          <TabsTrigger value="keys">
            <KeyRound /> API keys
          </TabsTrigger>
          {accounts ? (
            <TabsTrigger value="accounts">
              <Users /> People & roles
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
        <TabsContent value="keys" className="pt-4">
          <KeysPanel />
        </TabsContent>
        {accounts ? (
          <TabsContent value="accounts" className="pt-4">
            <AccountsPanel />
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
