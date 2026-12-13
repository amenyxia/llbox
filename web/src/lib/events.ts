import { useEffect } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { apiUrl } from "./api";

// Live updates: one EventSource for the whole app. Each event type
// invalidates the queries that show it, so screens refresh themselves.
// Type prefix → query key prefixes to refresh.
const invalidates: Record<string, string[][]> = {
  "task.": [["tasks"], ["task"]],
  "install.": [["installs"], ["install"], ["restore"]],
  "installs.": [["installs"], ["install"], ["restore"]],
  "restore.": [["restore"]],
  "instance.": [["instances"], ["scheduler"], ["status"]],
  "models.": [["models"]],
  "sched.": [["scheduler"], ["instances"]],
  "account.": [["accounts"]],
  "accounts.": [["accounts"]],
  "key.": [["keys"]],
  "keys.": [["keys"]],
  "mesh.": [["mesh"], ["status"]],
  "library.": [["library"], ["recipes"]],
  "settings.": [["features"]],
  "settings.prefs": [["auth", "prefs"]],
};

type Listener = (type: string, data: unknown) => void;
const listeners = new Set<Listener>();

/** Subscribe to raw events (e.g. task progress for a toast). */
export function onEvent(fn: Listener): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

function refresh(qc: QueryClient, type: string) {
  for (const [prefix, keys] of Object.entries(invalidates)) {
    if (type.startsWith(prefix)) for (const k of keys) qc.invalidateQueries({ queryKey: k });
  }
}

/** Mount once inside the signed-in app. */
/** `node` is the computer being managed ("" = this one); each has its own stream. */
export function useEventStream(node: string) {
  const qc = useQueryClient();
  useEffect(() => {
    let es: EventSource | null = null;
    let retry = 1000;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let closed = false;
    let reconnecting = false;
    const pending = new Set<string>();
    let flush: ReturnType<typeof setTimeout> | undefined;

    const connect = () => {
      es = new EventSource(apiUrl("/stream", node), { withCredentials: true });
      es.onopen = () => {
        retry = 1000;
        if (reconnecting) {
          reconnecting = false;
          qc.invalidateQueries();
        }
      };
      const handle = (ev: MessageEvent) => {
        let data: unknown = undefined;
        try {
          data = JSON.parse(ev.data);
        } catch {
          /* ignore */
        }
        for (const l of listeners) l(ev.type, data);
        if (ev.type === "task.log") return; // log lines are for listeners only
        // Coalesce bursts (task progress) into one refresh per 250 ms.
        pending.add(ev.type);
        if (!flush)
          flush = setTimeout(() => {
            for (const t of pending) refresh(qc, t);
            pending.clear();
            flush = undefined;
          }, 250);
      };
      for (const t of [
        "task.updated", "task.log", "install.updated", "install.removed", "installs.changed",
        "restore.changed", "instance.updated", "models.changed",
        "sched.plan", "sched.idle", "sched.load_failed",
        "account.created", "account.updated", "account.deleted", "accounts.changed",
        "key.created", "keys.changed", "mesh.changed",
        "settings.features", "settings.prefs", "library.changed",
      ]) es.addEventListener(t, handle as EventListener);
      es.addEventListener("resync", () => qc.invalidateQueries());
      es.onmessage = handle;
      es.onerror = () => {
        es?.close();
        if (closed) return;
        reconnecting = true;
        timer = setTimeout(connect, retry);
        retry = Math.min(retry * 2, 30_000);
      };
    };
    connect();
    return () => {
      closed = true;
      es?.close();
      clearTimeout(timer);
      clearTimeout(flush);
    };
  }, [qc, node]);
}
