import { useSyncExternalStore } from "react";
import { getPref, onPrefsChange, seedPref, setPref, usePref } from "./prefs";

export type Theme = "light" | "dark" | "system";
export type Accent = "copper" | "cobalt" | "emerald" | "violet" | "rose" | "slate";

export const ACCENTS: { id: Accent; label: string; swatch: string }[] = [
  { id: "copper", label: "Copper", swatch: "#b85627" },
  { id: "cobalt", label: "Cobalt", swatch: "#2563eb" },
  { id: "emerald", label: "Emerald", swatch: "#059669" },
  { id: "violet", label: "Violet", swatch: "#7c3aed" },
  { id: "rose", label: "Rose", swatch: "#e11d48" },
  { id: "slate", label: "Slate", swatch: "#475569" },
];

const KEY = "theme";
/** Before preferences followed the account, the theme was kept here. */
const LEGACY = "llbox.theme";
const ACCENT_KEY = "llbox.accent";
const DEFAULT_ACCENT: Accent = "copper";

const valid = (v: unknown): v is Theme => v === "light" || v === "dark" || v === "system";
const validAccent = (v: unknown): v is Accent => ACCENTS.some((a) => a.id === v);

function read(): Theme {
  const v = getPref<unknown>(KEY, "system");
  return valid(v) ? v : "system";
}

function readAccent(): Accent {
  try {
    const v = localStorage.getItem(ACCENT_KEY);
    return validAccent(v) ? v : DEFAULT_ACCENT;
  } catch {
    return DEFAULT_ACCENT;
  }
}

function legacy(): Theme | null {
  try {
    const v = localStorage.getItem(LEGACY);
    return valid(v) ? v : null;
  } catch {
    return null;
  }
}

function apply(t: Theme) {
  const dark = t === "dark" || (t === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.classList.toggle("dark", dark);
}

function applyAccent(a: Accent) {
  if (typeof document !== "undefined") {
    document.documentElement.dataset.accent = a;
  }
}

let currentAccent: Accent = readAccent();
const accentListeners = new Set<() => void>();

export function setAccent(a: Accent) {
  const next: Accent = validAccent(a) ? a : DEFAULT_ACCENT;
  currentAccent = next;
  try {
    localStorage.setItem(ACCENT_KEY, next);
  } catch {
    /* ignore */
  }
  applyAccent(next);
  for (const l of accentListeners) l();
}

export function useAccent(): [Accent, (a: Accent) => void] {
  const accent = useSyncExternalStore(
    (cb) => {
      accentListeners.add(cb);
      return () => accentListeners.delete(cb);
    },
    () => currentAccent,
  );
  return [accent, setAccent];
}

/** Call before first render to avoid a flash of the wrong theme. */
export function initTheme() {
  const old = legacy();
  if (old && getPref<unknown>(KEY, undefined) === undefined) seedPref(KEY, old);
  apply(read());
  currentAccent = readAccent();
  applyAccent(currentAccent);
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => apply(read()));
  onPrefsChange(() => apply(read())); // the server's value arrived, or it was changed
}

/**
 * The server has answered. A theme chosen in this browser before preferences
 * followed the account moves to the account once, if the account has none yet.
 */
export function adoptLegacyTheme(serverHasTheme: boolean) {
  const old = legacy();
  if (!old) return;
  if (!serverHasTheme) setPref(KEY, old);
  try {
    localStorage.removeItem(LEGACY);
  } catch {
    /* ignore */
  }
}

export function useTheme(): [Theme, (t: Theme) => void] {
  const [t, set] = usePref<unknown>(KEY, "system");
  return [valid(t) ? t : "system", set];
}
