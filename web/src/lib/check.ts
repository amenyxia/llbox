import { useEffect, useRef, useState } from "react";
import { request } from "@/lib/api";

/** One thing wrong at a place in a text (line and column count from 1; 0 = the whole text). */
export type Problem = { line?: number; column?: number; severity: "error" | "warning"; message: string };
export type CheckKind = "recipe" | "ini" | "policy";
export type CheckResult = { ok: boolean; problems: Problem[]; models?: string[] };

/** The text range a problem marks: from its column (or the first word) to the end of the line. */
export function problemRange(text: string, line: number, column?: number): { from: number; to: number } {
  const starts = [0];
  for (let i = 0; i < text.length; i++) if (text[i] === "\n") starts.push(i + 1);
  const n = Math.min(Math.max(line, 1), starts.length);
  const start = starts[n - 1];
  let end = n < starts.length ? starts[n] - 1 : text.length;
  if (end > start && text[end - 1] === "\r") end--;
  let from = start;
  if (column && column > 1) from = Math.min(start + column - 1, end);
  else while (from < end && (text[from] === " " || text[from] === "\t")) from++;
  if (from >= end) {
    // An empty or blank line: mark the line break so there is something to underline.
    return { from: start, to: Math.min(start + 1, text.length) };
  }
  return { from, to: end };
}

/**
 * Check what is being edited with the server, a moment after typing stops.
 * Nothing is saved. `extra` goes along with the text (e.g. the id a recipe
 * must keep). Returns the latest answer; it stays on screen while the next
 * check runs, and is empty if the check can't be made.
 */
export function useCheck(kind: CheckKind, text: string, opts: { enabled?: boolean; extra?: Record<string, unknown>; delay?: number } = {}) {
  const { enabled = true, delay = 500 } = opts;
  const [result, setResult] = useState<{ text: string; r: CheckResult } | null>(null);
  const extra = useRef(opts.extra);
  extra.current = opts.extra;
  const extraKey = JSON.stringify(opts.extra ?? null);

  useEffect(() => {
    if (!enabled) return;
    const ctl = new AbortController();
    const t = setTimeout(() => {
      request<CheckResult>("POST", `/check/${kind}`, { body: { text, ...extra.current }, signal: ctl.signal })
        .then((r) => setResult({ text, r }))
        .catch(() => undefined);
    }, delay);
    return () => {
      clearTimeout(t);
      ctl.abort();
    };
  }, [kind, text, enabled, delay, extraKey]);

  const settled = result != null && result.text === text;
  return {
    problems: enabled ? (result?.r.problems ?? []) : [],
    ok: result?.r.ok ?? true,
    models: result?.r.models,
    /** True while the shown answer is for older text. */
    stale: enabled && !settled,
    /** The text the shown answer was made for. */
    forText: result?.text ?? "",
    hasErrors: enabled && result != null && !result.r.ok,
  };
}
