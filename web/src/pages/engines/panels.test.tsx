import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Instance } from "@/lib/types";

vi.mock("@/lib/auth", () => ({ useCan: () => true }));
vi.mock("@/components/chart", () => ({ LineChart: () => null }));

import { PanelView, type PanelDef } from "./panels";

const panel: PanelDef = {
  id: "vram",
  widget: "value",
  title: "VRAM",
  size: "normal",
  config: { render: "stat" },
};

function setup(instances: Instance[], valueBody: unknown) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("/instances")) return new Response(JSON.stringify({ instances }), { status: 200 });
      if (url.endsWith("/value")) return new Response(JSON.stringify(valueBody), { status: 200 });
      return new Response("{}", { status: 200 });
    }),
  );
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <PanelView install="vllm" panel={panel} />
    </QueryClientProvider>,
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("ValueWidget", () => {
  it("shows a calm muted state when the engine is stopped", async () => {
    setup([], { error: "request refused: this action talks to the running engine; start it first" });
    await waitFor(() => expect(screen.getByText("Start engine to read live stats")).toBeTruthy());
    expect(screen.getByText("—")).toBeTruthy();
    expect(screen.queryByText(/Couldn't read this value/)).toBeNull();
  });

  it("shows the error when the engine is running and reading fails", async () => {
    const running: Instance = {
      id: "vllm/main",
      install_id: "vllm",
      kind: "service",
      port: 8000,
      pid: 123,
      state: "ready",
      started: "2026-12-01T00:00:00Z",
    };
    setup([running], { error: "unexpected 500 from metrics endpoint" });
    await waitFor(() => expect(screen.getByText(/Couldn't read this value: unexpected 500 from metrics endpoint/)).toBeTruthy());
  });
});
