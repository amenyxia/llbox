import { Network } from "lucide-react";
import { PageHeader, Empty } from "@/components/ui/misc";
import { Card } from "@/components/ui/card";

export function NetworkPage() {
  return (
    <>
      <PageHeader title="Network" description="Your other llbox nodes, working together." />
      <Card>
        <Empty icon={<Network />} title="Linking nodes is coming soon">
          You'll be able to pair your machines so models on any of them are reachable from all of them.
        </Empty>
      </Card>
    </>
  );
}
