import { useQuery } from "@tanstack/react-query";
import { api } from "./api";

export type Hourly = {
  kind: "rent" | "own";
  /** Rented: the provider's price per hour. */
  per_hour?: number;
  /** Own hardware: watts while working, watts idle (optional), electricity price per kWh. */
  watts_busy?: number;
  watts_idle?: number;
  kwh_price?: number;
};

export type Units = Record<string, number>;
export type ComputerPricing = { hourly?: Hourly; models?: Record<string, Units> };
export type Pricing = { computers: Record<string, ComputerPricing>; currency: string };

export const usePricing = (enabled = true) =>
  useQuery({ enabled, queryKey: ["pricing"], queryFn: () => api.get<Pricing>("/gateway/pricing") });

export type Estimate = {
  model: string;
  computer: string;
  computer_name: string;
  pp_per_sec?: number;
  tg_per_sec?: number;
  pp_source?: "measured" | "benchmark";
  tg_source?: "measured" | "benchmark";
  pp_requests?: number;
  tg_requests?: number;
  benchmark_at?: number;
  per_hour: number;
  per_million_in?: number;
  per_million_out?: number;
  per_million_cached?: number;
  reason?: string;
};
export type EstimateReport = {
  currency: string;
  estimates: Estimate[];
  cached_fraction: number;
  measure_days: number;
  min_requests: number;
  note: string;
};

export const useEstimates = (q: { model?: string; computer?: string } = {}, enabled = true) =>
  useQuery({
    enabled,
    queryKey: ["costs", "estimates", q.model ?? "", q.computer ?? ""],
    queryFn: () => api.get<EstimateReport>("/costs/estimates", q),
    refetchInterval: 60_000,
  });

export type ComputerCost = {
  computer: string;
  name: string;
  hourly?: Hourly;
  per_hour: number;
  busy_seconds: number;
  estimated: number;
  running: number;
};
export type CostSummary = { currency: string; from: string; to: string; hours: number; computers: ComputerCost[]; estimated: number; running: number };

/** An hour of work: what a rented computer charges, or the electricity of one hour busy. */
export const busyRate = (h?: Hourly) => (!h ? 0 : h.kind === "rent" ? (h.per_hour ?? 0) : ((h.watts_busy ?? 0) / 1000) * (h.kwh_price ?? 0));

/** Money with its currency and a sensible number of digits. */
export function money(v: number, currency: string): string {
  const digits = v === 0 ? 2 : v < 0.01 ? 4 : v < 1 ? 3 : 2;
  const n = v.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: digits });
  return currency.length <= 1 ? `${currency}${n}` : `${n} ${currency}`;
}

/** The sentence saying where a speed came from. */
export function speedSource(e: Estimate): string {
  const parts: string[] = [];
  if (e.tg_source === "measured") parts.push(`averaged over ${e.tg_requests} recent requests`);
  else if (e.tg_source === "benchmark" || e.pp_source === "benchmark") {
    parts.push(e.benchmark_at ? `from a benchmark on ${new Date(e.benchmark_at).toLocaleDateString()}` : "from a benchmark");
  }
  else if (e.pp_source === "measured") parts.push(`averaged over ${e.pp_requests} recent requests`);
  return parts.join(", ");
}
