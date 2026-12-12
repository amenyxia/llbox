import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TooltipProvider } from "@/components/ui/tooltip";
import type { Model, ParamCatalog } from "@/lib/types";

vi.mock("@/lib/auth", () => ({ useCan: () => true }));
vi.mock("@/lib/features", () => ({ useFeature: () => true }));
vi.mock("@/lib/prefs", () => ({ usePref: (_k: string, def: string) => [def, vi.fn()] }));

import { ParamsEditor } from "./params-editor";

const model: Model = {
  id: "qwen3",
  install_id: "llama",
  name: "Qwen 3",
  family: "qwen",
  files: [],
  params: { "ctx-size": "8192", "custom-flag": "42" },
  tags: [],
  notes: "",
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const catalog: ParamCatalog = {
  engine: "llama",
  params: [
    { key: "ctx-size", aliases: ["c"], label: "Context size", type: "int", basic: true, group: "Context" },
  ],
};

function setup() {
  let resolveCatalog!: (r: Response) => void;
  const fetchMock = vi.fn((url: string) => {
    if (url.endsWith("/params")) {
      return new Promise<Response>((res) => {
        resolveCatalog = res;
      });
    }
    if (url.endsWith("/effective")) {
      return Promise.resolve(new Response(JSON.stringify({ params: [] }), { status: 200 }));
    }
    if (url.endsWith("/profiles")) {
      return Promise.resolve(new Response(JSON.stringify({ profiles: [] }), { status: 200 }));
    }
    if (url.endsWith("/profile")) {
      return Promise.resolve(new Response(JSON.stringify({ profile: "" }), { status: 200 }));
    }
    return Promise.resolve(new Response("{}", { status: 200 }));
  });
  vi.stubGlobal("fetch", fetchMock);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <ParamsEditor model={model} />
      </TooltipProvider>
    </QueryClientProvider>,
  );
  return { qc, view, resolveCatalog: () => resolveCatalog(new Response(JSON.stringify(catalog), { status: 200 })) };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("ParamsEditor", () => {
  it("filters known params out of Other settings once the catalog finishes loading", async () => {
    const { resolveCatalog } = setup();
    await waitFor(() => expect(screen.queryByText("Other settings")).toBeNull());

    resolveCatalog();
    const textarea = (await screen.findByLabelText("Other settings")) as HTMLTextAreaElement;
    await waitFor(() => expect(textarea.value).toBe("custom-flag=42"));
    expect(textarea.value).not.toContain("ctx-size=8192");
  });

  it("keeps user edits to Other settings if the catalog updates afterwards", async () => {
    const { qc, resolveCatalog } = setup();
    resolveCatalog();
    const textarea = (await screen.findByLabelText("Other settings")) as HTMLTextAreaElement;
    await waitFor(() => expect(textarea.value).toBe("custom-flag=42"));

    fireEvent.change(textarea, { target: { value: "custom-flag=99\nextra=yes" } });
    expect(textarea.value).toBe("custom-flag=99\nextra=yes");

    qc.setQueryData(["models", "catalog", "llama"], { ...catalog, params: [...catalog.params] });
    await new Promise((r) => setTimeout(r, 20));
    expect((screen.getByLabelText("Other settings") as HTMLTextAreaElement).value).toBe("custom-flag=99\nextra=yes");
  });
});
