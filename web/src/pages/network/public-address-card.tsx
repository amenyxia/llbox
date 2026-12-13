import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Globe, TriangleAlert } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Field, Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/misc";
import { hostOf, isPrivateHost } from "./types";

type PublicURL = { public_url: string; this_computer_override: string };

/** What the person typed, as a warning to show (or nothing). */
function warning(v: string): string | null {
  const t = v.trim();
  if (!t) return null;
  try {
    const u = new URL(/^[a-z]+:\/\//i.test(t) ? t : `https://${t}`);
    if (u.protocol === "http:" && !isPrivateHost(hostOf(u.href))) {
      return "This address starts with http://, so share links and the pages behind them cross the internet unencrypted. Use https:// unless this is a private network.";
    }
  } catch {
    return null;
  }
  return null;
}

/** The internet-facing address of the whole group, used for share links. */
export function PublicAddressCard() {
  const qc = useQueryClient();
  const canRead = useCan("system.read");
  const canEdit = useCan("settings.manage");
  const q = useQuery({
    enabled: canRead,
    queryKey: ["public-url"],
    queryFn: () => api.get<PublicURL>("/network/public-url"),
  });
  const [value, setValue] = useState("");
  const [base, setBase] = useState<string | null>(null);
  useEffect(() => {
    if (!q.data) return;
    if (base === null || value === base) {
      setValue(q.data.public_url);
      setBase(q.data.public_url);
    }
  }, [q.data, base, value]);
  const save = useMutation({
    mutationFn: (v: string) => api.put<PublicURL>("/network/public-url", { public_url: v.trim() }),
    onSuccess: (r) => {
      setBase(r.public_url);
      setValue(r.public_url);
      toast.success(r.public_url ? "Public address saved" : "Public address cleared");
      qc.setQueryData(["public-url"], r);
    },
  });
  if (!canRead) return null;
  const warn = warning(value);
  const changed = q.data ? value.trim() !== q.data.public_url : false;
  return (
    <Card variant="panel" className="p-4">
      <div className="flex flex-wrap items-center gap-2">
        <Globe className="size-4 text-muted" />
        <h2 className="text-[15px] font-semibold">Public address</h2>
      </div>
      <p className="mt-1 text-[13px] text-muted">
        The address people outside your network use, for share links. Usually your one internet-facing computer. Every linked computer can answer a share link, so you only set it once.
      </p>
      {q.isPending ? (
        <Skeleton className="mt-3 h-9" />
      ) : q.isError ? (
        <p className="mt-3 rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(q.error)}</p>
      ) : (
        <form
          className="mt-3 space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (canEdit && changed) save.mutate(value);
          }}
        >
          <Field label="Address" htmlFor="public-url" help="For example https://llbox.example.com. Leave empty to use the address each link was made on.">
            <div className="flex flex-wrap gap-2">
              <Input
                id="public-url"
                value={value}
                disabled={!canEdit}
                onChange={(e) => setValue(e.target.value)}
                placeholder="https://llbox.example.com"
                spellCheck={false}
                autoComplete="off"
                className="min-w-0 flex-1 basis-60 font-mono text-[12.5px]"
              />
              {canEdit ? (
                <Button type="submit" variant="primary" loading={save.isPending} disabled={!changed}>
                  Save
                </Button>
              ) : null}
            </div>
          </Field>
          {warn ? (
            <p className="flex items-start gap-2 rounded-[3px] bg-warn-soft px-3 py-2 text-[13px] text-warn">
              <TriangleAlert className="mt-0.5 size-4 shrink-0" /> {warn}
            </p>
          ) : null}
          {q.data.this_computer_override ? (
            <p className="text-xs text-muted">
              This computer uses its own public address instead: <span className="font-mono break-all">{q.data.this_computer_override}</span> (set in config.yaml).
            </p>
          ) : null}
          {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(save.error)}</p> : null}
        </form>
      )}
    </Card>
  );
}
