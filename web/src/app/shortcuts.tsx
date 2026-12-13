import { useEffect, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useMe } from "@/lib/auth";
import { useFeaturesOn, type FeatureName } from "@/lib/features";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Kbd } from "@/components/ui/misc";

const CHORD_WINDOW_MS = 1000;

type NavChord = {
  key: string;
  to: string;
  label: string;
  cap?: string;
  feature?: FeatureName;
  accountOrCap?: string;
};

const NAV_CHORDS: readonly NavChord[] = [
  { key: "h", to: "/", label: "Overview" },
  { key: "p", to: "/playground", label: "Playground", cap: "models.read" },
  { key: "m", to: "/models", label: "Models", cap: "models.read" },
  { key: "e", to: "/engines", label: "Engines", cap: "installs.read" },
  { key: "c", to: "/catalog", label: "Catalog", cap: "installs.read" },
  { key: "a", to: "/activity", label: "Activity" },
  { key: "n", to: "/network", label: "Network", cap: "system.read", feature: "linking" },
  { key: "s", to: "/settings", label: "Settings" },
  { key: "d", to: "/docs", label: "Docs" },
];

const EDITABLE_SELECTOR = 'input, textarea, select, .cm-editor, [contenteditable]:not([contenteditable="false"])';

function isEditableFocused(target: EventTarget | null): boolean {
  const el = target instanceof Element ? target : document.activeElement instanceof Element ? document.activeElement : null;
  if (!el) return false;
  return el.closest(EDITABLE_SELECTOR) !== null;
}

/** Global `g + key` chord navigation and `?` keyboard shortcut reference dialog. */
export function KeyboardShortcuts() {
  const navigate = useNavigate() as (opts: { to: string }) => Promise<void>;
  const { me, can } = useMe();
  const featureOn = useFeaturesOn();
  const [open, setOpen] = useState(false);
  const gPressedAtRef = useRef<number | null>(null);
  const clearTimerRef = useRef<number | null>(null);

  const visibleChords = NAV_CHORDS.filter((item) => {
    if (item.feature && !featureOn(item.feature)) return false;
    if (item.accountOrCap) return me.kind === "account" || can(item.accountOrCap);
    return !item.cap || can(item.cap);
  });

  const chordMapRef = useRef<Map<string, string>>(new Map());
  chordMapRef.current = new Map(visibleChords.map((item) => [item.key, item.to]));

  useEffect(() => {
    const clearChord = () => {
      gPressedAtRef.current = null;
      if (clearTimerRef.current !== null) {
        window.clearTimeout(clearTimerRef.current);
        clearTimerRef.current = null;
      }
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || e.repeat) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (isEditableFocused(e.target)) return;

      if (e.key === "?") {
        e.preventDefault();
        clearChord();
        setOpen((prev) => !prev);
        return;
      }

      if (e.shiftKey) {
        clearChord();
        return;
      }

      const key = e.key.toLowerCase();
      const pendingAt = gPressedAtRef.current;

      if (pendingAt !== null && Date.now() - pendingAt <= CHORD_WINDOW_MS) {
        const dest = chordMapRef.current.get(key);
        if (dest) {
          e.preventDefault();
          clearChord();
          setOpen(false);
          void navigate({ to: dest });
          return;
        }
        clearChord();
      }

      if (key === "g") {
        clearChord();
        gPressedAtRef.current = Date.now();
        clearTimerRef.current = window.setTimeout(clearChord, CHORD_WINDOW_MS);
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      clearChord();
    };
  }, [navigate]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent title="Keyboard shortcuts" description="Jump between views or open global tools from anywhere.">
        <div className="space-y-4">
          <section>
            <h4 className="mb-2 text-[11px] font-medium tracking-wide text-faint uppercase">Navigation (press g then key)</h4>
            <div className="grid gap-x-6 gap-y-1.5 sm:grid-cols-2">
              {visibleChords.map((item) => (
                <div key={item.key} className="flex items-center justify-between gap-3 border-b border-line/60 py-1.5 text-[13px]">
                  <span className="text-fg">{item.label}</span>
                  <span className="inline-flex shrink-0 items-center gap-1">
                    <Kbd>g</Kbd>
                    <Kbd>{item.key}</Kbd>
                  </span>
                </div>
              ))}
            </div>
          </section>

          <section className="border-t border-line pt-3">
            <h4 className="mb-2 text-[11px] font-medium tracking-wide text-faint uppercase">General</h4>
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-3 py-1 text-[13px]">
                <span className="text-fg">Command palette</span>
                <span className="inline-flex shrink-0 items-center gap-1">
                  <Kbd>⌘</Kbd>
                  <Kbd>K</Kbd>
                  <span className="px-0.5 text-[11px] text-faint">/</span>
                  <Kbd>Ctrl</Kbd>
                  <Kbd>K</Kbd>
                </span>
              </div>
              <div className="flex items-center justify-between gap-3 py-1 text-[13px]">
                <span className="text-fg">Shortcuts</span>
                <Kbd>?</Kbd>
              </div>
            </div>
          </section>
        </div>
      </DialogContent>
    </Dialog>
  );
}
