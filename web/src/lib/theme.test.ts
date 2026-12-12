import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";

const patch = vi.fn().mockResolvedValue({});
vi.mock("./api", () => ({ api: { patch: (...a: unknown[]) => patch(...a) } }));

function stubMedia(dark: boolean) {
  const listeners: (() => void)[] = [];
  vi.stubGlobal(
    "matchMedia",
    vi.fn(() => ({ matches: dark, addEventListener: (_: string, fn: () => void) => listeners.push(fn) })),
  );
  return listeners;
}

// Fresh modules each time: theme and prefs keep their state at module level.
async function load() {
  vi.resetModules();
  const prefs = await import("./prefs");
  const theme = await import("./theme");
  return { prefs, theme };
}
const isDark = () => document.documentElement.classList.contains("dark");

beforeEach(() => {
  localStorage.clear();
  document.documentElement.classList.remove("dark");
  delete document.documentElement.dataset.accent;
  patch.mockClear();
});
afterEach(() => vi.restoreAllMocks());
afterEach(() => vi.unstubAllGlobals());

describe("initTheme (first paint)", () => {
  it("uses the cached theme before the server answers", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.prefs", JSON.stringify({ ui: { theme: "dark" } }));
    const { theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(true);
  });

  it("follows the system when nothing is cached", async () => {
    stubMedia(true);
    const { theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(true);
  });

  it("an explicit light beats a dark system", async () => {
    stubMedia(true);
    localStorage.setItem("llbox.prefs", JSON.stringify({ ui: { theme: "light" } }));
    const { theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(false);
  });

  it("ignores a garbled cached value", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.prefs", JSON.stringify({ ui: { theme: "purple" } }));
    const { theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(false);
  });

  it("reacts when the server's value arrives", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.prefs", JSON.stringify({ ui: { theme: "light" } }));
    const { prefs, theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(false);
    prefs.hydratePrefs({ ui: { theme: "dark" } });
    expect(isDark()).toBe(true);
  });

  it("reacts to the system changing while on 'system'", async () => {
    const ls = stubMedia(false);
    const { theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(false);
    stubMedia(true);
    ls.forEach((f) => f());
    expect(isDark()).toBe(true);
  });
});

describe("legacy theme migration", () => {
  it("seeds the first paint from the old key", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.theme", "dark");
    const { theme } = await load();
    theme.initTheme();
    expect(isDark()).toBe(true);
  });

  it("moves to the account once when the account has none, then removes the old key", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.theme", "dark");
    const { prefs, theme } = await load();
    theme.initTheme();
    prefs.hydratePrefs({ ui: {} });
    theme.adoptLegacyTheme(false);
    expect(prefs.getPref("theme", "")).toBe("dark");
    expect(localStorage.getItem("llbox.theme")).toBeNull();
    theme.adoptLegacyTheme(false); // second time: nothing left to move
    expect(patch).not.toHaveBeenCalled(); // (saved later, debounced)
  });

  it("the server's theme wins and the old key is just dropped", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.theme", "dark");
    const { prefs, theme } = await load();
    prefs.hydratePrefs({ ui: { theme: "light" } });
    theme.adoptLegacyTheme(true);
    expect(prefs.getPref("theme", "")).toBe("light");
    expect(localStorage.getItem("llbox.theme")).toBeNull();
  });

  it("does nothing without an old value, and survives throwing storage", async () => {
    stubMedia(false);
    const { theme } = await load();
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    expect(() => theme.adoptLegacyTheme(false)).not.toThrow();
    expect(() => theme.initTheme()).not.toThrow();
  });
});

describe("accent color", () => {
  it("defaults to copper when nothing is cached and sets data-accent", async () => {
    stubMedia(false);
    const { theme } = await load();
    theme.initTheme();
    expect(document.documentElement.dataset.accent).toBe("copper");
  });

  it("restores a saved accent from llbox.accent on initTheme", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.accent", "emerald");
    const { theme } = await load();
    theme.initTheme();
    expect(document.documentElement.dataset.accent).toBe("emerald");
  });

  it("falls back to copper for an invalid cached accent", async () => {
    stubMedia(false);
    localStorage.setItem("llbox.accent", "neon-pink");
    const { theme } = await load();
    theme.initTheme();
    expect(document.documentElement.dataset.accent).toBe("copper");
  });

  it("persists accent changes and updates useAccent subscribers", async () => {
    stubMedia(false);
    const { theme } = await load();
    theme.initTheme();
    const { result } = renderHook(() => theme.useAccent());
    expect(result.current[0]).toBe("copper");

    act(() => {
      result.current[1]("cobalt");
    });

    expect(result.current[0]).toBe("cobalt");
    expect(localStorage.getItem("llbox.accent")).toBe("cobalt");
    expect(document.documentElement.dataset.accent).toBe("cobalt");
  });

  it("exposes ACCENTS metadata with label and hex swatch for all six accents", async () => {
    const { theme } = await load();
    expect(theme.ACCENTS.map((a) => a.id)).toEqual(["copper", "cobalt", "emerald", "violet", "rose", "slate"]);
    for (const a of theme.ACCENTS) {
      expect(a.label.length).toBeGreaterThan(0);
      expect(a.swatch).toMatch(/^#[0-9a-fA-F]{6}$/);
    }
  });

  it("survives throwing localStorage on setAccent", async () => {
    stubMedia(false);
    const { theme } = await load();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    expect(() => theme.setAccent("violet")).not.toThrow();
    expect(document.documentElement.dataset.accent).toBe("violet");
  });
});
