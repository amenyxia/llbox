import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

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
  document.documentElement.classList.remove("dark");
  patch.mockClear();
});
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
