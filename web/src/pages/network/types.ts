export type MeshModel = { model: string; install: string; protocols: string[]; loaded: boolean; busy: number };
export type MeshMount = { name: string; install: string; ui: string; running: boolean };
export type Descriptor = {
  id: string;
  name: string;
  version: string;
  os: string;
  arch: string;
  uptime: number;
  models: MeshModel[] | null;
  mounts: MeshMount[] | null;
  gpus: { name: string; vram: number }[] | null;
  ram: number;
  in_flight: number;
};
export type Peer = {
  id: string;
  name: string;
  url: string;
  public_key: string;
  added_at: number;
  revoked_at?: number;
  last_seen?: number;
  last_error?: string;
  descriptor?: Descriptor;
};
export type MeshStatus = {
  id: string;
  name: string;
  url: string;
  fingerprint: string;
  revoked?: boolean;
  self: Descriptor;
  peers: Peer[] | null;
};

/** A peer counts as online when we heard from it in the last 30 seconds. */
export const isOnline = (p: Peer, now = Date.now()) => !!p.last_seen && now - p.last_seen < 30_000;
