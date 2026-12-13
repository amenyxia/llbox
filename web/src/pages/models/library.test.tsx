import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TooltipProvider } from "@/components/ui/tooltip";
import type { Install } from "@/lib/types";

const toastSuccess = vi.fn();
const toastError = vi.fn();

vi.mock("sonner", () => ({
  toast: {
    success: (...args: unknown[]) => toastSuccess(...args),
    error: (...args: unknown[]) => toastError(...args),
  },
}));
vi.mock("@/lib/auth", () => ({ useCan: () => true }));
vi.mock("@/components/checked-editor", () => ({
  CheckedEditor: ({ value, onChange }: { value: string; onChange?: (v: string) => void }) => (
    <textarea aria-label="INI text" value={value} onChange={(e) => onChange?.(e.target.value)} />
  ),
}));

import { LibraryCard, useDeactivateLibraryIni, type LibraryIni } from "./library";

function makeRunner(id: string, name: string): Install {
  return {
    id,
    recipe_id: "llama",
    recipe_version: "1.0.0",
    recipe_source: "builtin",
    name,
    kind: "runner",
    inputs: {},
    status: "ready",
    dir: `/opt/${id}`,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

function wrapperFor(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={qc}>
        <TooltipProvider>{children}</TooltipProvider>
      </QueryClientProvider>
    );
  };
}

function setup({
  files,
  active = {},
  runners = [makeRunner("r-b", "Beta Engine"), makeRunner("r-a", "Alpha Engine")],
  details = {},
}: {
  files: LibraryIni[];
  active?: Record<string, string>;
  runners?: Install[];
  details?: Record<string, Partial<LibraryIni>>;
}) {
  const calls: { method: string; url: string; body?: unknown }[] = [];
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    const method = (init?.method ?? "GET").toUpperCase();
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, url, body });

    if (url === "/api/v2/installs" && method === "GET") {
      return new Response(JSON.stringify({ installs: runners }), { status: 200 });
    }
    if (url === "/api/v2/library/ini" && method === "GET") {
      return new Response(JSON.stringify({ files }), { status: 200 });
    }
    if (url === "/api/v2/library/ini/active" && method === "GET") {
      return new Response(JSON.stringify({ active }), { status: 200 });
    }
    if (url === "/api/v2/models" && method === "GET") {
      return new Response(JSON.stringify({ models: [] }), { status: 200 });
    }
    if (url.startsWith("/api/v2/library/ini/") && method === "GET") {
      const name = decodeURIComponent(url.slice("/api/v2/library/ini/".length));
      const base = files.find((f) => f.name === name);
      return new Response(
        JSON.stringify({
          ...(base ?? { name, models: [], updated_by: "alice", updated_at: 1000 }),
          text: "[m1]\nmodel = /m1.gguf\n",
          ...details[name],
        }),
        { status: 200 },
      );
    }
    if (url === "/api/v2/library/ini" && method === "POST") {
      return new Response(JSON.stringify({ ...(body as object), models: ["m1"], updated_by: "alice", updated_at: 2000 }), {
        status: 201,
      });
    }
    if (url === "/api/v2/library/ini/deactivate" && method === "POST") {
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    }
    if (url.startsWith("/api/v2/library/ini/") && method === "DELETE") {
      return new Response(null, { status: 204 });
    }
    return new Response("{}", { status: 200 });
  });
  vi.stubGlobal("fetch", fetchMock);

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const renderResult = render(<LibraryCard onImport={vi.fn()} />, { wrapper: wrapperFor(qc) });
  return { qc, calls, ...renderResult };
}

function openRadixMenu(trigger: HTMLElement) {
  fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false });
  fireEvent.click(trigger);
}

Element.prototype.scrollIntoView = vi.fn();

afterEach(() => {
  vi.unstubAllGlobals();
  toastSuccess.mockReset();
  toastError.mockReset();
});

describe("useDeactivateLibraryIni", () => {
  it("posts to /library/ini/deactivate, toasts, and invalidates library and models", async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useDeactivateLibraryIni(), { wrapper: wrapperFor(qc) });

    await act(async () => {
      await result.current.mutateAsync({ installId: "llama-cuda" });
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v2/library/ini/deactivate",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ install_id: "llama-cuda" }),
      }),
    );
    expect(toastSuccess).toHaveBeenCalledWith("Deactivated preset on llama-cuda");
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["library"] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["models"] });
  });
});

