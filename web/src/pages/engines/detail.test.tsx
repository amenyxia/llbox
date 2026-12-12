import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Install } from "@/lib/types";
import type { InstallLock } from "./shared";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/engines">{children}</a>,
  useNavigate: () => vi.fn(),
}));
vi.mock("@/lib/auth", () => ({ useCan: () => true }));
vi.mock("@/lib/features", () => ({ useFeature: () => false }));
vi.mock("@/components/chart", () => ({ LineChart: () => null }));

import { EngineDetailPage } from "./detail";

function setup(install: Install & { lock?: InstallLock }) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url === "/api/v2/installs/vllm") return new Response(JSON.stringify(install), { status: 200 });
      if (url === "/api/v2/instances") return new Response(JSON.stringify({ instances: [] }), { status: 200 });
      if (url.endsWith("/panels")) return new Response(JSON.stringify({ panels: [] }), { status: 200 });
      if (url === "/api/v2/routes") return new Response(JSON.stringify({ models: [], mounts: [] }), { status: 200 });
      if (url === "/api/v2/system/info") {
        return new Response(
          JSON.stringify({
            node: "test",
            version: "1",
            started: "2026-12-01T00:00:00Z",
            uptime_seconds: 10,
            os: "linux",
            arch: "amd64",
            listen: { llbox: ":8080", gateway: ":8081" },
          }),
          { status: 200 },
        );
      }
      return new Response("{}", { status: 200 });
    }),
  );
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <EngineDetailPage id="vllm" />
    </QueryClientProvider>,
  );
}

function openInstallTab(tab: HTMLElement) {
  fireEvent.mouseDown(tab, { button: 0 });
  fireEvent.click(tab);
}

afterEach(() => {
  vi.unstubAllGlobals();
});

const baseInstall: Install = {
  id: "vllm",
  recipe_id: "vllm",
  recipe_version: "1.0.0",
  recipe_source: "builtin",
  name: "vLLM",
  kind: "service",
  inputs: {},
  status: "ready",
  dir: "/opt/vllm",
  created_at: "2026-12-10T15:00:00Z",
  updated_at: "2026-12-11T15:00:00Z",
};

describe("EngineDetailPage Install tab", () => {
  it("falls back to created_at when lock.at is Go's zero time", async () => {
    setup({ ...baseInstall, lock: { at: "0001-01-01T00:00:00Z" } });
    openInstallTab(await screen.findByRole("tab", { name: "Install" }));
    await waitFor(() => expect(screen.getByText("Installed")).toBeTruthy());
    const installedDt = screen.getByText("Installed");
    const installedDd = installedDt.nextElementSibling!;
    expect(installedDd.textContent).toBe(new Date(baseInstall.created_at).toLocaleString());
    expect(installedDd.textContent).not.toContain("12/31/1");
  });

  it("omits the Installed row if neither lock.at nor created_at is valid", async () => {
    setup({ ...baseInstall, created_at: "0001-01-01T00:00:00Z", lock: { at: "0001-01-01T00:00:00Z" } });
    openInstallTab(await screen.findByRole("tab", { name: "Install" }));
    await waitFor(() => expect(screen.getByText("Last changed")).toBeTruthy());
    expect(screen.queryByText("Installed")).toBeNull();
  });
});
