import { useMemo } from "react";
import { Badge } from "@/components/ui/badge";
import { Card, CardHeader } from "@/components/ui/card";
import { Table } from "@/components/ui/misc";
import { agoText, fullTime } from "@/lib/since";
import { formatNumber } from "@/lib/utils";
import { unitLabel } from "./shared";

/** A computer of the group, as the usage endpoints list it. */
export type UsageComputer = {
  id: string;
  name: string;
  self?: boolean;
  role: string;
  removed?: boolean;
  online: boolean;
  last_seen?: number;
  /** When its numbers were last current here, directly or through another computer (Unix ms). */
  as_of?: number;
};

/** Numbers older than this (as seen by the server) mean the computer is away. */
const FRESH_MS = 90_000;

/** How current one computer's numbers are, in plain words. */
export function freshness(c: UsageComputer, now: number): { away: boolean; text: string } {
  if (c.self) return { away: false, text: "this computer" };
  if (!c.as_of) return { away: true, text: "no numbers from it yet" };
  if (now - c.as_of < FRESH_MS) return { away: false, text: "up to date" };
  return { away: true, text: `offline — as of ${agoText(c.as_of)}` };
}

/** Computers whose usage counts (workers have none: their traffic is counted by the computer that served it). */
export const countingComputers = (cs: UsageComputer[]) => cs.filter((c) => c.role !== "worker");

/** Per-computer totals of one measure, with how current each computer's numbers are. */
export function ComputerBreakdown({
  rows,
  computers,
  now,
  unit,
  description = "How much each computer counted. The total above is all of them added up.",
}: {
  rows: { Node: string; Unit: string; Amount: number }[];
  computers: UsageComputer[];
  now: number;
  unit: string;
  description?: string;
}) {
  const list = useMemo(() => countingComputers(computers), [computers]);
  const totals = useMemo(() => {
    const m = new Map<string, number>();
    for (const r of rows) if (r.Unit === unit) m.set(r.Node, (m.get(r.Node) ?? 0) + r.Amount);
    return m;
  }, [rows, unit]);
  const known = new Set(list.map((c) => c.id));
  const unknown = [...totals.keys()].filter((id) => !known.has(id));
  if (list.length < 2 && unknown.length === 0) return null;
  const away = list.filter((c) => freshness(c, now).away);
  return (
    <Card>
      <CardHeader title="By computer" description={description} />
      {away.length > 0 ? (
        <p className="mx-4 mb-2 rounded-lg bg-warn-soft px-3 py-2 text-[13px] text-warn">
          {away.length === 1 ? `${away[0].name} is offline.` : `${away.length} computers are offline.`} Their numbers are included, as of the last time this computer heard from them.
        </p>
      ) : null}
      <Table>
        <thead>
          <tr>
            <th>Computer</th>
            <th>Numbers</th>
            <th className="text-right">{unitLabel(unit)}</th>
          </tr>
        </thead>
        <tbody>
          {list.map((c) => {
            const f = freshness(c, now);
            return (
              <tr key={c.id}>
                <td className="max-w-48 truncate">
                  {c.name}
                  {c.removed ? <Badge className="ml-2">Removed</Badge> : null}
                </td>
                <td className={f.away ? "text-warn" : "text-muted"} title={c.as_of ? `As of ${fullTime(c.as_of)}` : undefined}>
                  {f.text}
                </td>
                <td className="text-right tabular">{formatNumber(totals.get(c.id) ?? 0, 2)}</td>
              </tr>
            );
          })}
          {unknown.map((id) => (
            <tr key={id}>
              <td className="text-muted">Another computer</td>
              <td className="text-muted">no longer in your group</td>
              <td className="text-right tabular">{formatNumber(totals.get(id) ?? 0, 2)}</td>
            </tr>
          ))}
        </tbody>
      </Table>
    </Card>
  );
}
