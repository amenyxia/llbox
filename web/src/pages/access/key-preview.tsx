import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, errorMessage } from "@/lib/api";
import { Skeleton } from "@/components/ui/misc";

/** A value that follows `value` after it has stopped changing for `ms`. */
function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}

/** The model names a key with these grants can use, as the gateway itself would list them. */
export function ModelPreview({ models, protocols, choose }: { models: string[]; protocols: string[]; choose: boolean }) {
  const grants = useDebounced({ models, protocols, mounts: [], nodes: [], capabilities: [], choose_computer: choose }, 300);
  const q = useQuery({
    queryKey: ["status", "key-preview", grants],
    queryFn: async () => (await api.post<{ models: string[] }>("/keys/preview-models", { grants })).models,
    placeholderData: (prev) => prev,
    retry: false,
  });
  const shown = 40;
  const list = q.data ?? [];
  return (
    <div className="space-y-1.5 rounded-xl border border-line bg-raised/40 p-3" aria-live="polite">
      <div className="text-[13px] font-medium">This key can use</div>
      {q.error ? (
        <p className="text-xs text-bad">{errorMessage(q.error)}</p>
      ) : q.isLoading ? (
        <Skeleton className="h-6" />
      ) : list.length === 0 ? (
        <p className="text-xs text-muted">No models right now. Check the patterns above, and that a model is installed.</p>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {list.slice(0, shown).map((m) => (
            <span key={m} className="max-w-full truncate rounded-md border border-line bg-surface px-2 py-0.5 font-mono text-[12px]">
              {m}
            </span>
          ))}
          {list.length > shown ? <span className="px-1 py-0.5 text-xs text-muted">and {list.length - shown} more</span> : null}
        </div>
      )}
    </div>
  );
}
