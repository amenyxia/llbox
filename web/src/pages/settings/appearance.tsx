import { Monitor, Moon, Sun } from "lucide-react";
import { ACCENTS, useAccent, useTheme, type Theme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { Card, CardBody, CardHeader } from "@/components/ui/card";

const OPTIONS: { v: Theme; label: string; hint: string; icon: React.ReactNode }[] = [
  { v: "light", label: "Light", hint: "Bright background", icon: <Sun /> },
  { v: "dark", label: "Dark", hint: "Easy on the eyes at night", icon: <Moon /> },
  { v: "system", label: "Match my device", hint: "Follows your system setting", icon: <Monitor /> },
];

export function AppearancePanel() {
  const [theme, setTheme] = useTheme();
  const [accent, setAccent] = useAccent();
  return (
    <div className="max-w-2xl space-y-4">
      <Card>
        <CardHeader title="Theme" description="Saved with your account, so it follows you to your other browsers and computers." />
        <CardBody>
          <div role="radiogroup" aria-label="Theme" className="grid gap-3 sm:grid-cols-3">
            {OPTIONS.map((o) => (
              <button
                key={o.v}
                type="button"
                role="radio"
                aria-checked={theme === o.v}
                onClick={() => setTheme(o.v)}
                className={cn(
                  "rounded-[3px] border p-3.5 text-left transition-colors [&_svg]:size-5",
                  theme === o.v ? "border-accent bg-accent-soft" : "border-line hover:bg-raised",
                )}
              >
                <span className={theme === o.v ? "text-accent" : "text-muted"}>{o.icon}</span>
                <div className="mt-2 text-[13.5px] font-medium">{o.label}</div>
                <div className="text-xs text-muted">{o.hint}</div>
              </button>
            ))}
          </div>
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="Accent color" description="Saved in this browser for buttons, active highlights, and focus rings." />
        <CardBody>
          <div role="radiogroup" aria-label="Accent color" className="grid grid-cols-2 gap-3 sm:grid-cols-3">
            {ACCENTS.map((a) => {
              const on = accent === a.id;
              return (
                <button
                  key={a.id}
                  type="button"
                  role="radio"
                  aria-checked={on}
                  onClick={() => setAccent(a.id)}
                  className={cn(
                    "flex items-center gap-3 rounded-[3px] border p-3.5 text-left transition-colors",
                    on ? "border-accent bg-accent-soft" : "border-line hover:bg-raised",
                  )}
                >
                  <span
                    aria-hidden="true"
                    style={{ backgroundColor: a.swatch }}
                    className={cn(
                      "size-4 shrink-0 rounded-full",
                      on && "ring-2 ring-fg ring-offset-2 ring-offset-bg",
                    )}
                  />
                  <span className="text-[13.5px] font-medium">{a.label}</span>
                </button>
              );
            })}
          </div>
        </CardBody>
      </Card>
    </div>
  );
}
