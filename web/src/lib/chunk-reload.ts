const CHUNK_ERROR_PATTERNS = [
  "Failed to fetch dynamically imported module",
  "error loading dynamically imported module",
  "Importing a module script failed",
  "ChunkLoadError",
  "Unable to preload CSS",
];

const RELOAD_KEY = "llbox.chunk_reload";
const RELOAD_COOLDOWN_MS = 15_000;

/** Returns true if an error looks like a stale/missing dynamic import chunk. */
export function isChunkLoadError(err: unknown): boolean {
  if (!err) return false;
  const text =
    err instanceof Error
      ? `${err.name} ${err.message}`
      : typeof err === "string"
        ? err
        : typeof err === "object" && "message" in err
          ? String((err as { message?: unknown }).message ?? "")
          : String(err);
  return CHUNK_ERROR_PATTERNS.some((p) => text.includes(p));
}

/**
 * Reloads the page at most once per cooldown window after a chunk load failure,
 * so a stale SPA shell picks up newly deployed assets without looping.
 */
export function reloadOnceForChunkError(): boolean {
  const now = Date.now();
  try {
    const prev = Number(sessionStorage.getItem(RELOAD_KEY));
    if (prev && now - prev < RELOAD_COOLDOWN_MS) return false;
    sessionStorage.setItem(RELOAD_KEY, String(now));
  } catch {
    return false;
  }
  window.location.reload();
  return true;
}
