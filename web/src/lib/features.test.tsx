import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { FEATURES, useFeature, useFeaturesOn, type FeatureState } from "./features";

afterEach(() => vi.unstubAllGlobals());

const state = (name: FeatureState["name"], enabled: boolean, in_use: boolean): FeatureState => ({
  name,
  title: name,
  description: "",
  enabled,
  in_use,
  effective: enabled || in_use,
  server_on: false,
});

function wrapper(features: FeatureState[]) {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ features }), { status: 200 })));
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

describe("useFeature", () => {
  it("is on when switched on, or when something is in use, off otherwise", async () => {
    const w = wrapper([state("costs", true, false), state("limits", false, true), state("macros", false, false)]);
    const { result } = renderHook(() => ({ costs: useFeature("costs"), limits: useFeature("limits"), macros: useFeature("macros"), workers: useFeature("workers") }), { wrapper: w });
    expect(result.current.costs).toBe(false); // nothing loaded yet: hidden
    await waitFor(() => expect(result.current.costs).toBe(true));
    expect(result.current).toEqual({ costs: true, limits: true, macros: false, workers: false });
  });

  it("useFeaturesOn answers for several names at once", async () => {
    const w = wrapper([state("linking", false, true)]);
    const { result } = renderHook(() => useFeaturesOn(), { wrapper: w });
    await waitFor(() => expect(result.current("linking")).toBe(true));
    expect(result.current("costs")).toBe(false);
  });
});

describe("FEATURES list", () => {
  it("mirrors internal/features/features.go (names, titles, descriptions, order)", () => {
    const go = readFileSync(resolve(__dirname, "../../../internal/features/features.go"), "utf8");
    const consts = new Map([...go.matchAll(/^\t(\w+)\s+= "(\w+)"$/gm)].map((m) => [m[1], m[2]]));
    const body = go.slice(go.indexOf("var All = []Feature{"));
    const rows = [...body.matchAll(/^\t\{(\w+), "((?:[^"\\]|\\.)*)", "((?:[^"\\]|\\.)*)"\},$/gm)].map((m) => ({
      name: consts.get(m[1]),
      title: m[2],
      description: m[3],
    }));
    expect(rows.length).toBeGreaterThan(0);
    expect(FEATURES.map(({ name, title, description }) => ({ name, title, description }))).toEqual(rows);
  });
});
