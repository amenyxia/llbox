import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import type { Install, Instance, SchedulerState, SystemInfo, Task, Model, Hardware, Telemetry } from "./types";

// Shared queries used across pages. Keys are arrays starting with a resource
// name so live events can invalidate them by prefix (see events.ts).

// Each hook takes `enabled` so callers can skip it when the signed-in account
// lacks the capability (otherwise every refetch logs a 403).

export const useSystem = (enabled = true) =>
  useQuery({ enabled, queryKey: ["status", "system"], queryFn: () => api.get<SystemInfo>("/system/info"), staleTime: 30_000 });

export const useHardware = (enabled = true) =>
  useQuery({ enabled, queryKey: ["status", "hardware"], queryFn: () => api.get<Hardware>("/system/hardware"), staleTime: 5 * 60_000 });

export const useTelemetry = (enabled = true, intervalMs = 3_000) =>
  useQuery({
    enabled,
    queryKey: ["status", "telemetry"],
    queryFn: () => api.get<Telemetry>("/system/telemetry"),
    refetchInterval: intervalMs,
    staleTime: 1_500,
  });

export const useInstances = (enabled = true) =>
  useQuery({
    enabled,
    queryKey: ["instances"],
    queryFn: async () => (await api.get<{ instances: Instance[] }>("/instances")).instances,
    refetchInterval: 15_000,
  });

export const useInstalls = (enabled = true) =>
  useQuery({ enabled, queryKey: ["installs"], queryFn: async () => (await api.get<{ installs: Install[] }>("/installs")).installs });

export const useModels = (install?: string, enabled = true) =>
  useQuery({
    enabled,
    queryKey: ["models", install ?? ""],
    queryFn: async () => (await api.get<{ models: Model[] }>("/models", { install })).models,
  });

export const useScheduler = (enabled = true) =>
  useQuery({ enabled, queryKey: ["scheduler"], queryFn: () => api.get<SchedulerState>("/scheduler"), refetchInterval: 15_000 });

export const useTasks = (filter: { status?: string; target?: string; kind?: string; limit?: number } = {}, enabled = true) =>
  useQuery({
    enabled,
    queryKey: ["tasks", filter],
    queryFn: async () => (await api.get<{ tasks: Task[] }>("/tasks", filter)).tasks,
  });

/** Instances that are up (starting or ready). */
export const isLive = (x: Instance) => x.state === "ready" || x.state === "starting";
