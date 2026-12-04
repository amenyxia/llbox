import { describe, expect, it, vi } from "vitest";
import { onEvent } from "./events";

describe("events.onEvent", () => {
  it("returns a void cleanup function", () => {
    const fn = vi.fn();
    const off = onEvent(fn);
    const result = off();
    expect(result).toBeUndefined();
  });
});
