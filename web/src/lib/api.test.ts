import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, apiUrl, errorMessage, setTarget } from "./api";

afterEach(() => setTarget(""));

describe("apiUrl", () => {
  it("stays on this computer when none is selected", () => {
    expect(apiUrl("/engines")).toBe("/api/v2/engines");
  });

  it("sends node-local paths through /nodes/{id}", () => {
    setTarget("mac");
    expect(apiUrl("/engines")).toBe("/api/v2/nodes/mac/engines");
    expect(apiUrl("/models/abc/settings")).toBe("/api/v2/nodes/mac/models/abc/settings");
    expect(apiUrl("/library/ini")).toBe("/api/v2/nodes/mac/library/ini");
    expect(apiUrl("/library/ini?all=1")).toBe("/api/v2/nodes/mac/library/ini?all=1");
    expect(apiUrl("/library/ini/daily")).toBe("/api/v2/nodes/mac/library/ini/daily");
    expect(apiUrl("/library/ini/active")).toBe("/api/v2/nodes/mac/library/ini/active");
    expect(apiUrl("/library/ini/deactivate")).toBe("/api/v2/nodes/mac/library/ini/deactivate");
    expect(apiUrl("/library/ini/daily/activate")).toBe("/api/v2/nodes/mac/library/ini/daily/activate");
  });

  it("keeps local-only paths local, including their sub-paths and queries", () => {
    setTarget("mac");
    for (const p of ["/auth/me", "/nodes", "/mesh", "/keys/k1", "/usage?days=7", "/library/recipes", "/library/recipes/foo", "/settings/features", "/me/prefs", "/costs/estimates", "/gateway/pricing"]) {
      expect(apiUrl(p)).toBe(`/api/v2${p}`);
    }
  });

  it("does not treat a longer name as local-only", () => {
    setTarget("mac");
    expect(apiUrl("/keysmith")).toBe("/api/v2/nodes/mac/keysmith");
    expect(apiUrl("/settings/other")).toBe("/api/v2/nodes/mac/settings/other");
  });

  it("never prefixes twice", () => {
    setTarget("mac");
    expect(apiUrl("/nodes/other/engines")).toBe("/api/v2/nodes/other/engines");
    expect(apiUrl("/nodes")).toBe("/api/v2/nodes");
  });

  it("an explicit node argument overrides the selection, and encodes the id", () => {
    setTarget("mac");
    expect(apiUrl("/engines", "")).toBe("/api/v2/engines");
    expect(apiUrl("/engines", "a/b:c")).toBe("/api/v2/nodes/a%2Fb%3Ac/engines");
  });
});

describe("request", () => {
  function mockFetch(res: Response) {
    const f = vi.fn().mockImplementation(async () => res.clone());
    vi.stubGlobal("fetch", f);
    return f;
  }

  it("preserves existing query strings and adds the given ones", async () => {
    setTarget("mac");
    const f = mockFetch(new Response("{}", { status: 200 }));
    await api.get("/files?dir=a", { q: "x y", empty: "", none: undefined, n: 0 });
    expect(f.mock.calls[0][0]).toBe("/api/v2/nodes/mac/files?dir=a&q=x+y&n=0");
  });

  it("sends the CSRF token on writes only", async () => {
    const { setCsrf } = await import("./api");
    setCsrf("tok");
    const f = mockFetch(new Response("{}", { status: 200 }));
    await api.get("/engines");
    await api.post("/engines", { a: 1 });
    expect(f.mock.calls[0][1].headers["X-CSRF-Token"]).toBeUndefined();
    expect(f.mock.calls[1][1].headers["X-CSRF-Token"]).toBe("tok");
    setCsrf(undefined);
  });

  it("turns an error body into an ApiError", async () => {
    mockFetch(new Response(JSON.stringify({ error: { code: "nope", message: "No way" } }), { status: 409 }));
    const e = await api.get("/engines").catch((x) => x);
    expect(e).toBeInstanceOf(ApiError);
    expect(e).toMatchObject({ status: 409, code: "nope", message: "No way" });
  });
});

describe("errorMessage", () => {
  it("explains a missing capability in plain words", () => {
    const m = errorMessage(new ApiError(403, "forbidden", "missing capability keys.admin"));
    expect(m).toContain('"keys.admin"');
    expect(m).toContain("Ask an admin");
  });
  it("handles plain errors and other values", () => {
    expect(errorMessage(new Error("boom"))).toBe("boom");
    expect(errorMessage("text")).toBe("text");
  });
});
