import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import type { Install, Instance, SchedulerState, SystemInfo, Task, Model, Hardware } from "./types";

// Shared queries used across pages. Keys are arrays starting with a resource
// name so live events can invalidate them by prefix (see events.ts).

export const useSystem = () =>
  useQuery({ queryKey: ["status", "system"], queryFn: () => api.get<SystemInfo>("/system/info"), staleTime: 30_000 });

export const useHardware = () =>
  useQuery({ queryKey: ["status", "hardware"], queryFn: () => api.get<Hardware>("/system/hardware"), staleTime: 5 * 60_000 });

export const useInstances = () =>
  useQuery({
    queryKey: ["instances"],
    queryFn: async () => (await api.get<{ instances: Instance[] }>("/instances")).instances,
    refetchInterval: 15_000,
  });

export const useInstalls = () =>
  useQuery({ queryKey: ["installs"], queryFn: async () => (await api.get<{ installs: Install[] }>("/installs")).installs });

export const useModels = (install?: string) =>
  useQuery({
    queryKey: ["models", install ?? ""],
    queryFn: async () => (await api.get<{ models: Model[] }>("/models", { install })).models,
  });

export const useScheduler = () =>
  useQuery({ queryKey: ["scheduler"], queryFn: () => api.get<SchedulerState>("/scheduler"), refetchInterval: 15_000 });

export const useTasks = (filter: { status?: string; target?: string; kind?: string; limit?: number } = {}) =>
  useQuery({
    queryKey: ["tasks", filter],
    queryFn: async () => (await api.get<{ tasks: Task[] }>("/tasks", filter)).tasks,
  });

/** Instances that are up (starting or ready). */
export const isLive = (x: Instance) => x.state === "ready" || x.state === "starting";
