import { Fragment, type ReactNode } from "react";
import { Code, Table } from "@/components/ui/misc";
import { formatNumber } from "@/lib/utils";

/** Safe links only: http(s) or same-site paths. */
export function safeHref(u: string): string | null {
  const t = u.trim();
  // "//host" and "/\host" are protocol-relative in browsers: off-site.
  return /^(https?:\/\/|\/(?![\/\\]))/i.test(t) && !/[\s\x00-\x1f]/.test(t) ? t : null;
}

function inline(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  const re = /(`[^`]+`)|(\*\*[^*]+\*\*)|(\*[^*\s][^*]*\*)|(\[[^\]]+\]\([^)\s]+\))/g;
  let last = 0;
  let k = 0;
  for (const m of text.matchAll(re)) {
    const i = m.index ?? 0;
    if (i > last) out.push(text.slice(last, i));
    const t = m[0];
    if (m[1]) out.push(<code key={k++} className="rounded-[2px] bg-raised px-1 py-0.5 font-mono text-[0.9em]">{t.slice(1, -1)}</code>);
    else if (m[2]) out.push(<strong key={k++}>{t.slice(2, -2)}</strong>);
    else if (m[3]) out.push(<em key={k++}>{t.slice(1, -1)}</em>);
    else {
      const mm = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(t);
      const href = mm ? safeHref(mm[2]) : null;
      out.push(
        href ? (
          <a key={k++} href={href} target="_blank" rel="noopener noreferrer" className="text-accent underline underline-offset-2">
            {mm![1]}
          </a>
        ) : (
          t
        ),
      );
    }
    last = i + t.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

/** A small, safe markdown subset: headings, lists, code, bold/italic, links. No raw HTML. */
export function Markdown({ text }: { text: string }) {
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  const blocks: ReactNode[] = [];
  let i = 0;
  let k = 0;
  while (i < lines.length) {
    const l = lines[i];
    if (!l.trim()) {
      i++;
      continue;
    }
    if (l.startsWith("```")) {
      const code: string[] = [];
      i++;
      while (i < lines.length && !lines[i].startsWith("```")) code.push(lines[i++]);
      i++;
      blocks.push(<Code key={k++}>{code.join("\n")}</Code>);
      continue;
    }
    const h = /^(#{1,4})\s+(.*)$/.exec(l);
    if (h) {
      const cls = h[1].length <= 2 ? "text-[15px] font-semibold" : "text-[13.5px] font-semibold";
      blocks.push(<div key={k++} className={cls}>{inline(h[2])}</div>);
      i++;
      continue;
    }
    if (/^\s*([-*]|\d+\.)\s+/.test(l)) {
      const ordered = /^\s*\d+\./.test(l);
      const items: string[] = [];
      while (i < lines.length && /^\s*([-*]|\d+\.)\s+/.test(lines[i])) items.push(lines[i++].replace(/^\s*([-*]|\d+\.)\s+/, ""));
      const Tag = ordered ? "ol" : "ul";
      blocks.push(
        <Tag key={k++} className={`ml-5 space-y-0.5 ${ordered ? "list-decimal" : "list-disc"}`}>
          {items.map((t, j) => <li key={j}>{inline(t)}</li>)}
        </Tag>,
      );
      continue;
    }
    const para: string[] = [];
    while (i < lines.length && lines[i].trim() && !/^(```|#{1,4}\s|\s*([-*]|\d+\.)\s+)/.test(lines[i])) para.push(lines[i++]);
    blocks.push(<p key={k++}>{para.map((t, j) => <Fragment key={j}>{j ? <br /> : null}{inline(t)}</Fragment>)}</p>);
  }
  return <div className="space-y-2 text-[13.5px] leading-relaxed break-words">{blocks}</div>;
}

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);

export function cell(v: unknown): string {
  if (v == null) return "";
  if (typeof v === "number") return formatNumber(v, 3);
  if (typeof v === "object") return JSON.stringify(v);
  return String(v);
}

/** Arrays of objects become tables, plain objects key/value lists; anything else is JSON. */
export function DataTable({ data }: { data: unknown }) {
  if (Array.isArray(data) && data.length && data.every(isObj)) {
    const rows = data as Record<string, unknown>[];
    const cols = [...new Set(rows.flatMap((r) => Object.keys(r)))].slice(0, 12);
    return (
      <Table className="rounded-[3px] border border-line">
        <thead>
          <tr>{cols.map((c) => <th key={c}>{c}</th>)}</tr>
        </thead>
        <tbody>
          {rows.slice(0, 200).map((r, i) => (
            <tr key={i}>{cols.map((c) => <td key={c} className="max-w-64 truncate tabular" title={cell(r[c])}>{cell(r[c])}</td>)}</tr>
          ))}
        </tbody>
      </Table>
    );
  }
  if (Array.isArray(data) && data.every((x) => x == null || typeof x !== "object")) {
    return (
      <Table className="rounded-[3px] border border-line">
        <tbody>{data.slice(0, 200).map((x, i) => <tr key={i}><td className="tabular">{cell(x)}</td></tr>)}</tbody>
      </Table>
    );
  }
  if (isObj(data)) {
    return (
      <Table className="rounded-[3px] border border-line">
        <tbody>
          {Object.entries(data).map(([k, v]) => (
            <tr key={k}>
              <td className="w-1/3 text-muted">{k}</td>
              <td className="tabular break-words">{cell(v)}</td>
            </tr>
          ))}
        </tbody>
      </Table>
    );
  }
  return <Json data={data} />;
}

export function Json({ data }: { data: unknown }) {
  return <Code className="max-h-96">{JSON.stringify(data, null, 2) ?? String(data)}</Code>;
}

/** Find an image (data/http URL or base64 payload) anywhere inside a JSON value. */
export function findImage(v: unknown, depth = 0): string | null {
  if (depth > 6) return null;
  if (typeof v === "string") {
    if (/^data:image\//.test(v)) return v;
    if (/^https?:\/\/\S+\.(png|jpe?g|gif|webp|svg)(\?\S*)?$/i.test(v)) return v;
    if (v.length > 200 && /^[A-Za-z0-9+/=\s]+$/.test(v)) {
      if (v.startsWith("iVBOR")) return `data:image/png;base64,${v}`;
      if (v.startsWith("/9j/")) return `data:image/jpeg;base64,${v}`;
      if (v.startsWith("UklGR")) return `data:image/webp;base64,${v}`;
    }
    return null;
  }
  if (Array.isArray(v)) {
    for (const x of v) {
      const r = findImage(x, depth + 1);
      if (r) return r;
    }
  } else if (isObj(v)) {
    for (const x of Object.values(v)) {
      const r = findImage(x, depth + 1);
      if (r) return r;
    }
  }
  return null;
}

export function findNumber(v: unknown, depth = 0): number | null {
  if (typeof v === "number") return v;
  if (typeof v === "string" && v.trim() && Number.isFinite(Number(v))) return Number(v);
  if (depth > 4) return null;
  if (Array.isArray(v)) v = v[0];
  if (isObj(v)) for (const x of Object.values(v)) {
    const r = findNumber(x, depth + 1);
    if (r != null) return r;
  }
  return null;
}

export type ActionResult = { output: string; text: string; json?: unknown; status?: number };

/** Show an action's result by output kind (or an explicit render override). */
export function ResultView({ result, render }: { result: ActionResult; render?: string }) {
  const kind = render ?? result.output;
  const data = result.json ?? tryParse(result.text);
  switch (kind) {
    case "json":
      return data !== undefined ? <Json data={data} /> : <Code className="max-h-96">{result.text}</Code>;
    case "table":
      return data !== undefined ? <DataTable data={data} /> : <Code className="max-h-96">{result.text}</Code>;
    case "markdown":
      return <Markdown text={result.text} />;
    case "image": {
      const img = findImage(data) ?? findImage(result.text.trim());
      return img ? (
        <img src={img} alt="Result" className="max-h-96 max-w-full rounded-[3px] border border-line" />
      ) : (
        <Code className="max-h-96">{result.text || JSON.stringify(data, null, 2)}</Code>
      );
    }
    case "stat": {
      const n = findNumber(data) ?? findNumber(result.text.trim());
      return <div className="text-3xl font-semibold tabular">{n != null ? formatNumber(n, 3) : result.text || "—"}</div>;
    }
    case "log":
    case "text":
    case "toast":
    default:
      return result.text ? <Code className="max-h-96">{result.text}</Code> : <p className="text-[13px] text-muted">Done. Nothing to show.</p>;
  }
}

function tryParse(s: string): unknown {
  const t = s.trim();
  if (!t || (t[0] !== "{" && t[0] !== "[")) return undefined;
  try {
    return JSON.parse(t);
  } catch {
    return undefined;
  }
}
