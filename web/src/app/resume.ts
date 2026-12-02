import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useRouter, useRouterState } from "@tanstack/react-router";
import { api } from "@/lib/api";
import { useAuth, useCan } from "@/lib/auth";
import { useComputers } from "@/lib/managed";
import { hydratePrefs, lastPage, setLast, type ServerPrefs } from "@/lib/prefs";
import { adoptLegacyTheme } from "@/lib/theme";

/** How long the start page waits for the saved place before showing Home. */
const WAIT_MS = 2500;

/**
 * Loads the account's preferences and, when the app opens at the start page
 * (/ with nothing after it), goes to where the person last was, even if that
 * was on another computer. A deep link always wins. Afterwards it remembers
 * every page visited. Returns false while it is still deciding where to open.
 */
export function usePrefsAndResume(): boolean {
  const auth = useAuth();
  const account = auth.status === "signed-in" && auth.me.kind === "account";
  const router = useRouter();
  const href = useRouterState({ select: (s) => s.location.href });
  const atStart = useRef(account && router.state.location.pathname === "/" && !router.state.location.searchStr);
  const [deciding, setDeciding] = useState(atStart.current);
  const [hydrated, setHydrated] = useState(false);
  const startHref = useRef(href);
  const [going, setGoing] = useState(false); // navigating to the saved place

  const q = useQuery({
    enabled: account,
    queryKey: ["auth", "prefs"],
    queryFn: () => api.get<ServerPrefs>("/me/prefs"),
    staleTime: 60_000,
  });
  useEffect(() => {
    if (!q.data) return;
    hydratePrefs(q.data);
    adoptLegacyTheme(q.data.ui?.theme !== undefined);
    setHydrated(true);
  }, [q.data]);

  const canMesh = useCan("system.read");
  const { linked, loaded: meshLoaded } = useComputers();

  useEffect(() => {
    if (!deciding) return;
    const give = setTimeout(() => setDeciding(false), WAIT_MS);
    return () => clearTimeout(give);
  }, [deciding]);

  useEffect(() => {
    if (!deciding || going) return;
    if (q.isError) {
      setDeciding(false);
      return;
    }
    if (!hydrated) return;
    const path = lastPage()?.path;
    if (!path || path === "/") {
      setDeciding(false);
      return;
    }
    const u = new URL(path, "http://llbox.invalid");
    const on = u.searchParams.get("on");
    if (on && canMesh && !meshLoaded) return; // need to know whether that computer is there
    if (on && !(canMesh && linked.some((c) => c.id === on && c.online))) {
      u.searchParams.delete("on"); // offline or gone: this computer instead
    }
    const target = u.pathname + u.search;
    if (target === "/") {
      setDeciding(false);
      return;
    }
    router.history.replace(target);
    setGoing(true); // open once the router is there, so Home never flashes
  }, [deciding, going, hydrated, q.isError, canMesh, meshLoaded, linked, router]);

  useEffect(() => {
    if (going && href !== startHref.current) setDeciding(false);
  }, [going, href]);

  // Remember where the person is, once it's settled where they are opening.
  useEffect(() => {
    if (account && !deciding) setLast(href.split("#")[0]);
  }, [account, deciding, href]);

  return !deciding;
}