describe("LibraryCard sorting and grouping", () => {
  it("groups by engine alphabetically with Unassigned last by default, and sorts within groups by name", async () => {
    setup({
      files: [
        { name: "z-unassigned", models: ["m1"], updated_by: "a", updated_at: 100 },
        { name: "b-beta", models: ["m1"], runner: "r-b", updated_by: "a", updated_at: 300 },
        { name: "a-beta", models: ["m1"], runner: "r-b", updated_by: "a", updated_at: 200 },
        { name: "alpha-one", models: ["m1"], runner: "r-a", updated_by: "a", updated_at: 400 },
      ],
    });

    await screen.findByText("alpha-one");

    const headings = screen.getAllByRole("heading", { level: 3 }).map((h) => h.textContent);
    expect(headings).toEqual(["Alpha Engine", "Beta Engine", "Unassigned"]);

    const names = Array.from(document.querySelectorAll("section p.truncate.font-medium")).map((el) => el.textContent);
    expect(names).toEqual(["alpha-one", "a-beta", "b-beta", "z-unassigned"]);
  });

  it("switches to Name and Recently updated flat sorts", async () => {
    setup({
      files: [
        { name: "charlie", models: ["m1"], runner: "r-a", updated_by: "a", updated_at: 300 },
        { name: "alpha", models: ["m1"], runner: "r-b", updated_by: "a", updated_at: 100 },
        { name: "bravo", models: ["m1"], updated_by: "a", updated_at: 200 },
      ],
    });

    await screen.findByText("alpha");
    const sortTrigger = screen.getByRole("combobox", { name: "Sort presets" });

    fireEvent.click(sortTrigger);
    fireEvent.click(await screen.findByRole("option", { name: "Sort: Name" }));
    await waitFor(() => expect(screen.getByText("Saved presets")).toBeTruthy());
    expect(Array.from(document.querySelectorAll("section p.truncate.font-medium")).map((el) => el.textContent)).toEqual([
      "alpha",
      "bravo",
      "charlie",
    ]);

    fireEvent.click(sortTrigger);
    fireEvent.click(await screen.findByRole("option", { name: "Sort: Recently updated" }));
    await waitFor(() =>
      expect(Array.from(document.querySelectorAll("section p.truncate.font-medium")).map((el) => el.textContent)).toEqual([
        "charlie",
        "bravo",
        "alpha",
      ]),
    );
  });
});

describe("LibraryCard per-engine Activate / Switch / Deactivate", () => {
  it("shows Activate when target engine has no active preset, Switch when it has another, and Deactivate when active", async () => {
    const { calls } = setup({
      files: [
        { name: "a-active", models: ["m1"], runner: "r-a", updated_by: "a", updated_at: 300 },
        { name: "a-other", models: ["m1"], runner: "r-a", updated_by: "a", updated_at: 200 },
        { name: "b-idle", models: ["m1"], runner: "r-b", updated_by: "a", updated_at: 100 },
      ],
      active: { "r-a": "a-active" },
    });

    await screen.findByText("a-active");

    expect(screen.getByText("Active · Alpha Engine")).toBeTruthy();
    const deactivateBtn = screen.getByRole("button", { name: /^Deactivate$/i });
    const switchBtn = screen.getByRole("button", { name: /^Switch$/i });
    const activateBtn = screen.getByRole("button", { name: /^Activate$/i });

    expect(deactivateBtn).toBeTruthy();
    expect(switchBtn).toBeTruthy();
    expect(activateBtn).toBeTruthy();

    fireEvent.click(deactivateBtn);
    await waitFor(() =>
      expect(calls.some((c) => c.method === "POST" && c.url === "/api/v2/library/ini/deactivate" && JSON.stringify(c.body) === JSON.stringify({ install_id: "r-a" }))).toBe(true),
    );

    fireEvent.click(activateBtn);
    expect(await screen.findByText('Activate "b-idle"')).toBeTruthy();
    expect(screen.getByText(/configured models on Beta Engine before applying/i)).toBeTruthy();
  });

  it("shows a runner menu for unassigned presets across multiple runners and per-runner Deactivate menu when active on >1 runner", async () => {
    const { calls } = setup({
      files: [
        { name: "shared-preset", models: ["m1"], updated_by: "a", updated_at: 200 },
        { name: "multi-active", models: ["m1"], updated_by: "a", updated_at: 100 },
      ],
      active: { "r-a": "multi-active", "r-b": "m-other" },
      runners: [makeRunner("r-a", "Alpha Engine"), makeRunner("r-b", "Beta Engine")],
    });

    await screen.findByText("shared-preset");

    // multi-active is only active on r-a above; let's test unassigned menu on shared-preset:
    const switchMenuBtn = screen.getByRole("button", { name: /Switch/i });
    openRadixMenu(switchMenuBtn);
    expect(await screen.findByRole("menuitem", { name: "Alpha Engine (switch)" })).toBeTruthy();
    expect(screen.getByRole("menuitem", { name: "Beta Engine (switch)" })).toBeTruthy();
    fireEvent.click(screen.getByRole("menuitem", { name: "Beta Engine (switch)" }));
    expect(await screen.findByText('Switch to "shared-preset"')).toBeTruthy();
    expect(calls.some((c) => c.url.includes("/activate"))).toBe(false);
  });

  it("opens a per-runner menu when Deactivate is clicked for a preset active on >1 runners", async () => {
    const { calls } = setup({
      files: [{ name: "multi-active", models: ["m1"], updated_by: "a", updated_at: 100 }],
      active: { "r-a": "multi-active", "r-b": "multi-active" },
    });

    await screen.findByText("Active · Alpha Engine, Beta Engine");
    const deactivateBtn = screen.getByRole("button", { name: /Deactivate/i });
    openRadixMenu(deactivateBtn);
    const betaItem = await screen.findByRole("menuitem", { name: "Beta Engine" });
    fireEvent.click(betaItem);

    await waitFor(() =>
      expect(calls.some((c) => c.method === "POST" && c.url === "/api/v2/library/ini/deactivate" && JSON.stringify(c.body) === JSON.stringify({ install_id: "r-b" }))).toBe(true),
    );
  });
});

