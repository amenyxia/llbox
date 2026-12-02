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
/** The backup of a computer that this computer holds (when it was made, how big, whether it was too big to keep). */
export type Backup = { at: number; size: number; too_big?: boolean; hash?: string };
export type Peer = {
  id: string;
  name: string;
  url: string;
  /** Everything it says it can be reached at, preferred first. */
  addresses: string[] | null;
  /** Addresses chosen on this computer instead (empty: use the advertised ones). */
  pinned: string[] | null;
  /** The address that last answered as this computer. */
  in_use?: string;
  checked_at?: number;
  /** What went wrong the last time each address was tried. */
  address_errors?: Record<string, string>;
  /** How this computer talks to it: automatic, always encrypted, or never. */
  encryption?: "auto" | "always" | "off";
  /** Whether the address in use is reached encrypted. */
  in_use_encrypted?: boolean;
  /** It keeps a connection open to this computer, which sends it requests through it. */
  reverse_in?: boolean;
  /** This computer keeps a connection open to it (it can't reach this one directly). */
  reverse_out?: boolean;
  /** How it was last reached: at one of its addresses, through its own connection, or through another computer. */
  via?: "direct" | "reverse" | "relay";
  /** The computer its requests go through, when this one has no link to it of its own. */
  relay?: string;
  /** What apps put before a model name to use this computer ("d" for d:qwen3); empty until it is linked. */
  prefix?: string;
  /** "worker" for a machine that isn't fully trusted (a rented server); absent or "member" otherwise. */
  role?: string;
  public_key: string;
  added_at: number;
  revoked_at?: number;
  last_seen?: number;
  last_error?: string;
  descriptor?: Descriptor;
  /** When this computer last received that description (Unix ms). It is kept while the computer is offline. */
  descriptor_at?: number;
  /** The backup of this computer that is kept here. */
  backup?: Backup;
};
export type MeshStatus = {
  id: string;
  name: string;
  url: string;
  addresses: string[] | null;
  fingerprint: string;
  /** This computer's model prefix; empty until it is linked to another. */
  prefix?: string;
  revoked?: boolean;
  /** The backup this computer last made of itself. */
  backup?: Backup;
  self: Descriptor;
  peers: Peer[] | null;
};

/** A peer counts as online when we heard from it in the last 30 seconds. */
export const isOnline = (p: Peer, now = Date.now()) => !!p.last_seen && now - p.last_seen < 30_000;

export type AddressSuggestion = { address: string; kind: "home" | "vpn" };

/** The host part of an address, for short labels ("10.0.0.5" instead of "http://10.0.0.5:8470"). */
export function hostOf(address: string): string {
  try {
    return new URL(address).hostname.replace(/^\[|\]$/g, "");
  } catch {
    return address;
  }
}

/** Whether a host is on a private network (home, VPN) or this computer. */
export function isPrivateHost(host: string): boolean {
  if (host === "localhost" || host.endsWith(".local") || host.endsWith(".lan") || host.endsWith(".internal") || !host.includes(".")) return true;
  const m = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(host);
  if (!m) return false;
  const [a, b] = [Number(m[1]), Number(m[2])];
  return a === 10 || a === 127 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127) || (a === 169 && b === 254);
}
