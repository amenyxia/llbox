import { useQuery } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import { api } from "./api";
import { useCan } from "./auth";

// The computers that can be managed from this screen: this one plus every
// linked one. Same query (and key) as the Network page uses.
export type LinkedComputer = {
  id: string;
  name: string;
  /** "worker" for a rented/remote machine without its own web interface. */
  role?: string;
  /** What apps put before a model name to use it ("d" for d:qwen3). */
  prefix?: string;
  online: boolean;
  lastSeen?: number;
  /** How many models it last said it had. */
  models?: number;
};

type MeshPeer = { id: string; name: string; role?: string; prefix?: string; last_seen?: number; revoked_at?: number; descriptor?: { models?: unknown[] | null } };
type Mesh = { id: string; name: string; prefix?: string; peers: MeshPeer[] | null };

/** A computer counts as online when we heard from it in the last 30 seconds. */
const ONLINE_MS = 30_000;

export function useComputers() {
  const can = useCan("system.read");
  const q = useQuery({ enabled: can, queryKey: ["mesh"], queryFn: () => api.get<Mesh>("/mesh"), refetchInterval: 5000 });
  const now = Date.now();
  const linked: LinkedComputer[] = (q.data?.peers ?? [])
    .filter((p) => !p.revoked_at)
    .map((p) => ({ id: p.id, name: p.name, role: p.role, prefix: p.prefix, online: !!p.last_seen && now - p.last_seen < ONLINE_MS, lastSeen: p.last_seen, models: p.descriptor?.models?.length }));
  return { self: q.data ? { id: q.data.id, name: q.data.name, prefix: q.data.prefix } : undefined, linked, loaded: !!q.data };
}

/** Which computer is being managed (from `?on=`), and whether it's another one. */
export function useManaged() {
  const on = useSearch({ strict: false }).on;
  const { linked, loaded } = useComputers();
  const id = on ?? "";
  const computer = linked.find((c) => c.id === id);
  return { id, computer, name: computer?.name ?? "that computer", remote: !!id, known: loaded };
}