describe("NewPresetDialog, DuplicateDialog, RenameDialog runner field", () => {
  it("NewPresetDialog sends { name, text, runner } with no # llbox-runner comment", async () => {
    const { calls } = setup({ files: [] });

    fireEvent.click(screen.getByRole("button", { name: /New preset/i }));
    const nameInput = await screen.findByLabelText("Preset name");
    fireEvent.change(nameInput, { target: { value: "clean-preset" } });
    fireEvent.change(screen.getByLabelText("INI text"), { target: { value: "[m1]\nmodel = /a.gguf\n" } });

    fireEvent.click(screen.getByRole("button", { name: /Create preset/i }));

    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.url === "/api/v2/library/ini")).toBe(true));
    const post = calls.find((c) => c.method === "POST" && c.url === "/api/v2/library/ini")!;
    expect(post.body).toEqual({
      name: "clean-preset",
      text: "[m1]\nmodel = /a.gguf\n",
      runner: "r-b",
    });
    expect(JSON.stringify(post.body)).not.toContain("llbox-runner");
  });

  it("DuplicateDialog and RenameDialog preserve source.runner", async () => {
    const { calls } = setup({
      files: [{ name: "orig", models: ["m1"], runner: "r-a", updated_by: "a", updated_at: 100 }],
      details: { orig: { text: "[m1]\nmodel = /m1.gguf\n", runner: "r-a" } },
    });

    await screen.findByText("orig");

    openRadixMenu(screen.getByRole("button", { name: "More actions for orig" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
    fireEvent.click(await screen.findByRole("button", { name: /^Duplicate$/i }));

    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.url === "/api/v2/library/ini")).toBe(true));
    const dupPost = calls.find((c) => c.method === "POST" && c.url === "/api/v2/library/ini")!;
    expect(dupPost.body).toEqual({
      name: "orig copy",
      text: "[m1]\nmodel = /m1.gguf\n",
      runner: "r-a",
    });

    calls.length = 0;
    openRadixMenu(screen.getByRole("button", { name: "More actions for orig" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const renameInput = await screen.findByLabelText("New preset name");
    fireEvent.change(renameInput, { target: { value: "renamed" } });
    fireEvent.click(screen.getByRole("button", { name: /^Rename$/i }));

    await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/v2/library/ini/orig")).toBe(true));
    const renamePost = calls.find((c) => c.method === "POST" && c.url === "/api/v2/library/ini")!;
    expect(renamePost.body).toEqual({
      name: "renamed",
      text: "[m1]\nmodel = /m1.gguf\n",
      runner: "r-a",
    });
  });
});
