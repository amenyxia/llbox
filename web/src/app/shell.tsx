import { useEffect, useLayoutEffect, useState, type ReactNode } from "react";
import { Link, Outlet, useNavigate, useRouterState, useSearch } from "@tanstack/react-router";
import * as Dialog from "@radix-ui/react-dialog";
import * as Popover from "@radix-ui/react-popover";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Activity, BookOpen, Boxes, Cpu, FolderOpen, Home, KeyRound, LogOut, Menu as MenuIcon, MessageSquare, Monitor, Moon, Network,
  Search, Settings, Square, Store, Sun, X, ListChecks,
} from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg, setCsrf, setTarget } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { useEventStream } from "@/lib/events";
import { useFeaturesOn, type FeatureName } from "@/lib/features";
import { isLive, useInstances, useSystem, useTasks } from "@/lib/queries";
import { useComputers } from "@/lib/managed";
import { resetPrefs } from "@/lib/prefs";
import { ACCENTS, useAccent, useTheme, type Theme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { BrandMark } from "@/components/brand-mark";
import { Button } from "@/components/ui/button";
import { StatusDot } from "@/components/ui/badge";
import { Kbd, Progress, Spinner } from "@/components/ui/misc";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { ComputerSwitcher } from "@/components/computer-switcher";
import { CommandPalette, useCommandPalette } from "./palette";
import { usePrefsAndResume } from "./resume";
import { KeyboardShortcuts } from "@/app/shortcuts";

type NavItem = { to: string; label: string; icon: ReactNode; cap?: string; exact?: boolean; feature?: FeatureName; accountOrCap?: string };

export const NAV: { section?: string; items: NavItem[] }[] = [
  {
    items: [
      { to: "/", label: "Overview", icon: <Home />, exact: true },
      { to: "/playground", label: "Playground", icon: <MessageSquare />, cap: "models.read" },
    ],
  },
  {
    section: "Workbench",
    items: [
      { to: "/models", label: "Models", icon: <Boxes />, cap: "models.read" },
      { to: "/files", label: "Files & downloads", icon: <FolderOpen />, cap: "files.read" },
      { to: "/engines", label: "Engines", icon: <Cpu />, cap: "installs.read" },
      { to: "/catalog", label: "Catalog", icon: <Store />, cap: "installs.read" },
    ],
  },
  {
    section: "System",
    items: [
      { to: "/activity", label: "Activity", icon: <Activity /> },
      { to: "/network", label: "Network", icon: <Network />, cap: "system.read", feature: "linking" },
      // Account users can always reach /access to manage their own sessions and password.
      { to: "/access", label: "Access", icon: <KeyRound />, accountOrCap: "keys.manage" },
      { to: "/settings", label: "Settings", icon: <Settings /> },
    ],
  },
];

const navItemClass = (active: boolean) =>
  cn(
    "flex h-10 lg:h-8 items-center gap-2.5 rounded-r-[3px] rounded-l-none border-l-2 px-2.5 text-[13.5px] font-medium transition-colors [&_svg]:size-4",
    active
      ? "border-accent bg-raised/70 text-fg"
      : "border-transparent text-muted hover:bg-raised/50 hover:text-fg",
  );

function NavLinks({ onNavigate }: { onNavigate?: () => void }) {
  const { me, can } = useMe();
  const on = useFeaturesOn();
  const path = useRouterState({ select: (s) => s.location.pathname });
  return (
    <nav className="flex flex-col gap-5" aria-label="Primary">
      {NAV.map((group, i) => {
        const items = group.items.filter((it) => {
          if (it.feature && !on(it.feature)) return false;
          if (it.accountOrCap) return me.kind === "account" || can(it.accountOrCap);
          return !it.cap || can(it.cap);
        });
        if (!items.length) return null;
        return (
          <div key={i} className="flex flex-col gap-0.5">
            {group.section ? (
              <div className="px-2.5 pb-1.5 text-[11.5px] font-medium text-faint">{group.section}</div>
            ) : null}
            {items.map((it) => {
              const active = it.exact ? path === it.to : path === it.to || path.startsWith(it.to + "/");
              return (
                <Link
                  key={it.to}
                  to={it.to}
                  onClick={onNavigate}
                  aria-current={active ? "page" : undefined}
                  className={navItemClass(active)}
                >
                  <span className={active ? "text-accent" : "text-muted"}>{it.icon}</span>
                  {it.label}
                </Link>
              );
            })}
          </div>
        );
      })}
    </nav>
  );
}

/** Map the current app path to its contextual documentation topic. */
function docTopicForPath(pathname: string): string {
  const matchPrefix = (p: string) => pathname === p || pathname.startsWith(p + "/");
  if (matchPrefix("/models")) return "models";
  if (matchPrefix("/engines") || matchPrefix("/catalog")) return "engines";
  if (matchPrefix("/files")) return "files";
  if (matchPrefix("/activity")) return "activity";
  if (matchPrefix("/access")) return "access";
  if (matchPrefix("/network")) return "network";
  if (matchPrefix("/settings")) return "settings";
  if (pathname.startsWith("/docs/")) {
    const slug = pathname.slice("/docs/".length).split("/")[0];
    if (slug) return slug;
  }
  return "overview";
}

const THEME_MODES: { id: Theme; label: string; icon: ReactNode }[] = [
  { id: "light", label: "Light theme", icon: <Sun className="size-3.5" /> },
  { id: "dark", label: "Dark theme", icon: <Moon className="size-3.5" /> },
  { id: "system", label: "System theme", icon: <Monitor className="size-3.5" /> },
];

function SidebarFooter({ onNavigate }: { onNavigate?: () => void }) {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [theme, setTheme] = useTheme();
  const [accent, setAccent] = useAccent();
  const topic = docTopicForPath(path);
  const docsActive = path === "/docs" || path.startsWith("/docs/");

  return (
    <div className="flex flex-col gap-2.5 border-t border-line px-3 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))]">
      <Link
        to="/docs/$topic"
        params={{ topic }}
        onClick={onNavigate}
        aria-current={docsActive ? "page" : undefined}
        className={navItemClass(docsActive)}
      >
        <span className={docsActive ? "text-accent" : "text-muted"}>
          <BookOpen />
        </span>
        <span className="flex-1">Docs</span>
        {!docsActive && topic !== "overview" ? (
          <span className="rounded-[2px] bg-raised px-1.5 py-0.5 font-mono text-[10.5px] text-faint">{topic}</span>
        ) : null}
      </Link>

      <div className="flex flex-wrap items-center justify-between gap-2 px-1">
        <div role="group" aria-label="Theme mode" className="inline-flex items-center rounded-[3px] border border-line bg-surface p-0.5">
          {THEME_MODES.map((m) => {
            const on = theme === m.id;
            return (
              <Tooltip key={m.id} content={m.label}>
                <button
                  type="button"
                  onClick={() => setTheme(m.id)}
                  aria-label={m.label}
                  aria-pressed={on}
                  className={cn(
                    "grid size-8 lg:size-6 place-items-center rounded-[2px] transition-colors",
                    on ? "bg-raised text-fg" : "text-muted hover:text-fg",
                  )}
                >
                  {m.icon}
                </button>
              </Tooltip>
            );
          })}
        </div>

        <div role="group" aria-label="Accent color" className="flex items-center">
          {ACCENTS.map((a) => {
            const on = accent === a.id;
            return (
              <Tooltip key={a.id} content={a.label}>
                <button
                  type="button"
                  onClick={() => setAccent(a.id)}
                  aria-label={`Accent: ${a.label}`}
                  aria-pressed={on}
                  className="group grid size-7 lg:size-5 place-items-center rounded-full"
                >
                  <span
                    style={{ backgroundColor: a.swatch }}
                    className={cn(
                      "size-3.5 rounded-full transition-transform group-hover:scale-110",
                      on ? "scale-110 ring-2 ring-fg ring-offset-2 ring-offset-bg" : "opacity-85 group-hover:opacity-100",
                    )}
                  />
                </button>
              </Tooltip>
            );
          })}
        </div>
      </div>
    </div>
  );
}

function Brand() {
  const { can } = useMe();
  const sys = useSystem(can("system.read"));
  return (
    <Link to="/" className="flex items-center gap-2.5 px-1">
      <div className="grid size-7 place-items-center rounded-[3px] bg-accent text-accent-fg">
        <BrandMark className="size-4" />
      </div>
      <div className="min-w-0 leading-tight">
        <div className="text-[14px] font-semibold tracking-[-0.02em]">llbox</div>
        <div className="truncate font-mono text-[11px] text-muted">{sys.data?.node ?? "node"}</div>
      </div>
    </Link>
  );
}

/** Loaded models/services with one-click stop. */
function LoadedPill() {
  const { can } = useMe();
  const inst = useInstances(can("models.read"));
  const qc = useQueryClient();
  const stop = useMutation({
    mutationFn: (vars: { id: string; label: string }) => api.post(`/instances/${vars.id.split("/").map(seg).join("/")}/stop`),
    onSuccess: (_data, vars) => {
      toast.success(`Unloaded ${vars.label}`);
      qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e, vars) => toast.error(`Couldn't unload ${vars.label}`, { description: errorMessage(e) }),
  });
  if (!can("models.read")) return null;
  const live = (inst.data ?? []).filter(isLive);
  return (
    <Popover.Root>
      <Popover.Trigger asChild>
        <button
          type="button"
          className="flex h-8 items-center gap-2 rounded-[3px] border border-line bg-surface px-2.5 text-[12.5px] font-medium transition-colors hover:border-line-strong hover:bg-raised"
        >
          <StatusDot tone={live.length ? "ok" : "neutral"} />
          <span className="hidden tabular sm:inline">{live.length ? `${live.length} loaded` : "Idle"}</span>
          <span className="tabular sm:hidden">{live.length}</span>
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content align="end" sideOffset={8} collisionPadding={8} className="z-50 w-[min(20rem,calc(100vw-1rem))] max-h-[min(70dvh,28rem)] overflow-y-auto rounded-[4px] border border-line bg-surface p-2 shadow-pop data-[state=open]:animate-in">
          <div className="mb-1 border-b border-line px-2 pt-1 pb-2 text-xs font-medium text-muted">Running now</div>
          {live.length === 0 ? (
            <p className="px-2 pt-1 pb-2 text-[13px] text-muted">Nothing is loaded. Models load on demand when requested.</p>
          ) : (
            live.map((x) => {
              const label = x.model?.id ?? x.install_id;
              return (
                <div key={x.id} className="flex items-center gap-2 rounded-[2px] px-2 py-1.5 hover:bg-raised">
                  <StatusDot tone={x.state === "ready" ? (x.freed ? "warn" : "ok") : "accent"} />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-medium">{label}</div>
                    <div className="truncate text-xs text-muted">
                      {x.install_id} · {x.state === "starting" ? "loading…" : x.freed ? "memory freed" : "ready"}
                    </div>
                  </div>
                  {can("models.load") ? (
                    <Tooltip content="Unload">
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        loading={stop.isPending && stop.variables?.id === x.id}
                        onClick={() => stop.mutate({ id: x.id, label })}
                        aria-label={`Unload ${label}`}
                      >
                        <Square />
                      </Button>
                    </Tooltip>
                  ) : null}
                </div>
              );
            })
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

/** Running background tasks with progress. */
function TaskIndicator() {
  const { can } = useMe();
  const [open, setOpen] = useState(false);
  const tasks = useTasks({ status: "running", limit: 20 }, can("installs.read"));
  if (!can("installs.read")) return null;
  const running = tasks.data ?? [];
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger asChild>
        <Button variant="ghost" size="icon" aria-label="Background tasks" className="relative">
          <ListChecks />
          {running.length ? (
            <span className="absolute top-1 right-1 grid h-4 min-w-4 place-items-center rounded-[2px] bg-accent px-1 text-[10px] font-semibold text-accent-fg tabular">
              {running.length}
            </span>
          ) : null}
        </Button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content align="end" sideOffset={8} collisionPadding={8} className="z-50 w-[min(20rem,calc(100vw-1rem))] max-h-[min(70dvh,28rem)] overflow-y-auto rounded-[4px] border border-line bg-surface p-2 shadow-pop data-[state=open]:animate-in">
          <div className="mb-1 flex items-center justify-between border-b border-line px-2 pt-1 pb-2">
            <span className="text-xs font-medium text-muted">Background tasks</span>
            <Link to="/activity" onClick={() => setOpen(false)} className="text-xs font-medium text-accent hover:underline">
              All activity
            </Link>
          </div>
          {running.length === 0 ? (
            <p className="px-2 pt-1 pb-2 text-[13px] text-muted">Nothing running.</p>
          ) : (
            running.map((t) => (
              <div key={t.id} className="space-y-1.5 rounded-[2px] px-2 py-2">
                <div className="flex items-center justify-between gap-2 text-[13px]">
                  <span className="truncate font-medium">{t.title}</span>
                  <span className="shrink-0 text-xs text-muted tabular">{t.progress != null ? `${Math.round(t.progress * 100)}%` : ""}</span>
                </div>
                <Progress value={t.progress} label={t.title} />
                {t.step ? <div className="truncate text-xs text-muted">{t.step}</div> : null}
              </div>
            ))
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

function AccountMenu() {
  const { me } = useMe();
  const [theme, setTheme] = useTheme();
  const qc = useQueryClient();
  const name = me.account?.username ?? me.key?.name ?? "?";
  return (
    <Menu>
      <MenuTrigger asChild>
        <button
          type="button"
          className="grid size-8 place-items-center rounded-[3px] border border-line bg-surface text-[12.5px] font-semibold text-fg uppercase transition-colors hover:border-line-strong hover:bg-raised"
          aria-label="Account"
        >
          {name.slice(0, 1)}
        </button>
      </MenuTrigger>
      <MenuContent>
        <MenuLabel>
          {name}
          {me.account ? ` · ${me.account.role}` : " · API key"}
        </MenuLabel>
        <MenuSeparator />
        <MenuItem icon={<Sun />} onSelect={() => setTheme("light")}>
          Light {theme === "light" ? "✓" : ""}
        </MenuItem>
        <MenuItem icon={<Moon />} onSelect={() => setTheme("dark")}>
          Dark {theme === "dark" ? "✓" : ""}
        </MenuItem>
        <MenuItem icon={<Monitor />} onSelect={() => setTheme("system")}>
          Match system {theme === "system" ? "✓" : ""}
        </MenuItem>
        {me.kind === "account" ? (
          <>
            <MenuSeparator />
            <MenuItem
              icon={<LogOut />}
              onSelect={async () => {
                try {
                  await api.post("/auth/logout");
                } finally {
                  setCsrf("");
                  setTarget("");
                  resetPrefs();
                  qc.clear();
                  qc.invalidateQueries({ queryKey: ["auth"] });
                }
              }}
            >
              Sign out
            </MenuItem>
          </>
        ) : null}
      </MenuContent>
    </Menu>
  );
}

/** Picks the computer being managed (`?on=`) and rebuilds the screen when it changes. */
export function Shell() {
  const on = useSearch({ strict: false }).on ?? "";
  const [syncedOn, setSyncedOn] = useState<string | null>(null);
  // Align the API target before keyed ShellFrame mounts its queries without mutating during render.
  useLayoutEffect(() => {
    setTarget(on);
    setSyncedOn(on);
  }, [on]);
  const canReadSystem = useCan("system.read");
  const { linked, loaded } = useComputers();
  const navigate = useNavigate();
  const ready = usePrefsAndResume();
  const unknown = !!on && (!canReadSystem || (loaded && !linked.some((c) => c.id === on)));
  useEffect(() => {
    if (unknown) navigate({ to: ".", search: (p: { on?: string }) => ({ ...p, on: undefined }), replace: true });
  }, [unknown, navigate]);
  if (!ready || syncedOn !== on) {
    return (
      <div className="grid min-h-dvh place-items-center">
        <Spinner className="size-6" />
      </div>
    );
  }
  return <ShellFrame key={on} node={on} />;
}

function ShellFrame({ node }: { node: string }) {
  useEventStream(node);
  const palette = useCommandPalette();
  const [drawer, setDrawer] = useState(false);
  const path = useRouterState({ select: (s) => s.location.pathname });
  useEffect(() => setDrawer(false), [path]);

  return (
    <div className="flex min-h-dvh">
      <a
        href="#main"
        className="sr-only z-50 rounded-[3px] bg-surface px-3 py-2 shadow-pop focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
      >
        Skip to content
      </a>

      {/* Sidebar (desktop) */}
      <aside className="sticky top-0 hidden h-dvh w-56 shrink-0 flex-col border-r border-line bg-rail lg:flex">
        <div className="flex h-13 shrink-0 items-center border-b border-line px-3">
          <Brand />
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto px-3 py-4">
          <NavLinks />
        </div>
        <SidebarFooter />
      </aside>

      {/* Accessible Drawer (mobile) */}
      <Dialog.Root open={drawer} onOpenChange={setDrawer}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45 lg:hidden" />
          <Dialog.Content
            aria-label="Navigation menu"
            className="fixed inset-y-0 left-0 z-50 flex w-72 max-w-[85vw] flex-col border-r border-line bg-bg shadow-pop focus:outline-none data-[state=open]:animate-in lg:hidden"
          >
            <Dialog.Title className="sr-only">Navigation menu</Dialog.Title>
            <Dialog.Description className="sr-only">Navigate between sections of llbox</Dialog.Description>
            <div className="flex h-13 shrink-0 items-center justify-between border-b border-line px-3">
              <Brand />
              <Dialog.Close asChild>
                <Button variant="ghost" size="icon-sm" aria-label="Close menu">
                  <X />
                </Button>
              </Dialog.Close>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto px-3 py-4">
              <NavLinks onNavigate={() => setDrawer(false)} />
            </div>
            <SidebarFooter onNavigate={() => setDrawer(false)} />
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex h-13 items-center gap-1.5 sm:gap-2 border-b border-line bg-bg px-2.5 sm:px-4">
          <Button variant="ghost" size="icon" className="lg:hidden" onClick={() => setDrawer(true)} aria-label="Open menu">
            <MenuIcon />
          </Button>
          <button
            type="button"
            onClick={() => palette.setOpen(true)}
            aria-label="Search or jump to"
            className="flex h-8 max-sm:shrink-0 items-center gap-2 rounded-[3px] border border-line bg-surface px-2.5 text-[13px] text-muted transition-colors hover:border-line-strong max-sm:w-8 max-sm:justify-center max-sm:px-0 sm:min-w-0 sm:flex-1 sm:max-w-72"
          >
            <Search className="size-3.5 shrink-0" />
            <span className="min-w-0 flex-1 truncate text-left max-sm:hidden">Jump to model, engine, page…</span>
            <span className="hidden gap-0.5 sm:flex">
              <Kbd>⌘</Kbd>
              <Kbd>K</Kbd>
            </span>
          </button>
          <div className="ml-auto flex min-w-0 shrink items-center gap-1 sm:gap-1.5">
            <ComputerSwitcher />
            <LoadedPill />
            <TaskIndicator />
            <AccountMenu />
          </div>
        </header>
        <main id="main" tabIndex={-1} className="mx-auto w-full max-w-6xl flex-1 px-4 pt-6 pb-[max(0.75rem,env(safe-area-inset-bottom))] outline-none sm:px-6 lg:pt-7">
          <Outlet />
        </main>
      </div>
      <CommandPalette state={palette} />
      <KeyboardShortcuts />
    </div>
  );
}
