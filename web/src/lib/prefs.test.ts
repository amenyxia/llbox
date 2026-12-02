import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const patch = vi.fn();
vi.mock("./api", () => ({ api: { patch: (...a: unknown[]) => patch(...a) } }));

import { flushPrefs, getPref, hydratePrefs, lastPage, resetPrefs, seedPref, setLast, setPref } from "./prefs";

beforeEach(() => {
  vi.useFakeTimers();
  patch.mockReset();
  patch.mockResolvedValue({});
  resetPrefs();
  localStorage.clear();
});
afterEach(() => {
  resetPrefs();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("getPref / setPref", () => {
  it("returns the default when unset and the value once set", () => {
    expect(getPref("list.view", "grid")).toBe("grid");
    setPref("list.view", "table");
    expect(getPref("list.view", "grid")).toBe("table");
  });

  it("writes the first-paint cache straight away", () => {
    setPref("a", 1);
    expect(JSON.parse(localStorage.getItem("llbox.prefs")!)).toEqual({ ui: { a: 1 } });
  });
});

describe("saving", () => {
  it("waits, then sends all changes in one request (debounce)", async () => {
    hydratePrefs({ ui: {} });
    setPref("a", 1);
    await vi.advanceTimersByTimeAsync(2000);
    setPref("b", 2); // restarts the wait
    await vi.advanceTimersByTimeAsync(2000);
    expect(patch).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1500);
    expect(patch).toHaveBeenCalledTimes(1);
    expect(patch).toHaveBeenCalledWith("/me/prefs", { ui: { a: 1, b: 2 } }, false);
  });

  it("sends nothing before the server has answered (not signed in)", async () => {
    setPref("a", 1);
    await vi.advanceTimersByTimeAsync(5000);
    expect(patch).not.toHaveBeenCalled();
  });

  it("sends the last page along with preferences", async () => {
    hydratePrefs({ ui: {} });
    setLast("/models?on=mac");
    setLast("/models?on=mac"); // same page again changes nothing
    await vi.advanceTimersByTimeAsync(3000);
    expect(patch).toHaveBeenCalledTimes(1);
    expect(patch).toHaveBeenCalledWith("/me/prefs", { last: { path: "/models?on=mac" } }, false);
    expect(lastPage()?.path).toBe("/models?on=mac");
  });

  it("flushes when the page is hidden, with keepalive", async () => {
    hydratePrefs({ ui: {} });
    setPref("a", 1);
    Object.defineProperty(document, "visibilityState", { value: "hidden", configurable: true });
    document.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(0);
    expect(patch).toHaveBeenCalledWith("/me/prefs", { ui: { a: 1 } }, true);
    Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
  });

  it("flushes on pagehide", async () => {
    hydratePrefs({ ui: {} });
    setPref("a", 1);
    dispatchEvent(new Event("pagehide"));
    await vi.advanceTimersByTimeAsync(0);
    expect(patch).toHaveBeenCalledWith("/me/prefs", { ui: { a: 1 } }, true);
  });

  it("keeps a failed save for the next try, without overwriting newer values", async () => {
    hydratePrefs({ ui: {} });
    patch.mockRejectedValueOnce(new Error("offline"));
    setPref("a", 1);
    setPref("b", 2);
    const p = flushPrefs();
    setPref("a", 99); // changed while the request was in flight
    await p;
    patch.mockResolvedValue({});
    await vi.advanceTimersByTimeAsync(3000);
    expect(patch).toHaveBeenLastCalledWith("/me/prefs", { ui: { a: 99, b: 2 } }, false);
  });
});

describe("hydratePrefs", () => {
  it("server values win over the cache", () => {
    seedPref("theme", "dark");
    hydratePrefs({ ui: { theme: "light", x: 1 } });
    expect(getPref("theme", "system")).toBe("light");
    expect(getPref("x", 0)).toBe(1);
  });

  it("keeps changes made here that are not saved yet", () => {
    setPref("theme", "dark");
    hydratePrefs({ ui: { theme: "light", y: 2 } });
    expect(getPref("theme", "")).toBe("dark");
    expect(getPref("y", 0)).toBe(2);
  });

  it("takes the server's last page unless one was set here", () => {
    hydratePrefs({ ui: {}, last: { path: "/a" } });
    expect(lastPage()?.path).toBe("/a");
    setLast("/b");
    hydratePrefs({ ui: {}, last: { path: "/a" } });
    expect(lastPage()?.path).toBe("/b");
  });
});

describe("storage failures", () => {
  it("setPref still works when localStorage throws", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota");
    });
    expect(() => setPref("a", 1)).not.toThrow();
    expect(getPref("a", 0)).toBe(1);
  });

  it("starts empty when the cache is unreadable or garbled", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    vi.resetModules();
    const m = await import("./prefs");
    expect(m.getPref("a", "d")).toBe("d");
    vi.restoreAllMocks();
    localStorage.setItem("llbox.prefs", "{not json");
    vi.resetModules();
    expect((await import("./prefs")).getPref("a", "d")).toBe("d");
  });

  it("reads the first-paint cache at load", async () => {
    localStorage.setItem("llbox.prefs", JSON.stringify({ ui: { theme: "dark" } }));
    vi.resetModules();
    expect((await import("./prefs")).getPref("theme", "system")).toBe("dark");
  });
});

describe("resetPrefs", () => {
  it("forgets everything but the theme", () => {
    setPref("theme", "dark");
    setPref("other", 1);
    setLast("/x");
    resetPrefs();
    expect(getPref("theme", "system")).toBe("dark");
    expect(getPref("other", 0)).toBe(0);
    expect(lastPage()).toBeNull();
  });
});
