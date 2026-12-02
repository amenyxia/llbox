import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Download, RefreshCw } from "lucide-react";
import { apiUrl, api, errorMessage } from "@/lib/api";
import { agoText, fullTime } from "@/lib/since";
import { formatBytes } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { JoinLine, type Invited } from "./link-dialog";
import type { Backup, Peer } from "./types";

/** What a computer's card says about its backup, in plain words. */
export function backupText(b: Backup | undefined): string {
  if (!b) return "No backup yet";
  if (b.too_big) return "Backup too big";
  return `Backed up ${agoText(b.at)} (${formatBytes(b.size)})`;
}

/**
 * The backup line of a computer's card, with a button to download the raw
 * bundle. The bundle holds settings only: never passwords, tokens or files.
 */
export function BackupLine({ id, backup, canManage, self }: { id: string; backup?: Backup; canManage: boolean; self?: boolean }) {
  const usable = !!backup && !backup.too_big;
  return (
    <div className="mt-3 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-[13px]">
      <p className={backup?.too_big ? "text-warn" : "text-muted"} title={backup && !backup.too_big ? fullTime(backup.at) : undefined}>
        {backupText(backup)}
        {backup?.too_big ? <span className="block text-xs">It's past the 20 MB limit, so it isn't being kept. Its other settings still work.</span> : null}
      </p>
      {canManage && (usable || self) ? (
        <a href={apiUrl(`/mesh/peers/${encodeURIComponent(id)}/backup`)} download>
          <Button size="sm" variant="ghost" tabIndex={-1}>
            <Download /> Download backup
          </Button>
        </a>
      ) : null}
    </div>
  );
}

/** Replacing a computer that is gone: a code for the new one that takes over its name, prefix and settings. */
export function ReplaceButton({ peer }: { peer: Peer }) {
  const [open, setOpen] = useState(false);
  const [restore, setRestore] = useState(true);
  const hasBackup = !!peer.backup && !peer.backup.too_big;
  const make = useMutation({
    mutationFn: (withoutRestore: boolean) => api.post<Invited>(`/mesh/peers/${encodeURIComponent(peer.id)}/replace`, { without_restore: withoutRestore }),
  });
  const worker = peer.role === "worker";
  return (
    <>
      <Button size="sm" variant="outline" onClick={() => { setOpen(true); setRestore(hasBackup); make.reset(); }}>
        <RefreshCw /> Replace this computer
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        {open ? (
          <DialogContent
            title={`Replace ${peer.name}?`}
            description={`Use this when ${peer.name} is gone for good (a dead drive, a lost machine) and you are setting up another one in its place.`}
          >
            <div className="space-y-4 text-[13px]">
              <ul className="list-disc space-y-1.5 pl-5 text-muted">
                <li>
                  The new {worker ? "worker" : "computer"} takes over {peer.name}'s name{peer.prefix ? ` and its model prefix (${peer.prefix})` : ""}.
                </li>
                {restore ? (
                  <>
                    <li>
                      Its settings come back from the last backup{peer.backup ? `, made ${agoText(peer.backup.at)}` : ""}: model settings, panel layouts, rules, and the engines are installed again. Model files download when they are needed.
                    </li>
                    <li>Passwords and tokens are never in a backup. You'll be told which ones to enter again.</li>
                  </>
                ) : (
                  <li>Nothing else is restored: the new {worker ? "worker" : "computer"} starts empty.</li>
                )}
                <li>{peer.name} is removed as soon as the new one joins, and can't come back with its old identity.</li>
              </ul>
              {!hasBackup ? (
                <p className="rounded-lg bg-warn-soft px-3 py-2 text-warn">
                  {peer.backup?.too_big ? `${peer.name}'s backup was too big to keep.` : `No backup of ${peer.name} is kept.`} You can still replace it without restoring anything.
                </p>
              ) : (
                <label className="flex cursor-pointer items-start gap-2.5">
                  <input type="checkbox" checked={restore} onChange={(e) => { setRestore(e.target.checked); make.reset(); }} className="mt-0.5 size-4 accent-[var(--color-accent)]" />
                  <span>Restore its settings from the backup</span>
                </label>
              )}
              {make.isError ? <p className="rounded-lg bg-bad-soft px-3 py-2 break-words text-bad">{errorMessage(make.error)}</p> : null}
              {make.data ? (
                <div className="space-y-2">
                  <p className="text-muted">On the new machine, run this one line:</p>
                  <JoinLine made={make.data} worker={worker} />
                </div>
              ) : (
                <Button variant="primary" loading={make.isPending} onClick={() => make.mutate(!restore)}>
                  Make the line for the new {worker ? "worker" : "computer"}
                </Button>
              )}
            </div>
          </DialogContent>
        ) : null}
      </Dialog>
    </>
  );
}
