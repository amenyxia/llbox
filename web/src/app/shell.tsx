import { useEffect, useState, type ReactNode } from "react";
import { Link, Outlet, useNavigate, useRouterState, useSearch } from "@tanstack/react-router";
import * as Popover from "@radix-ui/react-popover";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Activity, Boxes, Cpu, FolderOpen, Home, KeyRound, LogOut, Menu as MenuIcon, Monitor, Moon, Network, Search,
  Settings, Square, Store, Sun, X, Zap, ListChecks,
} from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg, setTarget } from "@/lib/api";
import { useMe } from "@/lib/auth";
import { useEventStream } from "@/lib/events";
import { useFeaturesOn, type FeatureName } from "@/lib/features";
import { isLive, useInstances, useSystem, useTasks } from "@/lib/queries";
import { useComputers } from "@/lib/managed";
import { resetPrefs } from "@/lib/prefs";
import { useTheme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { StatusDot } from "@/components/ui/badge";
import { Kbd, Progress, Spinner } from "@/components/ui/misc";
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { ComputerSwitcher } from "@/components/computer-switcher";
import { ManagingBanner, SharedNote } from "@/components/remote";
import { CommandPalette, useCommandPalette } from "./palette";
import { usePrefsAndResume } from "./resume";

type NavItem = { to: string; label: string; icon: ReactNode; cap?: string; exact?: boolean; feature?: FeatureName };

export const NAV: { section?: string; items: NavItem[] }[] = [
  { items: [{ to: "/", label: "Home", icon: <Home />, exact: true }] },
  {
    section: "Run",
    items: [
      { to: "/models", label: "Models", icon: <Boxes />, cap: "models.read" },
      { to: "/files", label: "Files & downloads", icon: <FolderOpen />, cap: "files.read" },
      { to: "/engines", label: "Engines", icon: <Cpu />, cap: "installs.read" },
      { to: "/catalog", label: "Catalog", icon: <Store />, cap: "installs.read" },
    ],
  },
  {
    section: "Manage",
    items: [
      { to: "/activity", label: "Activity", icon: <Activity /> },
      { to: "/network", label: "Network", icon: <Network />, cap: "system.read", feature: "linking" },
      { to: "/access", label: "Access", icon: <KeyRound />, cap: "keys.manage" },
      { to: "/settings", label: "Settings", icon: <Settings /> },
    ],
  },
];

function NavLinks({ onNavigate }: { onNavigate?: () => void }) {
  const { can } = useMe();
  const on = useFeaturesOn();
  const path = useRouterState({ select: (s) => s.location.pathname });
  return (
    <nav className="flex flex-col gap-4">
      {NAV.map((group, i) => {
        const items = group.items.filter((it) => (!it.cap || can(it.cap)) && (!it.feature || on(it.feature)));
        if (!items.length) return null;
        return (
          <div key={i} className="flex flex-col gap-0.5">
            {group.section ? (
              <div className="px-2.5 pb-1 text-[11px] font-medium tracking-wide text-faint uppercase">{group.section}</div>
            ) : null}
            {items.map((it) => {
              const active = it.exact ? path === it.to : path === it.to || path.startsWith(it.to + "/");
              return (
                <Link
                  key={it.to}
                  to={it.to}
                  onClick={onNavigate}
                  className={cn(
                    "flex h-8 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium transition-colors [&_svg]:size-4",
                    active ? "bg-surface text-fg shadow-card ring-1 ring-line" : "text-muted hover:bg-raised hover:text-fg",
                  )}
                >
                  <span className={active ? "text-accent" : ""}>{it.icon}</span>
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

function Brand() {
  const { can } = useMe();
  const sys = useSystem(can("system.read"));
  return (
    <Link to="/" className="flex items-center gap-2.5 px-2.5">
      <div className="grid size-7 place-items-center rounded-lg bg-accent text-accent-fg shadow-sm">
        <Zap className="size-4" />
      </div>
      <div className="min-w-0 leading-tight">
        <div className="text-[14px] font-semibold">llbox</div>
        <div className="truncate text-[11.5px] text-muted">{sys.data?.node ?? "…"}</div>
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
    mutationFn: (id: string) => api.post(`/instances/${id.split("/").map(seg).join("/")}/stop`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["instances"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  if (!can("models.read")) return null;
  const live = (inst.data ?? []).filter(isLive);
  return (
    <Popover.Root>
      <Popover.Trigger asChild>
        <button className="flex h-8 items-center gap-2 rounded-full border border-line bg-surface px-3 text-[13px] font-medium hover:bg-raised">
          <StatusDot tone={live.length ? "ok" : "neutral"} pulse={live.some((x) => x.state === "starting")} />
          <span className="hidden sm:inline">{live.length ? `${live.length} loaded` : "Nothing loaded"}</span>
          <span className="sm:hidden">{live.length}</span>
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content align="end" sideOffset={8} className="z-50 w-80 rounded-xl border border-line bg-surface p-2 shadow-pop data-[state=open]:animate-in">
          <div className="px-2 pt-1 pb-2 text-xs font-medium text-muted">Running now</div>
          {live.length === 0 ? (
            <p className="px-2 pb-2 text-[13px] text-muted">Nothing is loaded. Models load automatically when they're used.</p>
          ) : (
            live.map((x) => (
              <div key={x.id} className="flex items-center gap-2 rounded-lg px-2 py-1.5 hover:bg-raised">
                <StatusDot tone={x.state === "ready" ? (x.freed ? "warn" : "ok") : "accent"} pulse={x.state === "starting"} />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[13px] font-medium">{x.model?.id ?? x.install_id}</div>
                  <div className="truncate text-xs text-muted">
                    {x.install_id} · {x.state === "starting" ? "loading…" : x.freed ? "memory freed" : "ready"}
                  </div>
                </div>
                {can("models.load") ? (
                  <Tooltip content="Unload">
                    <Button size="icon-sm" variant="ghost" loading={stop.isPending && stop.variables === x.id} onClick={() => stop.mutate(x.id)} aria-label="Unload">
                      <Square />
                    </Button>
                  </Tooltip>
                ) : null}
              </div>
            ))
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

/** Running background tasks with progress. */
function TaskIndicator() {
  const { can } = useMe();
  const tasks = useTasks({ status: "running", limit: 20 }, can("installs.read"));
  if (!can("installs.read")) return null;
  const running = tasks.data ?? [];
  return (
    <Popover.Root>
      <Popover.Trigger asChild>
        <Button variant="ghost" size="icon" aria-label="Tasks" className="relative">
          <ListChecks />
          {running.length ? (
            <span className="absolute top-1 right-1 grid h-4 min-w-4 place-items-center rounded-full bg-accent px-1 text-[10px] font-semibold text-accent-fg">
              {running.length}
            </span>
          ) : null}
        </Button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content align="end" sideOffset={8} className="z-50 w-80 rounded-xl border border-line bg-surface p-2 shadow-pop data-[state=open]:animate-in">
          <div className="flex items-center justify-between px-2 pt-1 pb-2">
            <span className="text-xs font-medium text-muted">Background tasks</span>
            <Link to="/activity" className="text-xs text-accent hover:underline">
              All activity
            </Link>
          </div>
          {running.length === 0 ? (
            <p className="px-2 pb-2 text-[13px] text-muted">Nothing running.</p>
          ) : (
            running.map((t) => (
              <div key={t.id} className="space-y-1.5 rounded-lg px-2 py-2">
                <div className="flex items-center justify-between gap-2 text-[13px]">
                  <span className="truncate font-medium">{t.title}</span>
                  <span className="shrink-0 text-xs text-muted tabular">{t.progress != null ? `${Math.round(t.progress * 100)}%` : ""}</span>
                </div>
                <Progress value={t.progress} />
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
        <button className="grid size-8 place-items-center rounded-full bg-accent-soft text-[13px] font-semibold text-accent uppercase hover:brightness-95" aria-label="Account">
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

/** Pages that always show this computer's shared data, whichever one is selected. */
const SHARED_PAGES = ["/network", "/access"];

/** Picks the computer being managed (`?on=`) and rebuilds the screen when it changes. */
export function Shell() {
  const on = useSearch({ strict: false }).on ?? "";
  // Before any child renders, so its first request already goes to the right computer.
  setTarget(on);
  const { linked, loaded } = useComputers();
  const navigate = useNavigate();
  const ready = usePrefsAndResume();
  const unknown = !!on && loaded && !linked.some((c) => c.id === on);
  useEffect(() => {
    // A stale or mistyped address: fall back to this computer.
    if (unknown) navigate({ to: ".", search: (p: { on?: string }) => ({ ...p, on: undefined }), replace: true });
  }, [unknown, navigate]);
  if (!ready) {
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
  useEffect(() => {
    if (!drawer) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setDrawer(false);
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [drawer]);

  return (
    <div className="flex min-h-dvh">
      <a
        href="#main"
        className="sr-only z-50 rounded-lg bg-surface px-3 py-2 shadow-pop focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
      >
        Skip to content
      </a>
      {/* Sidebar (desktop) */}
      <aside className="sticky top-0 hidden h-dvh w-60 shrink-0 flex-col gap-6 border-r border-line bg-bg px-3 py-4 lg:flex">
        <Brand />
        <div className="min-h-0 flex-1 overflow-y-auto">
          <NavLinks />
        </div>
      </aside>

      {/* Drawer (mobile) */}
      {drawer ? (
        <div className="fixed inset-0 z-40 lg:hidden">
          <div className="absolute inset-0 bg-black/40" onClick={() => setDrawer(false)} />
          <aside className="absolute inset-y-0 left-0 flex w-72 flex-col gap-6 bg-bg px-3 py-4 shadow-pop animate-in">
            <div className="flex items-center justify-between">
              <Brand />
              <Button variant="ghost" size="icon-sm" onClick={() => setDrawer(false)} aria-label="Close menu">
                <X />
              </Button>
            </div>
            <NavLinks onNavigate={() => setDrawer(false)} />
          </aside>
        </div>
      ) : null}

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex h-14 items-center gap-2 border-b border-line bg-bg/85 px-4 backdrop-blur-md">
          <Button variant="ghost" size="icon" className="lg:hidden" onClick={() => setDrawer(true)} aria-label="Menu">
            <MenuIcon />
          </Button>
          <button
            onClick={() => palette.setOpen(true)}
            aria-label="Search or jump to"
            className="flex h-8 max-sm:shrink-0 items-center gap-2 rounded-lg border border-line bg-surface px-2.5 text-[13px] text-faint hover:border-line-strong max-sm:w-8 max-sm:justify-center max-sm:px-0 sm:w-full sm:max-w-80"
          >
            <Search className="size-4" />
            <span className="flex-1 text-left max-sm:hidden">Search or jump to…</span>
            <span className="hidden gap-0.5 sm:flex">
              <Kbd>⌘</Kbd>
              <Kbd>K</Kbd>
            </span>
          </button>
          <div className="ml-auto flex items-center gap-1.5">
            <ComputerSwitcher />
            <LoadedPill />
            <TaskIndicator />
            <AccountMenu />
          </div>
        </header>
        <main id="main" tabIndex={-1} className="mx-auto outline-none  w-full max-w-6xl flex-1 px-4 py-6 sm:px-6 lg:py-8">
          <ManagingBanner />
          {SHARED_PAGES.includes(path) ? <SharedNote /> : null}
          <Outlet />
        </main>
      </div>
      <CommandPalette state={palette} />
    </div>
  );
}

