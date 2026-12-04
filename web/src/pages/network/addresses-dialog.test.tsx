import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AddressesDialog } from "./addresses-dialog";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("AddressesDialog", () => {
  it("keeps unsaved edits when `current` prop gets a new array reference from polling", () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ suggestions: [] }), { status: 200 })),
    );
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrap = (current: string[]) => (
      <QueryClientProvider client={qc}>
        <AddressesDialog open onOpenChange={() => undefined} current={current} />
      </QueryClientProvider>
    );

    const { rerender } = render(wrap(["http://192.168.1.10:8470"]));
    const input = screen.getByLabelText("Add an address");
    fireEvent.change(input, { target: { value: "http://10.0.0.5:8470" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("http://10.0.0.5:8470")).toBeTruthy();

    // Simulate /mesh polling returning a brand-new array reference with old server data.
    rerender(wrap(["http://192.168.1.10:8470"]));
    expect(screen.getByText("http://10.0.0.5:8470")).toBeTruthy();
  });
});
