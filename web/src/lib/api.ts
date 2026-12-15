// Thin client for the llbox management API (/api/v2). Cookie sessions carry
// a CSRF token that must accompany every unsafe request.

export class ApiError extends Error {
  status: number;
  code: string;
  body: unknown;
  constructor(status: number, code: string, message: string, body?: unknown) {
    super(message);
    this.status = status;
    this.code = code;
    this.body = body;
  }
}

let csrf = "";
export function setCsrf(token: string | undefined) {
  csrf = token ?? "";
}

type Query = Record<string, string | number | boolean | undefined | null>;

function withQuery(path: string, q?: Query) {
  if (!q) return path;
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) {
    if (v !== undefined && v !== null && v !== "") p.set(k, String(v));
  }
  const s = p.toString();
  return s ? `${path}${path.includes("?") ? "&" : "?"}${s}` : path;
}

// --- Managing another computer -------------------------------------------
// The computer being managed ("" = this one) comes from the ?on= address
// parameter. Calls for that computer's own things (engines, models, files,
// tasks, ...) are sent through /nodes/{id}/..., which the server forwards.
let target = "";
export const getTarget = () => target;
export const setTarget = (id: string) => {
  target = id;
};

/**
 * Paths that always run on THIS computer, whichever one is being managed:
 * sign-in, accounts/roles/keys/limits/usage/shares and catalogs (shared by
 * all computers), the mesh itself, and routing. Everything else is
 * node-local and follows the switcher.
 */
const LOCAL_ONLY = [
  "/auth", "/setup", "/nodes", "/mesh", "/network", "/accounts", "/roles", "/keys", "/limits", "/usage",
  "/shares", "/catalogs", "/library", "/capabilities", "/gateway", "/routes", "/stats", "/settings/features", "/costs", "/me", "/check",
];
// Preset activation state and actions are per-node even though they live under /library/ini.
const isNodeScopedLibrary = (path: string) => {
  const clean = path.split("?", 1)[0];
  return (
    clean === "/library/ini/active" ||
    clean === "/library/ini/deactivate" ||
    (/^\/library\/ini\/[^/]+\/activate$/.test(clean))
  );
};
const isLocalOnly = (path: string) =>
  !isNodeScopedLibrary(path) && LOCAL_ONLY.some((p) => path === p || path.startsWith(p + "/") || path.startsWith(p + "?"));

/** The full URL for an API path, aimed at the computer being managed. */
export function apiUrl(path: string, node = target): string {
  return `/api/v2${node && !isLocalOnly(path) ? `/nodes/${encodeURIComponent(node)}` : ""}${path}`;
}

let onUnauthorized: (() => void) | null = null;
/** Called when any request comes back 401 (session ended). */
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn;
}

export async function request<T = unknown>(
  method: string,
  path: string,
  opts: { body?: unknown; query?: Query; signal?: AbortSignal; raw?: boolean; keepalive?: boolean } = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && method !== "HEAD" && csrf) headers["X-CSRF-Token"] = csrf;
  const res = await fetch(withQuery(apiUrl(path), opts.query), {
    method,
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
    credentials: "same-origin",
    signal: opts.signal,
    keepalive: opts.keepalive,
  });
  if (opts.raw && res.ok) return (await res.text()) as T;
  const text = await res.text();
  let data: unknown = undefined;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string } })?.error;
    if (res.status === 401 && path !== "/auth/me" && !path.startsWith("/auth/login")) onUnauthorized?.();
    throw new ApiError(res.status, err?.code ?? `http_${res.status}`, err?.message ?? res.statusText, data);
  }
  return data as T;
}

/**
 * POST an SSE-streaming API endpoint, invoking `onEvent` for each parsed event.
 * Carries session cookies, CSRF header, and active remote-node targeting.
 */
export async function streamPost(
  path: string,
  body: unknown,
  onEvent: (event: string, data: unknown) => void,
  signal?: AbortSignal,
): Promise<void> {
  const headers: Record<string, string> = {
    Accept: "text/event-stream",
    "Content-Type": "application/json",
  };
  if (csrf) headers["X-CSRF-Token"] = csrf;
  const res = await fetch(apiUrl(path), {
    method: "POST",
    headers,
    body: JSON.stringify(body),
    credentials: "same-origin",
    signal,
  });
  if (!res.ok) {
    const text = await res.text();
    let parsed: unknown;
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = text;
    }
    const err = (parsed as { error?: { code?: string; message?: string } })?.error;
    if (res.status === 401) onUnauthorized?.();
    throw new ApiError(res.status, err?.code ?? `http_${res.status}`, err?.message ?? res.statusText, parsed);
  }
  const reader = res.body?.getReader();
  if (!reader) return;
  const dec = new TextDecoder();
  let buf = "";
  let eventName = "message";
  const dispatch = (rawEvent: string, rawData: string) => {
    if (!rawData) return;
    let payload: unknown = rawData;
    try {
      payload = JSON.parse(rawData);
    } catch {
      /* keep raw string */
    }
    onEvent(rawEvent, payload);
  };
  const parseBlock = (block: string) => {
    eventName = "message";
    const dataLines: string[] = [];
    for (const line of block.split("\n")) {
      if (line.startsWith("event:")) eventName = line.slice(6).trim();
      else if (line.startsWith("data:")) dataLines.push(line.slice(5).trimStart());
    }
    dispatch(eventName, dataLines.join("\n"));
  };
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buf += dec.decode(value, { stream: true });
    let idx: number;
    while ((idx = buf.indexOf("\n\n")) !== -1) {
      const block = buf.slice(0, idx);
      buf = buf.slice(idx + 2);
      parseBlock(block);
    }
  }
  buf += dec.decode();
  if (buf.trim()) parseBlock(buf);
}

export const api = {
  get: <T = unknown>(path: string, query?: Query, signal?: AbortSignal) => request<T>("GET", path, { query, signal }),
  post: <T = unknown>(path: string, body?: unknown, query?: Query) => request<T>("POST", path, { body, query }),
  put: <T = unknown>(path: string, body?: unknown, query?: Query) => request<T>("PUT", path, { body, query }),
  patch: <T = unknown>(path: string, body?: unknown, keepalive?: boolean) => request<T>("PATCH", path, { body, keepalive }),
  del: <T = unknown>(path: string) => request<T>("DELETE", path),
  text: (path: string, query?: Query) => request<string>("GET", path, { query, raw: true }),
};

/** A readable message for any thrown value. */
export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    const cap = /^missing capability (\S+)$/.exec(e.message ?? "");
    if (e.status === 403 && cap) return `Your account isn't allowed to do this (it needs the "${cap[1]}" permission). Ask an admin.`;
    return e.message || `Request failed (${e.status})`;
  }
  if (e instanceof Error) return e.message;
  return String(e);
}

/** Encode one path segment (ids may contain ':' '+' '/'). */
export const seg = (s: string) => encodeURIComponent(s);
