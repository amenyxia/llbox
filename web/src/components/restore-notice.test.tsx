import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { RestoreNoticeData } from "./restore-notice";

const caps = vi.hoisted(() => ({ manage: true }));
vi.mock("@/lib/auth", () => ({ useCan: (c: string) => (c === "installs.manage" ? caps.manage : true) }));
vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));

import { RestoreNotice } from "./restore-notice";

const notice = (over: Partial<RestoreNoticeData> = {}): RestoreNoticeData => ({
  from: "workshop",
  at: 1,
  failed: [],
  pending: 0,
  attention: [],
  ...over,
});

/** A fake node: GET /restore answers `current`; the other calls are recorded. */
function setup(initial: RestoreNoticeData | null, onCall?: (method: string, url: string, body?: string) => Response | undefined) {
  let current = initial;
  const calls: { method: string; url: string; body?: string }[] = [];
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    if (method === "GET") return new Response(JSON.stringify({ notice: current }), { status: 200 });
    calls.push({ method, url, body: init?.body as string | undefined });
    const custom = onCall?.(method, url, init?.body as string | undefined);
    if (custom) return custom;
    if (method === "DELETE") current = null;
    return new Response(method === "DELETE" ? null : "{}", { status: method === "DELETE" ? 204 : 200 });
  });
  vi.stubGlobal("fetch", fetchMock);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <RestoreNotice />
    </QueryClientProvider>,
  );
  return { calls, set: (n: RestoreNoticeData | null) => (current = n) };
}

afterEach(() => {
  vi.unstubAllGlobals();
  caps.manage = true;
});

describe("RestoreNotice", () => {
  it("shows nothing when there is nothing left to do", async () => {
    setup(null);
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("lists the engines that didn't come back with the reason, and what is left to do", async () => {
    setup(
      notice({
        failed: [
          { id: "llama", reason: "the download was refused", can_retry: true },
          { id: "comfy", reason: "it wasn't reinstalled (llbox was restarted before its turn)", can_retry: true, not_reinstalled: true },
        ],
        attention: ["Set your Hugging Face token again (Settings)."],
        pending: 2,
      }),
    );
    expect(await screen.findByText("Some engines didn't come back")).toBeTruthy();
    expect(screen.getByText(/took over from workshop/)).toBeTruthy();
    expect(screen.getByText(/Couldn't be reinstalled: the download was refused/)).toBeTruthy();
    expect(screen.getByText(/Not reinstalled: it wasn't reinstalled/)).toBeTruthy();
    expect(screen.getByText("Set your Hugging Face token again (Settings).")).toBeTruthy();
    expect(screen.getByText(/2 more engines are still being reinstalled/)).toBeTruthy();
    expect(screen.getAllByRole("button", { name: /Try again/ })).toHaveLength(2);
  });

  it("only to-do items: a softer title and no engine list", async () => {
    setup(notice({ attention: ["Restart llbox on this computer so it uses its old name, shed."] }));
    expect(await screen.findByText("A few things are left to do")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Try again/ })).toBeNull();
  });

  it("Try again asks for that engine only and then asks again what is left", async () => {
    const { calls, set } = setup(notice({ failed: [{ id: "llama", reason: "x", can_retry: true }] }));
    fireEvent.click(await screen.findByRole("button", { name: "Try again: llama" }));
    set(null);
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].method).toBe("POST");
    expect(calls[0].url).toMatch(/\/restore\/retry$/);
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({ id: "llama" });
    await waitFor(() => expect(screen.queryByRole("region")).toBeNull());
  });

  it("an engine that can't be tried again has no button", async () => {
    setup(notice({ failed: [{ id: "mine", reason: "a worker's own recipe isn't run from its backup; install it again by hand", can_retry: false }] }));
    await screen.findByText("mine");
    expect(screen.queryByRole("button", { name: /Try again/ })).toBeNull();
  });

  it("Dismiss removes the notice", async () => {
    const { calls } = setup(notice({ attention: ["Do this."] }));
    fireEvent.click(await screen.findByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(screen.queryByRole("region")).toBeNull());
    expect(calls[0].method).toBe("DELETE");
    expect(calls[0].url).toMatch(/\/restore$/);
  });

  it("someone who can't manage installs sees the notice without buttons", async () => {
    caps.manage = false;
    setup(notice({ failed: [{ id: "llama", reason: "x", can_retry: true }] }));
    await screen.findByText("llama");
    expect(screen.queryByRole("button")).toBeNull();
  });
});
