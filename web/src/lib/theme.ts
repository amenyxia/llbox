import { useEffect, useState } from "react";

export type Theme = "light" | "dark" | "system";
const KEY = "llbox.theme";

function read(): Theme {
  try {
    const v = localStorage.getItem(KEY);
    if (v === "light" || v === "dark" || v === "system") return v;
  } catch {
    /* storage blocked */
  }
  return "system";
}

function apply(t: Theme) {
  const dark = t === "dark" || (t === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.classList.toggle("dark", dark);
}

/** Call before first render to avoid a flash of the wrong theme. */
export function initTheme() {
  apply(read());
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => apply(read()));
}

export function useTheme(): [Theme, (t: Theme) => void] {
  const [t, setT] = useState<Theme>(read);
  useEffect(() => apply(t), [t]);
  return [
    t,
    (v) => {
      try {
        localStorage.setItem(KEY, v);
      } catch {
        /* ignore */
      }
      setT(v);
    },
  ];
}
