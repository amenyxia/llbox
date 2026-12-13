import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PromptTester } from "./prompt-tester";

vi.mock("./estimate-line", () => ({ ModelCostLine: () => null }));
vi.mock("@/components/ui/select", () => ({
  Select: ({
    value,
    onChange,
    options,
    "aria-label": ariaLabel,
  }: {
    value: string | undefined;
    onChange: (v: string) => void;
    options: { value: string; label: string }[];
    "aria-label"?: string;
  }) => (
    <select aria-label={ariaLabel} value={value ?? ""} onChange={(e) => onChange(e.target.value)}>
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  ),
}));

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

  it("preserves manual model selection when defaultModel is unchanged and updates when defaultModel changes", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <PromptTester models={["qwen3", "llama3"]} defaultModel="qwen3" />
      </QueryClientProvider>,
    );

    const select = screen.getByLabelText("Model") as HTMLSelectElement;
    expect(select.value).toBe("qwen3");

    fireEvent.change(select, { target: { value: "llama3" } });
    expect(select.value).toBe("llama3");

    // Re-rendering with a new models array reference (same defaultModel) keeps the manual selection.
    rerender(
      <QueryClientProvider client={qc}>
        <PromptTester models={["qwen3", "llama3"]} defaultModel="qwen3" />
      </QueryClientProvider>,
    );
    expect(select.value).toBe("llama3");

    // Changing defaultModel updates the selection.
    rerender(
      <QueryClientProvider client={qc}>
        <PromptTester models={["qwen3", "llama3", "mistral"]} defaultModel="mistral" />
      </QueryClientProvider>,
    );
    expect(select.value).toBe("mistral");
  });
});
