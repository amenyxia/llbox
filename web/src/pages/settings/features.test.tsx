import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { FeatureState } from "@/lib/features";

const me = vi.hoisted(() => ({ kind: "account" as "account" | "key" }));
vi.mock("@/lib/auth", () => ({ useMe: () => ({ me: { kind: me.kind } }) }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ children }: { children: ReactNode }) => <a href="/network">{children}</a> }));

import { FeaturesPanel } from "./features";

const f = (name: FeatureState["name"], title: string, enabled: boolean, in_use = false, reason?: string): FeatureState => ({
  name,
  title,
  description: `${title} description`,
  enabled,
  in_use,
  reason,
  effective: enabled || in_use,
  server_on: false,
});

function setup(features: FeatureState[]) {
  const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
    init?.method === "PUT" ? new Response("{}", { status: 200 }) : new Response(JSON.stringify({ features }), { status: 200 }),
  );
  vi.stubGlobal("fetch", fetchMock);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <FeaturesPanel />
    </QueryClientProvider>,
  );
  return fetchMock;
}

afterEach(() => {
  vi.unstubAllGlobals();
  me.kind = "account";
});

describe("FeaturesPanel", () => {
  const features = [
    f("raw_flags", "Presets, layers & raw engine settings", false),
    f("customize", "Actions & panel editing", true),
    f("costs", "Costs & pricing", false),
    f("limits", "Limits & spend caps", false, true, "2 keys have limits"),
    f("linking", "Linking computers", true),
  ];

  it("separates personal and server-wide features with a mobile scope selector", async () => {
    setup(features);
    await screen.findByRole("switch", { name: "Costs & pricing" });
    const personalSection = screen.getByRole("region", { name: "Your view" });
    const serverSection = screen.getByRole("region", { name: "Server-wide" });

    // Default mobile scope is personal: server section is hidden on narrow viewports (lg:block keeps it visible on desktop)
    expect(personalSection.className).not.toContain("hidden");
    expect(serverSection.className).toContain("hidden");
    expect(serverSection.className).toContain("lg:block");

    // Switching the mobile scope selector swaps visibility
    fireEvent.click(screen.getByRole("button", { name: /Server-wide/ }));
    expect(serverSection.className).not.toContain("hidden");
    expect(personalSection.className).toContain("hidden");
  });

  it("shows each switch; an in-use feature is on, disabled and explained", async () => {
    setup(features);
    const costs = await screen.findByRole("switch", { name: "Costs & pricing" });
    const limits = screen.getByRole("switch", { name: "Limits & spend caps" });
    expect(costs.getAttribute("aria-checked")).toBe("false");
    expect(costs.hasAttribute("disabled")).toBe(false);
    expect(limits.getAttribute("aria-checked")).toBe("true");
    expect(limits.hasAttribute("disabled")).toBe(true);
    expect(screen.getByText(/In use by: 2 keys have limits/)).toBeTruthy();
    expect(screen.getByText("in use")).toBeTruthy();
    expect(screen.getByText("Open Network to link a computer")).toBeTruthy(); // linking is on
  });

  it("turning a switch on saves only that feature", async () => {
    const fetchMock = setup(features);
    fireEvent.click(await screen.findByRole("switch", { name: "Costs & pricing" }));
    await waitFor(() => expect(fetchMock.mock.calls.some(([, i]) => i?.method === "PUT")).toBe(true));
    const put = fetchMock.mock.calls.find(([, i]) => i?.method === "PUT")!;
    expect(put[0]).toBe("/api/v2/settings/features");
    expect(JSON.parse(put[1]!.body as string)).toEqual({ features: { costs: true } });
  });

  it("clicking an in-use switch does nothing", async () => {
    const fetchMock = setup(features);
    fireEvent.click(await screen.findByRole("switch", { name: "Limits & spend caps" }));
    await new Promise((r) => setTimeout(r, 20));
    expect(fetchMock.mock.calls.some(([, i]) => i?.method === "PUT")).toBe(false);
  });

  it("is read-only when signed in with a key, with an explanation", async () => {
    me.kind = "key";
    setup(features);
    const costs = await screen.findByRole("switch", { name: "Costs & pricing" });
    expect(costs.hasAttribute("disabled")).toBe(true);
    expect(screen.getByText(/sign in with your own account/)).toBeTruthy();
  });
});
