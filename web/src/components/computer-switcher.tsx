import { Check, ChevronDown, Laptop } from "lucide-react";
import { useNavigate, useRouterState } from "@tanstack/react-router";
import { useComputers, useManaged } from "@/lib/managed";
import { Badge } from "@/components/ui/badge";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuTrigger } from "@/components/ui/menu";
import { offlineSince } from "@/lib/since";
import { cn } from "@/lib/utils";

/** Top-bar "Viewing: <computer>" picker. Hidden until a computer is linked. */
export function ComputerSwitcher() {
  const { self, linked } = useComputers();
  const m = useManaged();
  const navigate = useNavigate();
  const path = useRouterState({ select: (s) => s.location.pathname });
  if (!self || linked.length === 0) return null;

  const choose = (id: string) => {
    // A detail page (/models/x) belongs to one computer; go to its list instead.
    const section = "/" + path.split("/")[1];
    const to = path.split("/").length > 2 ? section : ".";
    navigate({ to, search: (p: { on?: string }) => ({ ...p, on: id || undefined }) });
  };
  const current = m.remote ? (m.computer?.name ?? "…") : self.name;
  return (
    <Menu>
      <MenuTrigger asChild>
        <button
          aria-label={`Viewing ${current}. Switch computer`}
          className={cn(
            "flex h-8 min-w-0 items-center gap-1.5 rounded-[3px] border px-2 sm:px-2.5 text-[13px] font-medium hover:bg-raised",
            m.remote ? "border-accent/40 bg-accent-soft text-accent" : "border-line bg-surface",
          )}
        >
          <Laptop className="size-4 shrink-0" />
          <span className="hidden text-muted md:inline">Viewing:</span>
          <span className="max-w-20 truncate sm:max-w-36">{current}</span>
          <ChevronDown className="size-3.5 shrink-0 text-muted" />
        </button>
      </MenuTrigger>
      <MenuContent align="start" className="min-w-64 max-w-80">
        <MenuLabel>Manage computer</MenuLabel>
        <MenuItem onSelect={() => choose("")}>
          <span className="flex-1 truncate">{self.name}</span>
          <Badge>this computer</Badge>
          {!m.remote ? <Check className="text-accent" /> : null}
        </MenuItem>
        {linked.map((c) => (
          <MenuItem key={c.id} disabled={!c.online} onSelect={() => choose(c.id)} className={!c.online ? "h-auto items-start py-1.5" : undefined}>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <span className="truncate">{c.name}</span>
                {c.role === "worker" ? <Badge>worker</Badge> : null}
              </div>
              {!c.online ? (
                <div className="mt-0.5 truncate text-[11.5px] text-muted">
                  {offlineSince(c.lastSeen)}
                  {c.models ? ` · last known: ${c.models} model${c.models === 1 ? "" : "s"}` : ""}
                </div>
              ) : null}
            </div>
            {m.id === c.id ? <Check className="shrink-0 text-accent" /> : null}
          </MenuItem>
        ))}
      </MenuContent>
    </Menu>
  );
}
