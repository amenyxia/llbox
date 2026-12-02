import { Monitor, Moon, Sun } from "lucide-react";
import { useTheme, type Theme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { Card, CardBody, CardHeader } from "@/components/ui/card";

const OPTIONS: { v: Theme; label: string; hint: string; icon: React.ReactNode }[] = [
  { v: "light", label: "Light", hint: "Bright background", icon: <Sun /> },
  { v: "dark", label: "Dark", hint: "Easy on the eyes at night", icon: <Moon /> },
  { v: "system", label: "Match my device", hint: "Follows your system setting", icon: <Monitor /> },
];

export function AppearancePanel() {
  const [theme, setTheme] = useTheme();
  return (
    <Card className="max-w-2xl">
      <CardHeader title="Theme" description="Saved with your account, so it follows you to your other browsers and computers." />
      <CardBody>
        <div role="radiogroup" aria-label="Theme" className="grid gap-3 sm:grid-cols-3">
          {OPTIONS.map((o) => (
            <button
              key={o.v}
              role="radio"
              aria-checked={theme === o.v}
              onClick={() => setTheme(o.v)}
              className={cn(
                "rounded-xl border p-3.5 text-left transition-colors [&_svg]:size-5",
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
  );
}
