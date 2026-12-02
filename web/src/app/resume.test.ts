import { describe, expect, it } from "vitest";
import { resumeTarget } from "./resume";

const env = (over: Partial<Parameters<typeof resumeTarget>[1]> = {}) => ({
  canMesh: true,
  meshLoaded: true,
  linked: [
    { id: "mac", online: true },
    { id: "box", online: false },
  ],
  ...over,
});

describe("resumeTarget", () => {
  it("goes to the saved page, keeping its query", () => {
    expect(resumeTarget("/models?tab=gguf", env())).toBe("/models?tab=gguf");
  });

  it("stays on Home when the saved place is Home", () => {
    expect(resumeTarget("/", env())).toBeNull();
    expect(resumeTarget("/?on=box", env())).toBeNull(); // offline computer dropped, leaving Home
  });

  it("keeps ?on= for an online linked computer", () => {
    expect(resumeTarget("/engines?on=mac", env())).toBe("/engines?on=mac");
  });

  it("drops ?on= for an offline, unknown or unmanageable computer", () => {
    expect(resumeTarget("/engines?on=box", env())).toBe("/engines");
    expect(resumeTarget("/engines?on=ghost&x=1", env())).toBe("/engines?x=1");
    expect(resumeTarget("/engines?on=mac", env({ canMesh: false }))).toBe("/engines");
  });

  it("waits while the list of computers is unknown, only when it matters", () => {
    expect(resumeTarget("/engines?on=mac", env({ meshLoaded: false }))).toBe("wait");
    expect(resumeTarget("/engines", env({ meshLoaded: false }))).toBe("/engines");
    expect(resumeTarget("/engines?on=mac", env({ meshLoaded: false, canMesh: false }))).toBe("/engines");
  });

  it("never resumes into sign-in, setup or the API", () => {
    for (const p of ["/login", "/login?next=/", "/setup", "/setup/x", "/api/v2/keys", "/api", "/mcp"]) {
      expect(resumeTarget(p, env()), p).toBeNull();
    }
  });

  it("does not block pages that merely start with those words", () => {
    expect(resumeTarget("/apis", env())).toBe("/apis");
  });

  it("never leaves the origin", () => {
    for (const p of ["//evil.example/x", "https://evil.example/x", "javascript:alert(1)", "evil", "\\\\evil.example"]) {
      expect(resumeTarget(p, env()), p).toBeNull();
    }
  });
});
