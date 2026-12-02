import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "vitest";
import { setTarget } from "./api";
import { queryKeyHashFn } from "./query-key";

afterEach(() => setTarget(""));

describe("queryKeyHashFn", () => {
  it("gives the same key a different hash on each computer", () => {
    const key = ["engines"];
    const here = queryKeyHashFn(key);
    setTarget("mac");
    const mac = queryKeyHashFn(key);
    setTarget("box");
    const box = queryKeyHashFn(key);
    expect(new Set([here, mac, box]).size).toBe(3);
  });

  it("is stable for the same computer", () => {
    setTarget("mac");
    expect(queryKeyHashFn(["a", { b: 1 }])).toBe(queryKeyHashFn(["a", { b: 1 }]));
  });

  it("shares sign-in state and the list of computers across targets", () => {
    for (const key of [["auth", "me"], ["auth", "prefs"], ["mesh"]]) {
      setTarget("");
      const a = queryKeyHashFn(key);
      setTarget("mac");
      expect(queryKeyHashFn(key)).toBe(a);
    }
  });

  it("keeps cached data apart in a real QueryClient", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { queryKeyHashFn } } });
    qc.setQueryData(["models"], "here");
    setTarget("mac");
    expect(qc.getQueryData(["models"])).toBeUndefined();
    qc.setQueryData(["models"], "mac");
    setTarget("");
    expect(qc.getQueryData(["models"])).toBe("here");
  });
});
