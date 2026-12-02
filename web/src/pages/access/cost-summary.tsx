import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { api, errorMessage } from "@/lib/api";
import { money, type CostSummary } from "@/lib/costs";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Skeleton, Stat, Table } from "@/components/ui/misc";

/** Usage → what the computers cost over the chosen days (needs the costs feature). */
export function CostSummaryCard({ from, to }: { from: string; to: string }) {
  const q = useQuery({
    queryKey: ["costs", "summary", from, to],
    queryFn: () => api.get<CostSummary>("/costs/summary", { from, to }),
    refetchInterval: 60_000,
  });
  if (q.isLoading) return <Skeleton className="h-32" />;
  if (q.error) return <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>;
  const s = q.data!;
  const priced = s.computers.filter((c) => c.hourly);
  return (
    <Card>
      <CardHeader title="What the computers cost" description="Estimates from each computer's hourly cost. Not a bill." />
      <CardBody className="space-y-3">
        {priced.length === 0 ? (
          <p className="text-[13px] text-muted">
            No computer has an hourly cost yet. Set one in <Link to="/settings" className="text-accent hover:underline">Settings → Pricing</Link> to see estimates here.
          </p>
        ) : (
          <>
            <div className="grid gap-3 sm:grid-cols-2">
              <Stat label="Estimated cost of the work done" value={money(s.estimated, s.currency)} />
              <Stat label="Running cost" value={money(s.running, s.currency)} />
            </div>
            <p className="text-xs text-muted">
              Estimated: the time a computer spent answering requests × its hourly cost. Running cost: what a computer costs whether busy or not, a rented one by the hour and your own for its idle electricity.
            </p>
            <Table>
              <thead>
                <tr>
                  <th>Computer</th>
                  <th className="text-right">Hours busy</th>
                  <th className="text-right">Estimated</th>
                  <th className="text-right">Running</th>
                </tr>
              </thead>
              <tbody>
                {s.computers.map((c) => (
                  <tr key={c.computer}>
                    <td className="max-w-48 truncate">{c.name}</td>
                    <td className="text-right tabular">{(c.busy_seconds / 3600).toFixed(1)}</td>
                    <td className="text-right tabular">{c.hourly ? money(c.estimated, s.currency) : "—"}</td>
                    <td className="text-right tabular">{c.hourly ? money(c.running, s.currency) : "—"}</td>
                  </tr>
                ))}
              </tbody>
            </Table>
            <p className="text-xs text-faint">Over {s.hours.toFixed(0)} hours, {s.from} to {s.to} (UTC), from request records kept for 90 days.</p>
          </>
        )}
      </CardBody>
    </Card>
  );
}
