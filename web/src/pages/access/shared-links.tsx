import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { formatDate, timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import type { Tone } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Empty, Skeleton, Table } from "@/components/ui/misc";

type Share = {
  id: string;
  kind: string;
  title: string;
  size: number;
  created_by: string;
  created_at: number;
  expires_at: number;
  max_downloads: number;
  downloads: number;
  revoked_at?: number;
  status: "active" | "expired" | "revoked" | "exhausted" | string;
  origin: string;
};

const STATUS: Record<string, { tone: Tone; label: string }> = {
  active: { tone: "ok", label: "Active" },
  expired: { tone: "neutral", label: "Expired" },
  revoked: { tone: "bad", label: "Turned off" },
  exhausted: { tone: "warn", label: "Download limit reached" },
};
const KIND: Record<string, string> = { recipe: "Engine recipe", bundle: "Engine and models", model: "Model settings" };

function expiresIn(ms: number): string {
  const s = Math.round((ms - Date.now()) / 1000);
  if (s <= 0) return "expired";
  if (s < 3600) return `in ${Math.max(1, Math.round(s / 60))} min`;
  if (s < 86400) return `in ${Math.round(s / 3600)} h`;
  return `in ${Math.round(s / 86400)} days`;
}

export function SharedLinksPanel() {
  const qc = useQueryClient();
  const everyone = useCan("settings.manage");
  const q = useQuery({
    queryKey: ["shares"],
    queryFn: async () => (await api.get<{ shares: Share[] | null }>("/shares")).shares ?? [],
    refetchInterval: 30_000,
  });
  const revoke = useMutation({
    mutationFn: (id: string) => api.del(`/shares/${seg(id)}`),
    onSuccess: () => {
      toast.success("Link turned off");
      void qc.invalidateQueries({ queryKey: ["shares"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  if (q.isPending) return <Skeleton className="h-40" />;
  if (q.isError) return <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(q.error)}</p>;
  const list = q.data;
  return (
    <div className="space-y-3">
      <p className="text-[13px] text-muted">
        Links you made to share an engine or a model's settings. {everyone ? "You see everyone's links. " : ""}Make one from an engine or model page with Share. The link itself is shown only when you create it.
      </p>
      <Card>
        {!list.length ? (
          <Empty icon={<Link2 />} title="No shared links yet">
            Open an engine or a model and choose Share to make a link you can send to someone.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <th>What</th>
                <th>Status</th>
                <th className="hidden sm:table-cell">Downloads</th>
                <th className="hidden sm:table-cell">Expires</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((s) => {
                const st = STATUS[s.status] ?? { tone: "neutral" as Tone, label: s.status };
                return (
                  <tr key={s.id}>
                    <td className="max-w-64 sm:min-w-44">
                      <div className="truncate font-medium">{s.title || "Untitled"}</div>
                      <div className="text-xs text-muted">{KIND[s.kind] ?? s.kind} · made {timeAgo(new Date(s.created_at).toISOString())}</div>
                      <div className="mt-0.5 text-xs text-faint sm:hidden">
                        {s.downloads}{s.max_downloads ? ` of ${s.max_downloads}` : ""} {s.downloads === 1 && !s.max_downloads ? "download" : "downloads"} · {s.status === "active" ? `expires ${expiresIn(s.expires_at)}` : formatDate(new Date(s.expires_at).toISOString())}
                      </div>
                    </td>
                    <td><Badge tone={st.tone}>{st.label}</Badge></td>
                    <td className="hidden tabular whitespace-nowrap sm:table-cell">{s.downloads}{s.max_downloads ? ` of ${s.max_downloads}` : ""}</td>
                    <td className="hidden whitespace-nowrap text-muted sm:table-cell">{s.status === "active" ? expiresIn(s.expires_at) : formatDate(new Date(s.expires_at).toISOString())}</td>
                    <td className="whitespace-nowrap text-right">
                      {s.status === "active" ? (
                        <Confirm
                          trigger={<Button size="sm" variant="ghost">Turn off</Button>}
                          danger
                          title="Turn off this link?"
                          description="Anyone who has the link will no longer be able to download it. This can't be undone, but you can make a new link."
                          confirmLabel="Turn off"
                          onConfirm={() => revoke.mutateAsync(s.id).catch(() => undefined)}
                        />
                      ) : null}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        )}
      </Card>
    </div>
  );
}
