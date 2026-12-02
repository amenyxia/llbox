import { useQuery } from "@tanstack/react-query";
import { api } from "./api";

/**
 * Optional features (DESIGN §16): things most people never need, hidden until
 * you turn them on in Settings → Features (each person has their own switches). Off only hides screens; the API works the
 * same either way. The list mirrors internal/features/features.go.
 */
export const FEATURES = [
  { name: "costs", title: "Costs & pricing", description: "Cost estimates, pricing per computer, and cheapest/fastest routing." },
  { name: "limits", title: "Limits & spend caps", description: "Cap how much each API key can use per minute, day or month, in requests, tokens or money." },
  { name: "macros", title: "Macros in settings", description: "Use ${{ }} expressions in model settings so one setting can adapt to the computer it runs on." },
  { name: "linking", title: "Linking computers", description: "Connect your computers into one group so they share models, keys and usage (adds the Network page)." },
  { name: "workers", title: "Workers", description: "Let a computer you don't fully trust do the work without seeing your keys or settings." },
  { name: "customize", title: "Actions & panel editing", description: "Reorder, hide and pin the panels and actions on an engine's page." },
  { name: "raw_flags", title: "Raw engine flags", description: "Show every engine setting and a box for typing flags the lists don't know." },
] as const;

export type FeatureName = (typeof FEATURES)[number]["name"];

export type FeatureState = {
  name: FeatureName;
  title: string;
  description: string;
  /** The switch. */
  enabled: boolean;
  /** Something already depends on it. */
  in_use: boolean;
  reason?: string;
  /** On, or in use: what the screens show. */
  effective: boolean;
  /** The feature's effect on the server is active (any account has it on, or it is in use). */
  server_on: boolean;
  server_reason?: string;
};

export const useFeatureStates = () =>
  useQuery({
    queryKey: ["features"],
    queryFn: async () => (await api.get<{ features: FeatureState[] }>("/settings/features")).features,
    staleTime: 60_000,
  });

/** Features that also do something on the server (not just show screens). */
export const SERVER_FEATURES: FeatureName[] = ["costs"];

/** Whether a feature's screens show (its switch is on, or something uses it). */
export function useFeature(name: FeatureName): boolean {
  const q = useFeatureStates();
  return !!q.data?.find((f) => f.name === name)?.effective;
}

/** A lookup for several features at once (nav items, palette entries). */
export function useFeaturesOn() {
  const q = useFeatureStates();
  return (name: FeatureName) => !!q.data?.find((f) => f.name === name)?.effective;
}
