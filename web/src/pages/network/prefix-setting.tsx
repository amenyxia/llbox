import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Pencil, X } from "lucide-react";
import { api, errorMessage, seg } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

/**
 * The short name apps put before a model to use one particular computer:
 * "d:qwen3" runs on the computer whose prefix is d. A computer's own prefix
 * and a worker's are set here; another computer's is sent on to it.
 */
export function PrefixSetting({ id, name, prefix, canManage }: { id: string; name: string; prefix: string; canManage: boolean }) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState(prefix);
  const save = useMutation({
    mutationFn: (p: string) => api.put<{ prefix: string }>(`/mesh/peers/${seg(id)}/prefix`, { prefix: p }),
    onSuccess: () => {
      setEditing(false);
      void qc.invalidateQueries({ queryKey: ["mesh"] });
    },
  });
  const clean = text.trim().toLowerCase();
  const valid = /^[a-z0-9]{1,8}$/.test(clean);
  const submit = () => {
    if (valid && clean !== prefix) save.mutate(clean);
    else if (clean === prefix) setEditing(false);
  };
  return (
    <div className="min-w-0 text-[13px]">
      <div className="flex min-h-7 flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <div className="text-xs text-muted">Model prefix</div>
        {!editing && canManage ? (
          <Button
            size="sm"
            variant="ghost"
            aria-label={`Change the model prefix of ${name}`}
            onClick={() => {
              setText(prefix);
              save.reset();
              setEditing(true);
            }}
          >
            <Pencil /> Change
          </Button>
        ) : null}
      </div>
      {editing ? (
        <div className="mt-1 space-y-1.5">
          <div className="flex items-center gap-2">
            <Input
              aria-label={`Model prefix for ${name}`}
              className="w-32 font-mono"
              value={text}
              maxLength={8}
              autoFocus
              onChange={(e) => setText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") submit();
                if (e.key === "Escape") setEditing(false);
              }}
            />
            <Button size="icon-sm" variant="primary" aria-label="Save prefix" loading={save.isPending} disabled={!valid} onClick={submit}>
              <Check />
            </Button>
            <Button size="icon-sm" variant="ghost" aria-label="Cancel" onClick={() => setEditing(false)}>
              <X />
            </Button>
          </div>
          <p className="text-xs text-muted">1 to 8 letters or digits, different from every other computer's.</p>
          {save.isError ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-xs break-words text-bad">{errorMessage(save.error)}</p> : null}
        </div>
      ) : (
        <div className="mt-0.5 flex items-baseline gap-2.5">
          <code className="shrink-0 rounded-[2px] bg-raised px-1.5 py-0.5 font-mono text-[12.5px] font-semibold">{prefix}</code>
          <p className="min-w-0 text-muted">
            Apps can ask for <code className="font-mono break-all">{prefix}:&lt;model&gt;</code> to use this computer.
          </p>
        </div>
      )}
    </div>
  );
}
