import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PromptTester } from "./prompt-tester";

vi.mock("./estimate-line", () => ({ ModelCostLine: () => null }));

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("PromptTester streaming", () => {
  it("streams SSE deltas and renders final stats", async () => {
    const enc = new TextEncoder();
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(enc.encode(`event: status\ndata: {"phase":"generating"}\n\n`));
        controller.enqueue(enc.encode(`event: delta\ndata: {"text":"Hello "}\n\n`));
        controller.enqueue(enc.encode(`event: delta\ndata: {"text":"world!"}\n\n`));
        controller.enqueue(
          enc.encode(
            `event: done\ndata: {"model":"qwen3","text":"Hello world!","tokens_in":12,"tokens_out":4,"ttft_ms":120,"duration_ms":350,"gen_per_sec":42.5}\n\n`,
          ),
        );
        controller.close();
      },
    });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(stream, { status: 200, headers: { "Content-Type": "text/event-stream" } })));

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <PromptTester models={["qwen3"]} defaultModel="qwen3" />
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Send" }));

    await waitFor(() => expect(screen.getByText("Hello world!")).toBeTruthy());
    expect(screen.getByText(/42\.5 tok\/s generation/)).toBeTruthy();
    expect(screen.getByText(/12 in · 4 out/)).toBeTruthy();
  });
});
