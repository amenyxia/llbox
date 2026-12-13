import { useEffect, useState } from "react";
import { Command } from "cmdk";
import * as D from "@radix-ui/react-dialog";
import { useNavigate } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { Boxes, Cpu, Monitor, Moon, Play, Sun } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useMe } from "@/lib/auth";
import { useFeaturesOn } from "@/lib/features";
import { useInstalls, useModels } from "@/lib/queries";
import { useTheme } from "@/lib/theme";
import { NAV } from "./shell";

export function useCommandPalette() {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        setOpen((o) => !o);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  return { open, setOpen };
}

const item =
  "flex h-9 cursor-default items-center gap-2.5 rounded-[2px] px-2.5 text-[13.5px] text-fg data-[selected=true]:bg-raised [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-muted";
const group = "px-1 [&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:text-[11px] [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-faint [&_[cmdk-group-heading]]:uppercase";

export function CommandPalette({ state }: { state: { open: boolean; setOpen: (v: boolean) => void } }) {
  const { me, can } = useMe();
  const featureOn = useFeaturesOn();
  const nav = useNavigate();
  const qc = useQueryClient();
  const [, setTheme] = useTheme();
  const models = useModels(undefined, state.open && can("models.read"));
  const installs = useInstalls(state.open && can("installs.read"));
  const go = (to: string) => {
    state.setOpen(false);
    nav({ to });
  };
  const run = (fn: () => void) => {
    state.setOpen(false);
    fn();
  };
  return (
    <D.Root open={state.open} onOpenChange={state.setOpen}>
      <D.Portal>
        <D.Overlay className="fixed inset-0 z-50 bg-black/35" />
        <D.Content className="fixed top-[max(1rem,8dvh)] left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[calc(100vw-2rem)] max-w-xl -translate-x-1/2 flex-col overflow-hidden rounded-[4px] border border-line bg-surface shadow-pop animate-in">
          <D.Title className="sr-only">Command palette</D.Title>
          <D.Description className="sr-only">Search pages, models and engines</D.Description>
          <Command loop className="flex min-h-0 flex-1 flex-col">
            <Command.Input
              autoFocus
              placeholder="Type a page, model or command…"
              className="h-12 shrink-0 w-full border-b border-line bg-transparent px-4 text-base sm:text-[15px] outline-none placeholder:text-faint"
            />
            <Command.List className="min-h-0 flex-1 max-h-[60dvh] overflow-y-auto p-1.5">
              <Command.Empty className="py-8 text-center text-[13px] text-muted">No matches.</Command.Empty>
              <Command.Group heading="Go to" className={group}>
                {NAV.flatMap((g) => g.items)
                  .filter((it) => {
                    if (it.feature && !featureOn(it.feature)) return false;
                    if (it.accountOrCap) return me.kind === "account" || can(it.accountOrCap);
                    return !it.cap || can(it.cap);
                  })
                  .map((it) => (
                    <Command.Item
                      key={it.to}
                      value={`go ${it.label}${it.to === "/playground" ? " chat prompt" : ""}`}
                      onSelect={() => go(it.to)}
                      className={item}
                    >
                      {it.icon}
                      <span className="min-w-0 flex-1 truncate">{it.label}</span>
                    </Command.Item>
                  ))}
              </Command.Group>
              {can("models.read") && models.data?.length ? (
                <Command.Group heading="Models" className={group}>
                  {models.data.map((m) => (
                    <Command.Item
                      key={m.id}
                      value={`model ${m.id} ${m.name}`}
                      onSelect={() => run(() => nav({ to: "/models/$id", params: { id: m.id } }))}
                      className={item}
                    >
                      <Boxes />
                      <span className="min-w-0 flex-1 truncate">{m.name}</span>
                      <span className="shrink-0 max-w-28 truncate text-xs text-faint">{m.install_id}</span>
                    </Command.Item>
                  ))}
                  {can("models.load")
                    ? models.data.map((m) => (
                        <Command.Item
                          key={"load" + m.id}
                          value={`load ${m.id} ${m.name}`}
                          onSelect={() =>
                            run(() =>
                              toast.promise(api.post(`/models/${seg(m.id)}/start`), {
                                loading: `Loading ${m.name}…`,
                                success: () => {
                                  qc.invalidateQueries({ queryKey: ["instances"] });
                                  return `${m.name} is loading`;
                                },
                                error: (e) => errorMessage(e),
                              }),
                            )
                          }
                          className={item}
                        >
                          <Play />
                          <span className="min-w-0 flex-1 truncate">Load {m.name}</span>
                        </Command.Item>
                      ))
                    : null}
                </Command.Group>
              ) : null}
              {can("installs.read") && installs.data?.length ? (
                <Command.Group heading="Engines" className={group}>
                  {installs.data.map((i) => (
                    <Command.Item
                      key={i.id}
                      value={`engine ${i.id} ${i.name}`}
                      onSelect={() => run(() => nav({ to: "/engines/$id", params: { id: i.id } }))}
                      className={item}
                    >
                      <Cpu />
                      <span className="min-w-0 flex-1 truncate">{i.name}</span>
                      <span className="shrink-0 max-w-28 truncate text-xs text-faint">{i.id}</span>
                    </Command.Item>
                  ))}
                </Command.Group>
              ) : null}
              <Command.Group heading="Appearance" className={group}>
                <Command.Item value="theme light" onSelect={() => run(() => setTheme("light"))} className={item}>
                  <Sun /> Light theme
                </Command.Item>
                <Command.Item value="theme dark" onSelect={() => run(() => setTheme("dark"))} className={item}>
                  <Moon /> Dark theme
                </Command.Item>
                <Command.Item value="theme system match" onSelect={() => run(() => setTheme("system"))} className={item}>
                  <Monitor /> Match system
                </Command.Item>
              </Command.Group>
            </Command.List>
          </Command>
        </D.Content>
      </D.Portal>
    </D.Root>
  );
}
