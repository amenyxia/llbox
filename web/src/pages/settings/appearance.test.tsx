import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ACCENTS, setAccent } from "@/lib/theme";

vi.mock("@/lib/prefs", () => ({
  getPref: (_k: string, def: unknown) => def,
  setPref: vi.fn(),
  seedPref: vi.fn(),
  onPrefsChange: () => () => {},
  usePref: (_k: string, def: unknown) => [def, vi.fn()],
}));

import { AppearancePanel } from "./appearance";

describe("AppearancePanel", () => {
  beforeEach(() => {
    setAccent("copper");
  });

  it("renders theme and accent color selectors and updates accent on click", () => {
    render(<AppearancePanel />);
    expect(screen.getByRole("radiogroup", { name: "Theme" })).toBeTruthy();
    expect(screen.getByRole("radiogroup", { name: "Accent color" })).toBeTruthy();

    for (const a of ACCENTS) {
      expect(screen.getByRole("radio", { name: a.label })).toBeTruthy();
    }

    const emerald = screen.getByRole("radio", { name: "Emerald" });
    expect(emerald.getAttribute("aria-checked")).toBe("false");
    fireEvent.click(emerald);
    expect(emerald.getAttribute("aria-checked")).toBe("true");
    expect(document.documentElement.dataset.accent).toBe("emerald");
  });
});
