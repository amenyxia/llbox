import { createContext, useContext, useEffect, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, api, setCsrf, setUnauthorizedHandler } from "./api";
import type { Me } from "./types";

type AuthState =
  | { status: "loading" }
  | { status: "setup" } // first run: no owner yet
  | { status: "signed-out" }
  | { status: "error"; error: unknown; retry: () => void }
  | { status: "signed-in"; me: Me; can: (cap: string) => boolean };

const Ctx = createContext<AuthState>({ status: "loading" });

/** Resolves who is signed in (or whether first-run setup is needed). */
export function AuthProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["auth"],
    queryFn: async (): Promise<{ me?: Me; setup?: boolean }> => {
      try {
        const me = await api.get<Me>("/auth/me");
        setCsrf(me.csrf);
        return { me };
      } catch (e) {
        if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
          setCsrf("");
          const s = await api.get<{ needed: boolean }>("/setup");
          return { setup: s.needed };
        }
        throw e;
      }
    },
    staleTime: 5 * 60_000,
    retry: 1,
  });
  useEffect(() => {
    setUnauthorizedHandler(() => {
      setCsrf("");
      qc.invalidateQueries({ queryKey: ["auth"] });
    });
  }, [qc]);

  let state: AuthState = { status: "loading" };
  if (q.data?.me) {
    const caps = new Set(q.data.me.capabilities);
    state = { status: "signed-in", me: q.data.me, can: (c) => caps.has(c) };
  } else if (q.data?.setup) state = { status: "setup" };
  else if (q.data) state = { status: "signed-out" };
  else if (q.isError) state = { status: "error", error: q.error, retry: () => void q.refetch() };
  return <Ctx.Provider value={state}>{children}</Ctx.Provider>;
}

export function useAuth() {
  return useContext(Ctx);
}

/** The signed-in principal; only call inside the signed-in app. */
export function useMe() {
  const s = useAuth();
  if (s.status !== "signed-in") throw new Error("useMe outside the signed-in app");
  return s;
}

/** Whether the current user holds a capability (false while loading). */
export function useCan(cap: string) {
  const s = useAuth();
  return s.status === "signed-in" && s.can(cap);
}
