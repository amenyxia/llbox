import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Laptop, LogOut } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg, setCsrf } from "@/lib/api";
import { formatDate, timeAgo } from "@/lib/utils";
import type { Me } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Empty, Skeleton } from "@/components/ui/misc";

type Session = { id: string; current: boolean; created_at: string; last_seen_at: string; expires_at: string; ip: string; user_agent: string };

/** "Firefox on Linux" from a user-agent string, best effort. */
function describeAgent(ua: string): string {
  const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : /curl/i.test(ua) ? "curl" : "A browser";
  const os = /Windows/.test(ua) ? "Windows" : /Android/.test(ua) ? "Android" : /iPhone|iPad/.test(ua) ? "iOS" : /Mac OS/.test(ua) ? "macOS" : /Linux/.test(ua) ? "Linux" : "";
  return os ? `${browser} on ${os}` : browser;
}

export function SessionsPanel() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["sessions"], queryFn: async () => (await api.get<{ sessions: Session[] }>("/auth/sessions")).sessions });
  const revoke = useMutation({
    mutationFn: (id: string) => api.del(`/auth/sessions/${seg(id)}`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["sessions"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const revokeOthers = useMutation({
    mutationFn: () => api.post("/auth/sessions/revoke-others"),
    onSuccess: () => {
      toast.success("Signed out everywhere else");
      qc.invalidateQueries({ queryKey: ["sessions"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const list = q.data ?? [];
  return (
    <div className="grid items-start gap-6 lg:grid-cols-[1.4fr_1fr]">
      <Card>
        <CardHeader
          title="Where you're signed in"
          description="If you don't recognise one, sign it out and change your password."
          actions={
            list.length > 1 ? (
              <Confirm
                trigger={
                  <Button size="sm" variant="outline">
                    <LogOut /> Sign out others
                  </Button>
                }
                title="Sign out everywhere else?"
                description="Every other browser or device will have to sign in again. This one stays signed in."
                confirmLabel="Sign them out"
                onConfirm={() => revokeOthers.mutateAsync()}
              />
            ) : null
          }
        />
        <CardBody>
          {q.isLoading ? (
            <Skeleton className="h-20" />
          ) : q.error ? (
            <p className="text-[13px] text-bad">{errorMessage(q.error)}</p>
          ) : list.length === 0 ? (
            <Empty title="No sessions" />
          ) : (
            <ul className="divide-y divide-line">
              {list.map((s) => (
                <li key={s.id} className="flex items-center gap-3 py-3">
                  <Laptop className="size-5 shrink-0 text-muted" />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2 text-[13.5px] font-medium">
                      {describeAgent(s.user_agent)}
                      {s.current ? <Badge tone="ok">This device</Badge> : null}
                    </div>
                    <div className="truncate text-xs text-muted">
                      {s.ip} · active {timeAgo(s.last_seen_at)} · signed in {formatDate(s.created_at)}
                    </div>
                  </div>
                  {!s.current ? (
                    <Button size="sm" variant="ghost" loading={revoke.isPending && revoke.variables === s.id} onClick={() => revoke.mutate(s.id)}>
                      Sign out
                    </Button>
                  ) : null}
                </li>
              ))}
            </ul>
          )}
        </CardBody>
      </Card>
      <PasswordForm />
    </div>
  );
}

function PasswordForm() {
  const qc = useQueryClient();
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const mismatch = again !== "" && again !== next;
  const m = useMutation({
    mutationFn: () => api.post<Me>("/auth/password", { current: cur, new: next }),
    onSuccess: (me) => {
      setCsrf(me.csrf); // the server issued a fresh session
      toast.success("Password changed. Other devices were signed out.");
      setCur("");
      setNext("");
      setAgain("");
      qc.invalidateQueries({ queryKey: ["sessions"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Card>
      <CardHeader title="Change your password" description="Other devices are signed out when you change it." />
      <CardBody>
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (!mismatch) m.mutate();
          }}
        >
          <Field label="Current password" htmlFor="pw-cur">
            <Input id="pw-cur" type="password" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} />
          </Field>
          <Field label="New password" htmlFor="pw-new" help="At least 10 characters.">
            <Input id="pw-new" type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
          </Field>
          <Field label="New password again" htmlFor="pw-again" error={mismatch ? "These don't match yet." : undefined}>
            <Input id="pw-again" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
          </Field>
          <Button type="submit" variant="primary" loading={m.isPending} disabled={!cur || !next || mismatch || !again}>
            Change password
          </Button>
        </form>
      </CardBody>
    </Card>
  );
}
