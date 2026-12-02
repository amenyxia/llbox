import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ModelPreview } from "./key-preview";

type Grants = { models: string[]; protocols: string[]; choose_computer: boolean };

/** Answers POST /keys/preview-models with `answer(grants)`. */
function mockPreview(answer: (g: Grants) => Response) {
  const calls: Grants[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) => {
      const g = (JSON.parse(String(init?.body)) as { grants: Grants }).grants;
      calls.push(g);
      return answer(g);
    }),
  );
  return calls;
}
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

function view(models: string[], choose = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const ui = (m: string[]) => (
    <QueryClientProvider client={qc}>
      <ModelPreview models={m} protocols={[]} choose={choose} />
    </QueryClientProvider>
  );
  const r = render(ui(models));
  return { rerender: (m: string[]) => r.rerender(ui(m)) };
}

afterEach(() => vi.unstubAllGlobals());

describe("ModelPreview (\"This key can use\")", () => {
  it("lists the models the patterns match", async () => {
    mockPreview(() => json({ models: ["qwen3:8b", "qwen3:14b", "d:qwen3:8b"] }));
    view(["qwen*"]);
    expect(await screen.findByText("qwen3:8b")).toBeTruthy();
    expect(screen.getByText("qwen3:14b")).toBeTruthy();
    expect(screen.getByText("d:qwen3:8b")).toBeTruthy();
    expect(screen.getByText("This key can use")).toBeTruthy();
  });

  it("says so, in plain words, when nothing matches", async () => {
    mockPreview(() => json({ models: [] }));
    view(["nothing*"]);
    expect(await screen.findByText(/No models right now/)).toBeTruthy();
  });

  it("shows the server's message when the preview can't be made", async () => {
    mockPreview(() => json({ error: { code: "invalid", message: "That pattern isn't valid: missing )" } }, 400));
    view(["re:("]);
    expect(await screen.findByText(/That pattern isn't valid/)).toBeTruthy();
  });

  it("caps a long list and says how many more there are", async () => {
    mockPreview(() => json({ models: Array.from({ length: 45 }, (_, i) => `m${i}`) }));
    view(["*"]);
    expect(await screen.findByText("and 5 more")).toBeTruthy();
    expect(screen.queryByText("m44")).toBeNull();
  });

  it("asks again, once, after the patterns stop changing", async () => {
    const calls = mockPreview((g) => json({ models: g.models.includes("llama*") ? ["llama3:8b"] : ["qwen3:8b"] }));
    const { rerender } = view(["qwen*"]);
    expect(await screen.findByText("qwen3:8b")).toBeTruthy();
    expect(calls).toHaveLength(1);
    expect(calls[0]).toMatchObject({ models: ["qwen*"], choose_computer: false });

    // Typing quickly changes the patterns several times; only the last one is asked.
    rerender(["l"]);
    rerender(["ll"]);
    rerender(["llama*"]);
    await waitFor(() => expect(screen.getByText("llama3:8b")).toBeTruthy());
    expect(screen.queryByText("qwen3:8b")).toBeNull();
    expect(calls.map((c) => c.models)).toEqual([["qwen*"], ["llama*"]]);
  });

  it("keeps showing the last answer while the next one loads", async () => {
    let release: (r: Response) => void = () => {};
    let n = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => (n++ === 0 ? json({ models: ["qwen3:8b"] }) : new Promise<Response>((r) => (release = r)))),
    );
    const { rerender } = view(["qwen*"]);
    expect(await screen.findByText("qwen3:8b")).toBeTruthy();
    rerender(["llama*"]);
    await waitFor(() => expect(n).toBe(2));
    expect(screen.getByText("qwen3:8b")).toBeTruthy(); // not blanked meanwhile
    release(json({ models: ["llama3:8b"] }));
    expect(await screen.findByText("llama3:8b")).toBeTruthy();
  });
});
