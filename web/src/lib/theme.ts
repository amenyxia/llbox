import { getPref, onPrefsChange, seedPref, setPref, usePref } from "./prefs";

export type Theme = "light" | "dark" | "system";
const KEY = "theme";
/** Before preferences followed the account, the theme was kept here. */
const LEGACY = "llbox.theme";

const valid = (v: unknown): v is Theme => v === "light" || v === "dark" || v === "system";

function read(): Theme {
  const v = getPref<unknown>(KEY, "system");
  return valid(v) ? v : "system";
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

/** Call before first render to avoid a flash of the wrong theme. */
export function initTheme() {
  const old = legacy();
  if (old && getPref<unknown>(KEY, undefined) === undefined) seedPref(KEY, old);
  apply(read());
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
