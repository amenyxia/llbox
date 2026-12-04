import { useCallback, useSyncExternalStore } from "react";
import { api } from "./api";

/**
 * Preferences that follow you (DESIGN §16): theme, list choices, the last
 * page. They live in the account's replicated preferences on the server
 * (GET/PATCH /me/prefs); localStorage is only a first-paint cache, so the right
 * theme shows before the server has answered. Server values win once they
 * arrive. Writes are debounced and sent when the page is hidden.
 */

export type LastState = { path: string; updated_at?: number };
export type ServerPrefs = { ui: Record<string, unknown>; last?: LastState | null };

const CACHE_KEY = "llbox.prefs";
const SEND_AFTER_MS = 3000;

type Cache = { ui: Record<string, unknown> };

function readCache(): Cache {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    if (raw) {
      const c = JSON.parse(raw) as Cache;
      if (c && typeof c.ui === "object" && c.ui) return c;
    }
  } catch {
    /* storage blocked or garbled */
  }
  return { ui: {} };
}

function writeCache(c: Cache) {
  try {
    localStorage.setItem(CACHE_KEY, JSON.stringify(c));
  } catch {
    /* ignore */
  }
}

// ---- the store (outside React, so lib/theme.ts can use it too) ---------------

let ui: Record<string, unknown> = readCache().ui;
let last: LastState | null = null;
let loaded = false;
/** Changes made here and not yet saved on the server. */
let pendingUI: Record<string, unknown> = {};
let pendingLast: string | null = null;
let timer: ReturnType<typeof setTimeout> | undefined;
let failures = 0;
let version = 0;
const listeners = new Set<() => void>();

function emit() {
  version++;
  for (const l of listeners) l();
}

const subscribe = (fn: () => void) => {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
};

/** A preference now (the default when unset). */
export function getPref<T>(key: string, def: T): T {
  const v = ui[key];
  return v === undefined ? def : (v as T);
}

/** Changes a preference; it is saved a few seconds later. */
export function setPref(key: string, value: unknown) {
  ui = { ...ui, [key]: value };
  pendingUI[key] = value;
  writeCache({ ui });
  schedule();
  emit();
}

/** Remembers where the person is, so another computer or browser can open there. */
export function setLast(path: string) {
  if (last?.path === path) return;
  last = { path, updated_at: Date.now() };
  pendingLast = path;
  schedule();
  emit();
}

function schedule(delay = SEND_AFTER_MS) {
  clearTimeout(timer);
  timer = setTimeout(() => void flushPrefs(), delay);
}

/** Saves what changed. `keepalive` lets the request outlive a closing page. */
export async function flushPrefs(keepalive = false) {
  clearTimeout(timer);
  if (!loaded) return; // not signed in yet: nothing of ours to save (and no session to save with)
  const sendUI = pendingUI;
  const sendLast = pendingLast;
  if (!Object.keys(sendUI).length && sendLast === null) return;
  pendingUI = {};
  pendingLast = null;
  const body: { ui?: Record<string, unknown>; last?: LastState } = {};
  if (Object.keys(sendUI).length) body.ui = sendUI;
  if (sendLast !== null) body.last = { path: sendLast };
  try {
    await api.patch("/me/prefs", body, keepalive);
    failures = 0;
  } catch {
    // Keep it for the next try, unless something newer was set meanwhile.
    for (const [k, v] of Object.entries(sendUI)) if (!(k in pendingUI)) pendingUI[k] = v;
    if (pendingLast === null) pendingLast = sendLast;
    failures++;
    if (!keepalive && failures <= 4) {
      schedule(SEND_AFTER_MS * Math.pow(2, failures - 1));
    }
  }
}

/** What the server says. Its values win, except for things changed here and not saved yet. */
export function hydratePrefs(server: ServerPrefs) {
  const next: Record<string, unknown> = { ...(server.ui ?? {}) };
  for (const [k, v] of Object.entries(pendingUI)) next[k] = v;
  ui = next;
  if (pendingLast === null) last = server.last ?? null;
  loaded = true;
  writeCache({ ui });
  emit();
  if (Object.keys(pendingUI).length || pendingLast !== null) schedule(); // changed before the answer came
}

/** Sets a preference here only (the first paint cache), without saving it. */
export function seedPref(key: string, value: unknown) {
  ui = { ...ui, [key]: value };
  writeCache({ ui });
  emit();
}

/** Forget everything but the theme, which the sign-in page keeps showing (signing out). */
export function resetPrefs() {
  clearTimeout(timer);
  ui = ui.theme === undefined ? {} : { theme: ui.theme };
  last = null;
  pendingUI = {};
  pendingLast = null;
  failures = 0;
  loaded = false;
  writeCache({ ui });
  emit();
}

/** The page the server says the person was last on. */
export const lastPage = (): LastState | null => last;

if (typeof document !== "undefined") {
  const hide = () => void flushPrefs(true);
  document.addEventListener("visibilitychange", () => document.visibilityState === "hidden" && hide());
  addEventListener("pagehide", hide);
}

/** A preference that follows the person across computers and browsers. */
export function usePref<T>(key: string, def: T): [T, (v: T) => void] {
  useSyncExternalStore(subscribe, () => version);
  const set = useCallback((v: T) => setPref(key, v), [key]);
  return [getPref(key, def), set];
}

/** Subscribe to any change (theme listens for it). */
export const onPrefsChange = subscribe;
