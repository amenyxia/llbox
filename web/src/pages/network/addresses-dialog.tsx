import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { AddressList } from "./address-list";
import type { AddressSuggestion } from "./types";

/** Edit the addresses other computers use to reach this one. Applies at once, no restart. */
export function AddressesDialog({ open, onOpenChange, current }: { open: boolean; onOpenChange: (o: boolean) => void; current: string[] }) {
  const qc = useQueryClient();
  const [list, setList] = useState(current);
  const wasOpen = useRef(false);
  useEffect(() => {
    // Only seed when the dialog transitions from closed → open so 5s /mesh polling doesn't wipe edits.
    if (open && !wasOpen.current) setList(current);
    wasOpen.current = open;
  }, [open, current]);
  const sugg = useQuery({
    queryKey: ["mesh-address-suggestions"],
    queryFn: () => api.get<{ suggestions: AddressSuggestion[] }>("/mesh/address-suggestions"),
    enabled: open,
    staleTime: 30_000,
  });
  const save = useMutation({
    mutationFn: () => api.put<{ addresses: string[] }>("/mesh/addresses", { addresses: list }),
    onSuccess: () => {
      toast.success("Addresses saved", { description: "Other computers will use them right away." });
      void qc.invalidateQueries({ queryKey: ["mesh"] });
      onOpenChange(false);
    },
  });
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open ? (
        <DialogContent
          title="Addresses other computers use"
          description="Other computers try these in order until one works. Put your home network address first, then a VPN or public address for when the computer is away."
          footer={
            <>
              <Button variant="ghost" onClick={() => onOpenChange(false)}>
                Cancel
              </Button>
              <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
                Save
              </Button>
            </>
          }
        >
          <div className="space-y-3">
            <AddressList label="Add an address" value={list} onChange={setList} suggestions={sugg.data?.suggestions ?? []} />
            {list.length === 0 ? <p className="text-[13px] text-warn">With no address, other computers can't reach this one.</p> : null}
            {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">{errorMessage(save.error)}</p> : null}
          </div>
        </DialogContent>
      ) : null}
    </Dialog>
  );
}
