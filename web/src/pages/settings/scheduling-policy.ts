export type GroupMode = "swap" | "exclusive" | "persistent" | "shared";
export type EvictVia = "free" | "stop";
export type SelectorKind = "runner" | "service";

export const GROUP_MODES: readonly GroupMode[] = ["swap", "exclusive", "persistent", "shared"];

export type PolicyGroup = {
  name: string;
  mode: GroupMode;
  members: string[];
};

export type Selector = {
  group?: string;
  target?: string;
  kind?: SelectorKind;
};

export type EvictWhen =
  | { kind: "any" }
  | { kind: "target"; pattern: string }
  | { kind: "kind"; value: SelectorKind }
  | { kind: "group"; group: string };

export type EvictRule = {
  type: "evict";
  when: EvictWhen;
  target: Selector;
  via?: EvictVia;
};

export type IdleRule = {
  type: "idle";
  target: Selector;
  after: string;
  via?: EvictVia;
};

export type MaxLoadedRule = {
  type: "max_loaded";
  maxLoaded: number;
  whenRaw?: string;
};

export type PolicyRule = EvictRule | IdleRule | MaxLoadedRule;

export type PolicyClaim = {
  pattern: string;
  resources: Array<{ resource: string; size: string }>;
};

export type PolicyPrefer = {
  pattern: string;
  via: EvictVia;
};

export type VisualPolicy = {
  groups: PolicyGroup[];
  rules: PolicyRule[];
  reserve: Array<{ resource: string; size: string }>;
  priority: Array<{ pattern: string; priority: number }>;
  claims: PolicyClaim[];
  prefer: PolicyPrefer[];
};

export type ParsePolicyResult = {
  policy: VisualPolicy;
  unsupported: boolean;
  unsupportedReasons: string[];
};

export function emptyVisualPolicy(): VisualPolicy {
  return {
    groups: [],
    rules: [],
    reserve: [],
    priority: [],
    claims: [],
    prefer: [],
  };
}

export function isValidGroupName(name: string): boolean {
  return /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name);
}

export function isValidResourceName(name: string): boolean {
  return /^(ram|gpu[0-9]{1,2})$/.test(name);
}

/**
 * Matches a policy target pattern against candidate instance names
 * (mirroring Go's `sched.match` / `path.Match` semantics).
 */
export function matchesPattern(pattern: string, names: string[]): boolean {
  if (!pattern) return false;
  const rx = globToRegex(pattern);
  for (const n of names) {
    if (!n) continue;
    if (pattern === n) return true;
    if (rx && rx.test(n)) return true;
  }
  return false;
}

function globToRegex(pattern: string): RegExp | null {
  let out = "^";
  for (let i = 0; i < pattern.length; i++) {
    const ch = pattern[i];
    if (ch === "\\") {
      if (i + 1 >= pattern.length) return null;
      out += escapeRegex(pattern[++i]);
    } else if (ch === "*") {
      out += "[^/]*";
    } else if (ch === "?") {
      out += "[^/]";
    } else if (ch === "[") {
      const close = findCharClassEnd(pattern, i + 1);
      if (close === -1) return null;
      let inner = pattern.slice(i + 1, close);
      if (inner.startsWith("!")) inner = "^" + inner.slice(1);
      out += "[" + inner + "]";
      i = close;
    } else {
      out += escapeRegex(ch);
    }
  }
  out += "$";
  try {
    return new RegExp(out);
  } catch {
    return null;
  }
}

function findCharClassEnd(pattern: string, start: number): number {
  let i = start;
  if (i < pattern.length && (pattern[i] === "^" || pattern[i] === "!")) i++;
  if (i < pattern.length && pattern[i] === "]") i++;
  while (i < pattern.length) {
    if (pattern[i] === "\\" && i + 1 < pattern.length) {
      i += 2;
      continue;
    }
    if (pattern[i] === "]") return i;
    i++;
  }
  return -1;
}

function escapeRegex(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

// ---------------------------------------------------------------------------
// Zero-dependency YAML subset parser for sched.Policy
// ---------------------------------------------------------------------------

type YamlNode = string | number | boolean | null | YamlNode[] | { [key: string]: YamlNode };

type Line = { indent: number; text: string };

class YamlParseError extends Error {}

function hasUnsupportedYamlSyntax(src: string): string | null {
  const lines = src.split(/\r?\n/);
  for (const rawLine of lines) {
    const stripped = stripComment(rawLine).trim();
    if (!stripped) continue;
    if (stripped === "---" || stripped === "...") {
      return "YAML document markers (--- / ...) are not supported in visual mode";
    }
    if (hasUnquotedPattern(stripped, /(^|[\s[{,])&[A-Za-z0-9_-]+/)) {
      return "YAML anchors (&) are not supported in visual mode";
    }
    if (hasUnquotedPattern(stripped, /(^|[\s[{,])\*[A-Za-z0-9_-]+/)) {
      return "YAML aliases (*) are not supported in visual mode";
    }
    if (hasUnquotedPattern(stripped, /(^|[\s{,])<<\s*:/)) {
      return "YAML merge keys (<<:) are not supported in visual mode";
    }
    if (hasUnquotedPattern(stripped, /(^|[\s[{,])![A-Za-z0-9_!-]+/)) {
      return "YAML tags (!) are not supported in visual mode";
    }
    if (hasUnquotedPattern(stripped, /:\s*[|>][+-]?\d*\s*$/)) {
      return "YAML multi-line block scalars (| / >) are not supported in visual mode";
    }
  }
  return null;
}

function hasUnquotedPattern(line: string, re: RegExp): boolean {
  let out = "";
  let quote: "'" | '"' | null = null;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quote === "'") {
      if (ch === "'" && line[i + 1] === "'") {
        i++;
        continue;
      }
      if (ch === "'") quote = null;
      out += " ";
      continue;
    }
    if (quote === '"') {
      if (ch === "\\" && i + 1 < line.length) {
        i++;
        out += "  ";
        continue;
      }
      if (ch === '"') quote = null;
      out += " ";
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      out += " ";
      continue;
    }
    out += ch;
  }
  return re.test(out);
}

function stripComment(line: string): string {
  let quote: "'" | '"' | null = null;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quote === "'") {
      if (ch === "'" && line[i + 1] === "'") {
        i++;
        continue;
      }
      if (ch === "'") quote = null;
      continue;
    }
    if (quote === '"') {
      if (ch === "\\" && i + 1 < line.length) {
        i++;
        continue;
      }
      if (ch === '"') quote = null;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      continue;
    }
    if (ch === "#" && (i === 0 || /\s/.test(line[i - 1]))) {
      return line.slice(0, i);
    }
  }
  return line;
}

function countFlowDepth(text: string): number {
  let depth = 0;
  let quote: "'" | '"' | null = null;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (quote === "'") {
      if (ch === "'" && text[i + 1] === "'") i++;
      else if (ch === "'") quote = null;
      continue;
    }
    if (quote === '"') {
      if (ch === "\\" && i + 1 < text.length) i++;
      else if (ch === '"') quote = null;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      continue;
    }
    // Avoid counting ${{ ... }} expression braces as YAML flow mappings
    if (ch === "$" && text[i + 1] === "{" && text[i + 2] === "{") {
      const end = text.indexOf("}}", i + 3);
      if (end !== -1) {
        i = end + 1;
        continue;
      }
    }
    if (ch === "{" || ch === "[") depth++;
    else if (ch === "}" || ch === "]") depth--;
  }
  return depth;
}

function tokenizeLines(src: string): Line[] {
  const rawLines = src.split(/\r?\n/);
  const out: Line[] = [];
  let i = 0;
  while (i < rawLines.length) {
    const clean = stripComment(rawLines[i]).replace(/\s+$/, "");
    if (!clean.trim()) {
      i++;
      continue;
    }
    let indent = 0;
    while (indent < clean.length && clean[indent] === " ") indent++;
    if (clean[indent] === "\t") {
      throw new YamlParseError("Tab indentation is not valid YAML");
    }
    let text = clean.slice(indent);
    // Join multiline flow expressions `{ ... }` or `[ ... ]`
    let depth = countFlowDepth(text);
    while (depth > 0 && i + 1 < rawLines.length) {
      i++;
      const nextClean = stripComment(rawLines[i]).trim();
      if (!nextClean) continue;
      text += " " + nextClean;
      depth = countFlowDepth(text);
    }
    if (depth !== 0) {
      throw new YamlParseError("Unclosed flow bracket in YAML");
    }
    out.push({ indent, text });
    i++;
  }
  return out;
}

function findUnquotedColon(text: string): number {
  let quote: "'" | '"' | null = null;
  let flow = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (quote === "'") {
      if (ch === "'" && text[i + 1] === "'") i++;
      else if (ch === "'") quote = null;
      continue;
    }
    if (quote === '"') {
      if (ch === "\\" && i + 1 < text.length) i++;
      else if (ch === '"') quote = null;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      continue;
    }
    if (ch === "$" && text[i + 1] === "{" && text[i + 2] === "{") {
      const end = text.indexOf("}}", i + 3);
      if (end !== -1) {
        i = end + 1;
        continue;
      }
    }
    if (ch === "{" || ch === "[") flow++;
    else if (ch === "}" || ch === "]") flow--;
    else if (ch === ":" && flow === 0 && (i + 1 === text.length || /\s/.test(text[i + 1]))) {
      return i;
    }
  }
  return -1;
}

function parseScalar(raw: string): YamlNode {
  const s = raw.trim();
  if (!s) return null;
  if (s.startsWith("'") && s.endsWith("'") && s.length >= 2) {
    return s.slice(1, -1).replace(/''/g, "'");
  }
  if (s.startsWith('"') && s.endsWith('"') && s.length >= 2) {
    return unescapeDoubleQuoted(s.slice(1, -1));
  }
  if (s === "null" || s === "~") return null;
  if (s === "true") return true;
  if (s === "false") return false;
  if (/^-?\d+$/.test(s)) {
    const n = Number.parseInt(s, 10);
    if (Number.isSafeInteger(n)) return n;
  }
  if (/^-?\d+\.\d+$/.test(s)) {
    const f = Number.parseFloat(s);
    if (Number.isFinite(f)) return f;
  }
  return s;
}

function unescapeDoubleQuoted(inner: string): string {
  let out = "";
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i];
    if (ch !== "\\" || i + 1 >= inner.length) {
      out += ch;
      continue;
    }
    const next = inner[++i];
    switch (next) {
      case "\\":
        out += "\\";
        break;
      case '"':
        out += '"';
        break;
      case "n":
        out += "\n";
        break;
      case "r":
        out += "\r";
        break;
      case "t":
        out += "\t";
        break;
      case "/":
        out += "/";
        break;
      default:
        out += next;
        break;
    }
  }
  return out;
}

class FlowParser {
  private pos = 0;
  constructor(private readonly src: string) {}

  parse(): YamlNode {
    this.skipWs();
    const v = this.parseValue();
    this.skipWs();
    if (this.pos < this.src.length) {
      throw new YamlParseError(`Unexpected trailing content in flow value: ${this.src.slice(this.pos)}`);
    }
    return v;
  }

  private skipWs() {
    while (this.pos < this.src.length && /\s/.test(this.src[this.pos])) this.pos++;
  }

  private parseValue(): YamlNode {
    this.skipWs();
    if (this.pos >= this.src.length) return null;
    const ch = this.src[this.pos];
    if (ch === "{") return this.parseObject();
    if (ch === "[") return this.parseArray();
    if (ch === "'" || ch === '"') return this.parseQuoted();
    return this.parsePlain();
  }

  private parseQuoted(): string {
    const quote = this.src[this.pos++];
    const start = this.pos;
    if (quote === "'") {
      while (this.pos < this.src.length) {
        if (this.src[this.pos] === "'") {
          if (this.src[this.pos + 1] === "'") {
            this.pos += 2;
            continue;
          }
          const raw = this.src.slice(start, this.pos);
          this.pos++;
          return raw.replace(/''/g, "'");
        }
        this.pos++;
      }
      throw new YamlParseError("Unterminated single-quoted string");
    }
    while (this.pos < this.src.length) {
      if (this.src[this.pos] === "\\") {
        this.pos += 2;
        continue;
      }
      if (this.src[this.pos] === '"') {
        const raw = this.src.slice(start, this.pos);
        this.pos++;
        return unescapeDoubleQuoted(raw);
      }
      this.pos++;
    }
    throw new YamlParseError("Unterminated double-quoted string");
  }

  private parsePlain(): YamlNode {
    const start = this.pos;
    while (this.pos < this.src.length) {
      const ch = this.src[this.pos];
      if (ch === "$" && this.src[this.pos + 1] === "{" && this.src[this.pos + 2] === "{") {
        const end = this.src.indexOf("}}", this.pos + 3);
        if (end !== -1) {
          this.pos = end + 2;
          continue;
        }
      }
      if (ch === "," || ch === "]" || ch === "}" || ch === ":") {
        if (ch === ":" && this.pos + 1 < this.src.length && !/[\s,\]}]/.test(this.src[this.pos + 1])) {
          this.pos++;
          continue;
        }
        break;
      }
      this.pos++;
    }
    return parseScalar(this.src.slice(start, this.pos));
  }

  private parseArray(): YamlNode[] {
    this.pos++; // skip '['
    const arr: YamlNode[] = [];
    this.skipWs();
    if (this.src[this.pos] === "]") {
      this.pos++;
      return arr;
    }
    while (this.pos < this.src.length) {
      arr.push(this.parseValue());
      this.skipWs();
      if (this.src[this.pos] === ",") {
        this.pos++;
        this.skipWs();
        if (this.src[this.pos] === "]") {
          this.pos++;
          return arr;
        }
        continue;
      }
      if (this.src[this.pos] === "]") {
        this.pos++;
        return arr;
      }
      throw new YamlParseError("Expected ',' or ']' in flow sequence");
    }
    throw new YamlParseError("Unterminated flow sequence");
  }

  private parseObject(): { [key: string]: YamlNode } {
    this.pos++; // skip '{'
    const obj: { [key: string]: YamlNode } = {};
    this.skipWs();
    if (this.src[this.pos] === "}") {
      this.pos++;
      return obj;
    }
    while (this.pos < this.src.length) {
      this.skipWs();
      let keyNode: YamlNode;
      if (this.src[this.pos] === "'" || this.src[this.pos] === '"') {
        keyNode = this.parseQuoted();
      } else {
        keyNode = this.parsePlain();
      }
      const key = String(keyNode ?? "");
      this.skipWs();
      if (this.src[this.pos] !== ":") {
        throw new YamlParseError(`Expected ':' after key '${key}' in flow mapping`);
      }
      this.pos++;
      this.skipWs();
      let val: YamlNode = null;
      if (this.src[this.pos] !== "," && this.src[this.pos] !== "}") {
        val = this.parseValue();
      }
      if (Object.prototype.hasOwnProperty.call(obj, key)) {
        throw new YamlParseError(`Duplicate key '${key}'`);
      }
      obj[key] = val;
      this.skipWs();
      if (this.src[this.pos] === ",") {
        this.pos++;
        this.skipWs();
        if (this.src[this.pos] === "}") {
          this.pos++;
          return obj;
        }
        continue;
      }
      if (this.src[this.pos] === "}") {
        this.pos++;
        return obj;
      }
      throw new YamlParseError("Expected ',' or '}' in flow mapping");
    }
    throw new YamlParseError("Unterminated flow mapping");
  }
}

function parseInlineValue(text: string): YamlNode {
  const trimmed = text.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
    return new FlowParser(trimmed).parse();
  }
  return parseScalar(trimmed);
}

function parseKey(raw: string): string {
  const s = raw.trim();
  if (s.startsWith("'") && s.endsWith("'") && s.length >= 2) {
    return s.slice(1, -1).replace(/''/g, "'");
  }
  if (s.startsWith('"') && s.endsWith('"') && s.length >= 2) {
    return unescapeDoubleQuoted(s.slice(1, -1));
  }
  return s;
}

function parseBlock(lines: Line[], start: number, minIndent: number): { value: YamlNode; next: number } {
  if (start >= lines.length) return { value: null, next: start };
  const first = lines[start];
  if (first.indent < minIndent) return { value: null, next: start };

  if (first.text.startsWith("{") || first.text.startsWith("[")) {
    return { value: parseInlineValue(first.text), next: start + 1 };
  }

  if (first.text === "-" || first.text.startsWith("- ")) {
    return parseSequence(lines, start, first.indent);
  }

  if (findUnquotedColon(first.text) !== -1) {
    return parseMapping(lines, start, first.indent);
  }

  return { value: parseInlineValue(first.text), next: start + 1 };
}

function parseSequence(lines: Line[], start: number, indent: number): { value: YamlNode[]; next: number } {
  const arr: YamlNode[] = [];
  let i = start;
  while (i < lines.length) {
    const line = lines[i];
    if (line.indent < indent) break;
    if (line.indent > indent) {
      throw new YamlParseError(`Unexpected indentation at '${line.text}'`);
    }
    if (line.text !== "-" && !line.text.startsWith("- ")) break;

    const rest = line.text === "-" ? "" : line.text.slice(2).trimStart();
    if (!rest) {
      const child = parseBlock(lines, i + 1, indent + 1);
      arr.push(child.value);
      i = child.next;
      continue;
    }

    if (rest.startsWith("{") || rest.startsWith("[")) {
      arr.push(parseInlineValue(rest));
      i++;
      continue;
    }

    const colon = findUnquotedColon(rest);
    if (colon !== -1) {
      // Inline mapping entry inside a sequence item, e.g.:
      // - when: ...
      //   evict: ...
      const key = parseKey(rest.slice(0, colon));
      const valText = rest.slice(colon + 1).trim();
      const obj: { [key: string]: YamlNode } = {};
      const itemIndent = indent + (line.text.length - rest.length);
      if (valText) {
        obj[key] = parseInlineValue(valText);
        i++;
      } else {
        const sub = parseBlock(lines, i + 1, itemIndent + 1);
        obj[key] = sub.value;
        i = sub.next;
      }
      if (i < lines.length && lines[i].indent >= itemIndent && !lines[i].text.startsWith("-")) {
        const restMap = parseMapping(lines, i, lines[i].indent);
        for (const [k, v] of Object.entries(restMap.value)) {
          if (Object.prototype.hasOwnProperty.call(obj, k)) {
            throw new YamlParseError(`Duplicate key '${k}'`);
          }
          obj[k] = v;
        }
        i = restMap.next;
      }
      arr.push(obj);
      continue;
    }

    arr.push(parseInlineValue(rest));
    i++;
  }
  return { value: arr, next: i };
}

function parseMapping(lines: Line[], start: number, indent: number): { value: { [key: string]: YamlNode }; next: number } {
  const obj: { [key: string]: YamlNode } = {};
  let i = start;
  while (i < lines.length) {
    const line = lines[i];
    if (line.indent < indent) break;
    if (line.indent > indent) {
      throw new YamlParseError(`Unexpected indentation at '${line.text}'`);
    }
    if (line.text === "-" || line.text.startsWith("- ")) break;
    const colon = findUnquotedColon(line.text);
    if (colon === -1) {
      throw new YamlParseError(`Expected key: value at '${line.text}'`);
    }
    const key = parseKey(line.text.slice(0, colon));
    if (Object.prototype.hasOwnProperty.call(obj, key)) {
      throw new YamlParseError(`Duplicate key '${key}'`);
    }
    const valText = line.text.slice(colon + 1).trim();
    if (valText) {
      obj[key] = parseInlineValue(valText);
      i++;
    } else if (i + 1 < lines.length) {
      const nextLine = lines[i + 1];
      if (nextLine.indent > indent || (nextLine.indent === indent && (nextLine.text === "-" || nextLine.text.startsWith("- ")))) {
        const child = parseBlock(lines, i + 1, indent);
        obj[key] = child.value;
        i = child.next;
      } else {
        obj[key] = null;
        i++;
      }
    } else {
      obj[key] = null;
      i++;
    }
  }
  return { value: obj, next: i };
}

function parseYamlDocument(src: string): YamlNode {
  const lines = tokenizeLines(src);
  if (lines.length === 0) return {};
  const { value, next } = parseBlock(lines, 0, 0);
  if (next < lines.length) {
    throw new YamlParseError(`Unexpected YAML content near '${lines[next].text}'`);
  }
  return value;
}

// ---------------------------------------------------------------------------
// When-expression conversion (Visual <-> internal/sched expr)
// ---------------------------------------------------------------------------

function stripTemplateBraces(raw: string): string {
  const s = raw.trim();
  if (s.startsWith("${{") && s.endsWith("}}")) {
    return s.slice(3, -2).trim();
  }
  return s;
}

function unquoteExprString(raw: string): string | null {
  const s = raw.trim();
  if (s.length < 2) return null;
  if (s.startsWith("'") && s.endsWith("'")) {
    const inner = s.slice(1, -1);
    if (inner.includes("'") && !inner.includes("\\'")) return null;
    return inner.replace(/\\'/g, "'").replace(/\\\\/g, "\\");
  }
  if (s.startsWith('"') && s.endsWith('"')) {
    const inner = s.slice(1, -1);
    return inner.replace(/\\"/g, '"').replace(/\\\\/g, "\\");
  }
  return null;
}

function quoteExprString(val: string): string {
  const escaped = val.replace(/\\/g, "\\\\").replace(/'/g, "\\'");
  return `'${escaped}'`;
}

function regexToSimpleGlob(regexSrc: string): string | null {
  if (!regexSrc.startsWith("^") || !regexSrc.endsWith("$")) return null;
  const inner = regexSrc.slice(1, -1);
  let glob = "";
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i];
    if (ch === "." && inner[i + 1] === "*") {
      glob += "*";
      i++;
      continue;
    }
    if (ch === ".") {
      glob += "?";
      continue;
    }
    if (ch === "\\") {
      if (i + 1 >= inner.length) return null;
      glob += inner[++i];
      continue;
    }
    if (/[*+?^${}()|[\]]/.test(ch)) {
      return null;
    }
    glob += ch;
  }
  return glob;
}

function globToExprRegex(pattern: string): string {
  let out = "^";
  for (let i = 0; i < pattern.length; i++) {
    const ch = pattern[i];
    if (ch === "*") out += ".*";
    else if (ch === "?") out += ".";
    else out += escapeRegex(ch);
  }
  out += "$";
  return out;
}

export function parseEvictWhen(raw: string): { when: EvictWhen; supported: boolean } {
  const expr = stripTemplateBraces(raw);
  if (!expr || expr === "true") {
    return { when: { kind: "any" }, supported: true };
  }

  let m = expr.match(/^loading\.id\s*==\s*(.+)$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val !== null) return { when: { kind: "target", pattern: val }, supported: true };
  }

  m = expr.match(/^loading\.id\s+startsWith\s+(.+)$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val !== null && !val.includes("*") && !val.includes("?")) {
      return { when: { kind: "target", pattern: `${val}*` }, supported: true };
    }
  }

  m = expr.match(/^loading\.id\s+endsWith\s+(.+)$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val !== null && !val.includes("*") && !val.includes("?")) {
      return { when: { kind: "target", pattern: `*${val}` }, supported: true };
    }
  }

  m = expr.match(/^loading\.id\s+contains\s+(.+)$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val !== null && !val.includes("*") && !val.includes("?")) {
      return { when: { kind: "target", pattern: `*${val}*` }, supported: true };
    }
  }

  m = expr.match(/^loading\.id\s+matches\s+(.+)$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val !== null) {
      const glob = regexToSimpleGlob(val);
      if (glob !== null) {
        return { when: { kind: "target", pattern: glob }, supported: true };
      }
    }
  }

  m = expr.match(/^loading\.kind\s*==\s*(.+)$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val === "runner" || val === "service") {
      return { when: { kind: "kind", value: val }, supported: true };
    }
  }

  m = expr.match(/^(.+?)\s+in\s+loading\.groups$/);
  if (m) {
    const val = unquoteExprString(m[1]);
    if (val !== null) {
      return { when: { kind: "group", group: val }, supported: true };
    }
  }

  return { when: { kind: "any" }, supported: false };
}

export function serializeEvictWhen(when: EvictWhen): string | undefined {
  switch (when.kind) {
    case "any":
      return undefined;
    case "kind":
      return `\${{ loading.kind == ${quoteExprString(when.value)} }}`;
    case "group":
      return `\${{ ${quoteExprString(when.group)} in loading.groups }}`;
    case "target": {
      const pat = when.pattern.trim();
      if (!pat) return undefined;
      if (!pat.includes("*") && !pat.includes("?")) {
        return `\${{ loading.id == ${quoteExprString(pat)} }}`;
      }
      if (/^[^*?]+\*$/.test(pat)) {
        return `\${{ loading.id startsWith ${quoteExprString(pat.slice(0, -1))} }}`;
      }
      if (/^\*[^*?]+$/.test(pat)) {
        return `\${{ loading.id endsWith ${quoteExprString(pat.slice(1))} }}`;
      }
      if (/^\*[^*?]+\*$/.test(pat)) {
        return `\${{ loading.id contains ${quoteExprString(pat.slice(1, -1))} }}`;
      }
      return `\${{ loading.id matches ${quoteExprString(globToExprRegex(pat))} }}`;
    }
  }
}

// ---------------------------------------------------------------------------
// Public API: parsePolicyYaml & serializePolicyYaml
// ---------------------------------------------------------------------------

function isPlainObject(v: unknown): v is Record<string, YamlNode> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function asSizeString(v: YamlNode): string | null {
  if (typeof v === "string" && v.trim() !== "") return v.trim();
  if (typeof v === "number" && Number.isFinite(v) && v >= 0) return `${Math.trunc(v)}B`;
  return null;
}

const TOP_LEVEL_KEYS = new Set(["groups", "priority", "claims", "prefer", "reserve", "rules"]);
const GROUP_KEYS = new Set(["mode", "members"]);
const RULE_KEYS = new Set(["when", "evict", "idle", "max_loaded"]);
const EVICT_KEYS = new Set(["group", "target", "kind", "via"]);
const IDLE_KEYS = new Set(["group", "target", "kind", "after", "via"]);

function parseSelector(raw: Record<string, YamlNode>, allowedKeys: Set<string>, reasons: string[], ctx: string): Selector | null {
  for (const k of Object.keys(raw)) {
    if (!allowedKeys.has(k)) {
      reasons.push(`Unknown field '${k}' in ${ctx}`);
      return null;
    }
  }
  const sel: Selector = {};
  if (raw.group != null) {
    if (typeof raw.group !== "string") {
      reasons.push(`${ctx}.group must be a string`);
      return null;
    }
    sel.group = raw.group;
  }
  if (raw.target != null) {
    if (typeof raw.target !== "string" && typeof raw.target !== "number") {
      reasons.push(`${ctx}.target must be a string`);
      return null;
    }
    sel.target = String(raw.target);
  }
  if (raw.kind != null) {
    if (raw.kind !== "runner" && raw.kind !== "service") {
      reasons.push(`${ctx}.kind must be 'runner' or 'service'`);
      return null;
    }
    sel.kind = raw.kind;
  }
  return sel;
}

export function parsePolicyYaml(yaml: string): ParsePolicyResult {
  const policy = emptyVisualPolicy();
  const reasons: string[] = [];

  if (!yaml.trim()) {
    return { policy, unsupported: false, unsupportedReasons: [] };
  }

  const syntaxIssue = hasUnsupportedYamlSyntax(yaml);
  if (syntaxIssue) {
    return { policy, unsupported: true, unsupportedReasons: [syntaxIssue] };
  }

  let root: YamlNode;
  try {
    root = parseYamlDocument(yaml);
  } catch (err) {
    return {
      policy,
      unsupported: true,
      unsupportedReasons: [err instanceof Error ? err.message : "Could not parse YAML"],
    };
  }

  if (root === null) {
    return { policy, unsupported: false, unsupportedReasons: [] };
  }
  if (!isPlainObject(root)) {
    return {
      policy,
      unsupported: true,
      unsupportedReasons: ["Top-level policy must be a YAML mapping"],
    };
  }

  for (const k of Object.keys(root)) {
    if (!TOP_LEVEL_KEYS.has(k)) {
      reasons.push(`Unknown top-level key '${k}'`);
    }
  }

  // groups
  if (root.groups != null) {
    if (!isPlainObject(root.groups)) {
      reasons.push("'groups' must be a mapping");
    } else {
      for (const [name, val] of Object.entries(root.groups)) {
        if (!isPlainObject(val)) {
          reasons.push(`groups.${name} must be a mapping`);
          continue;
        }
        for (const k of Object.keys(val)) {
          if (!GROUP_KEYS.has(k)) reasons.push(`Unknown field '${k}' in groups.${name}`);
        }
        const mode = val.mode;
        if (mode !== "swap" && mode !== "exclusive" && mode !== "persistent" && mode !== "shared") {
          reasons.push(`groups.${name}.mode must be swap, exclusive, persistent, or shared`);
          continue;
        }
        const rawMembers = val.members;
        const members: string[] = [];
        if (rawMembers == null) {
          // empty members list
        } else if (!Array.isArray(rawMembers)) {
          reasons.push(`groups.${name}.members must be a list`);
          continue;
        } else {
          for (const m of rawMembers) {
            if (typeof m === "string" || typeof m === "number") {
              members.push(String(m));
            } else {
              reasons.push(`groups.${name}.members entries must be strings`);
            }
          }
        }
        policy.groups.push({ name, mode, members });
      }
    }
  }

  // reserve
  if (root.reserve != null) {
    if (!isPlainObject(root.reserve)) {
      reasons.push("'reserve' must be a mapping");
    } else {
      for (const [resource, val] of Object.entries(root.reserve)) {
        const size = asSizeString(val);
        if (!size) {
          reasons.push(`reserve.${resource} must be a size like 1GiB`);
          continue;
        }
        policy.reserve.push({ resource, size });
      }
    }
  }

  // priority
  if (root.priority != null) {
    if (!isPlainObject(root.priority)) {
      reasons.push("'priority' must be a mapping");
    } else {
      for (const [pattern, val] of Object.entries(root.priority)) {
        if (typeof val !== "number" || !Number.isInteger(val)) {
          reasons.push(`priority.${pattern} must be an integer`);
          continue;
        }
        policy.priority.push({ pattern, priority: val });
      }
    }
  }

  // claims
  if (root.claims != null) {
    if (!isPlainObject(root.claims)) {
      reasons.push("'claims' must be a mapping");
    } else {
      for (const [pattern, val] of Object.entries(root.claims)) {
        if (!isPlainObject(val)) {
          reasons.push(`claims.${pattern} must be a mapping`);
          continue;
        }
        const resources: Array<{ resource: string; size: string }> = [];
        for (const [res, sz] of Object.entries(val)) {
          const size = asSizeString(sz);
          if (!size) {
            reasons.push(`claims.${pattern}.${res} must be a size`);
            continue;
          }
          resources.push({ resource: res, size });
        }
        policy.claims.push({ pattern, resources });
      }
    }
  }

  // prefer
  if (root.prefer != null) {
    if (!isPlainObject(root.prefer)) {
      reasons.push("'prefer' must be a mapping");
    } else {
      for (const [pattern, val] of Object.entries(root.prefer)) {
        if (val !== "free" && val !== "stop") {
          reasons.push(`prefer.${pattern} must be 'free' or 'stop'`);
          continue;
        }
        policy.prefer.push({ pattern, via: val });
      }
    }
  }

  // rules
  if (root.rules != null) {
    if (!Array.isArray(root.rules)) {
      reasons.push("'rules' must be a list");
    } else {
      root.rules.forEach((rawRule, idx) => {
        if (!isPlainObject(rawRule)) {
          reasons.push(`rules[${idx}] must be a mapping`);
          return;
        }
        for (const k of Object.keys(rawRule)) {
          if (!RULE_KEYS.has(k)) reasons.push(`Unknown field '${k}' in rules[${idx}]`);
        }
        const hasEvict = rawRule.evict != null;
        const hasIdle = rawRule.idle != null;
        const hasMax = rawRule.max_loaded != null;
        const count = Number(hasEvict) + Number(hasIdle) + Number(hasMax);
        if (count !== 1) {
          reasons.push(`rules[${idx}] must specify exactly one of evict, idle, or max_loaded`);
          return;
        }

        if (hasEvict) {
          if (!isPlainObject(rawRule.evict)) {
            reasons.push(`rules[${idx}].evict must be a mapping`);
            return;
          }
          const target = parseSelector(rawRule.evict, EVICT_KEYS, reasons, `rules[${idx}].evict`);
          if (!target) return;
          let via: EvictVia | undefined;
          if (rawRule.evict.via != null) {
            if (rawRule.evict.via !== "free" && rawRule.evict.via !== "stop") {
              reasons.push(`rules[${idx}].evict.via must be 'free' or 'stop'`);
              return;
            }
            via = rawRule.evict.via;
          }
          let when: EvictWhen = { kind: "any" };
          if (rawRule.when != null) {
            if (typeof rawRule.when !== "string") {
              reasons.push(`rules[${idx}].when must be a string expression`);
              return;
            }
            const parsedWhen = parseEvictWhen(rawRule.when);
            if (!parsedWhen.supported) {
              reasons.push(`rules[${idx}].when uses an advanced expression: ${rawRule.when}`);
              return;
            }
            when = parsedWhen.when;
          }
          policy.rules.push({ type: "evict", when, target, via });
          return;
        }

        if (hasIdle) {
          if (rawRule.when != null) {
            reasons.push(`rules[${idx}]: idle rules cannot have a 'when' clause`);
            return;
          }
          if (!isPlainObject(rawRule.idle)) {
            reasons.push(`rules[${idx}].idle must be a mapping`);
            return;
          }
          const target = parseSelector(rawRule.idle, IDLE_KEYS, reasons, `rules[${idx}].idle`);
          if (!target) return;
          if (typeof rawRule.idle.after !== "string" || !rawRule.idle.after.trim()) {
            reasons.push(`rules[${idx}].idle.after must be a duration like 30m`);
            return;
          }
          let via: EvictVia | undefined;
          if (rawRule.idle.via != null) {
            if (rawRule.idle.via !== "free" && rawRule.idle.via !== "stop") {
              reasons.push(`rules[${idx}].idle.via must be 'free' or 'stop'`);
              return;
            }
            via = rawRule.idle.via;
          }
          policy.rules.push({ type: "idle", target, after: rawRule.idle.after.trim(), via });
          return;
        }

        if (hasMax) {
          if (typeof rawRule.max_loaded !== "number" || !Number.isInteger(rawRule.max_loaded) || rawRule.max_loaded < 1) {
            reasons.push(`rules[${idx}].max_loaded must be a positive integer`);
            return;
          }
          let whenRaw: string | undefined;
          if (rawRule.when != null) {
            if (typeof rawRule.when !== "string") {
              reasons.push(`rules[${idx}].when must be a string`);
              return;
            }
            if (rawRule.when.trim() !== "" && stripTemplateBraces(rawRule.when) !== "true") {
              whenRaw = rawRule.when;
              reasons.push(`rules[${idx}].max_loaded with a 'when' condition is only editable in YAML mode`);
            }
          }
          policy.rules.push({ type: "max_loaded", maxLoaded: rawRule.max_loaded, whenRaw });
        }
      });
    }
  }

  return {
    policy,
    unsupported: reasons.length > 0,
    unsupportedReasons: reasons,
  };
}

function needsYamlQuotes(s: string): boolean {
  if (s === "") return true;
  if (/^\s|\s$/.test(s)) return true;
  if (/^(true|false|yes|no|on|off|null|~)$/i.test(s)) return true;
  if (/^-?\d+(\.\d+)?$/.test(s)) return true;
  if (/^[-?:,[\]{}#&*!|>'"%@`]/.test(s)) return true;
  if (/:\s|:$|\s#/.test(s)) return true;
  if (/[\n\r\t]/.test(s)) return true;
  return false;
}

function formatYamlScalar(s: string): string {
  if (!needsYamlQuotes(s)) return s;
  const escaped = s
    .replace(/\\/g, "\\\\")
    .replace(/"/g, '\\"')
    .replace(/\n/g, "\\n")
    .replace(/\r/g, "\\r")
    .replace(/\t/g, "\\t");
  return `"${escaped}"`;
}

function pushSelectorLines(lines: string[], indent: string, sel: Selector, via?: EvictVia) {
  if (sel.group) lines.push(`${indent}group: ${formatYamlScalar(sel.group)}`);
  if (sel.target) lines.push(`${indent}target: ${formatYamlScalar(sel.target)}`);
  if (sel.kind) lines.push(`${indent}kind: ${sel.kind}`);
  if (via) lines.push(`${indent}via: ${via}`);
}

export function serializePolicyYaml(policy: VisualPolicy): string {
  const lines: string[] = [];

  const nonEmptyGroups = policy.groups.filter((g) => g.members.length > 0);
  if (nonEmptyGroups.length > 0) {
    lines.push("groups:");
    for (const g of nonEmptyGroups) {
      lines.push(`  ${formatYamlScalar(g.name)}:`);
      lines.push(`    mode: ${g.mode}`);
      lines.push("    members:");
      for (const m of g.members) {
        lines.push(`      - ${formatYamlScalar(m)}`);
      }
    }
  }

  if (policy.priority.length > 0) {
    lines.push("priority:");
    for (const p of policy.priority) {
      lines.push(`  ${formatYamlScalar(p.pattern)}: ${Math.trunc(p.priority)}`);
    }
  }

  if (policy.claims.length > 0) {
    lines.push("claims:");
    for (const c of policy.claims) {
      if (c.resources.length === 0) continue;
      lines.push(`  ${formatYamlScalar(c.pattern)}:`);
      for (const r of c.resources) {
        lines.push(`    ${formatYamlScalar(r.resource)}: ${formatYamlScalar(r.size)}`);
      }
    }
  }

  if (policy.prefer.length > 0) {
    lines.push("prefer:");
    for (const p of policy.prefer) {
      lines.push(`  ${formatYamlScalar(p.pattern)}: ${p.via}`);
    }
  }

  if (policy.reserve.length > 0) {
    lines.push("reserve:");
    for (const r of policy.reserve) {
      lines.push(`  ${formatYamlScalar(r.resource)}: ${formatYamlScalar(r.size)}`);
    }
  }

  if (policy.rules.length > 0) {
    lines.push("rules:");
    for (const r of policy.rules) {
      if (r.type === "evict") {
        const whenExpr = serializeEvictWhen(r.when);
        if (whenExpr) {
          lines.push(`  - when: ${formatYamlScalar(whenExpr)}`);
          lines.push("    evict:");
        } else {
          lines.push("  - evict:");
        }
        pushSelectorLines(lines, "      ", r.target, r.via);
      } else if (r.type === "idle") {
        lines.push("  - idle:");
        pushSelectorLines(lines, "      ", r.target, r.via);
        lines.push(`      after: ${formatYamlScalar(r.after)}`);
      } else if (r.type === "max_loaded") {
        if (r.whenRaw) {
          lines.push(`  - when: ${formatYamlScalar(r.whenRaw)}`);
          lines.push(`    max_loaded: ${Math.max(1, Math.trunc(r.maxLoaded))}`);
        } else {
          lines.push(`  - max_loaded: ${Math.max(1, Math.trunc(r.maxLoaded))}`);
        }
      }
    }
  }

  return lines.length > 0 ? lines.join("\n") + "\n" : "";
}

// ---------------------------------------------------------------------------
// Policy analysis helpers (aligned with internal/sched/plan.go & policy.go)
// ---------------------------------------------------------------------------

export type TargetOption = {
  id: string;
  label: string;
  kind: SelectorKind;
  names: string[];
};

export function matchedTargets(pattern: string, targets: TargetOption[]): TargetOption[] {
  return targets.filter((t) => matchesPattern(pattern, t.names));
}

export function targetGroups(policy: VisualPolicy, target: TargetOption): PolicyGroup[] {
  return policy.groups.filter((g) => g.members.some((m) => matchesPattern(m, target.names)));
}

export function targetPriority(policy: VisualPolicy, target: TargetOption): number {
  let best = 0;
  let found = false;
  for (const entry of policy.priority) {
    if (matchesPattern(entry.pattern, target.names) && (!found || entry.priority > best)) {
      best = entry.priority;
      found = true;
    }
  }
  return best;
}

export type CoexistenceRelation = "self" | "coexist" | "swap" | "evict" | "pinned";

export type CoexistenceResult = {
  relation: CoexistenceRelation;
  reasons: string[];
  via?: EvictVia;
};

function matchesEvictWhen(when: EvictWhen, loading: TargetOption, loadingGroups: PolicyGroup[]): boolean {
  switch (when.kind) {
    case "any":
      return true;
    case "target":
      return matchesPattern(when.pattern, loading.names);
    case "kind":
      return loading.kind === when.value;
    case "group":
      return loadingGroups.some((g) => g.name === when.group);
  }
}

function matchesSelector(sel: Selector, target: TargetOption, targetGroupList: PolicyGroup[]): boolean {
  if (sel.kind && sel.kind !== target.kind) return false;
  if (sel.target && !matchesPattern(sel.target, target.names)) return false;
  if (sel.group && !targetGroupList.some((g) => g.name === sel.group)) return false;
  return true;
}

function describeSelector(sel: Selector): string {
  const parts: string[] = [];
  if (sel.group) parts.push(`group '${sel.group}'`);
  if (sel.target) parts.push(`'${sel.target}'`);
  if (sel.kind) parts.push(`${sel.kind}s`);
  return parts.length > 0 ? parts.join(" & ") : "everything";
}

function describeWhen(when: EvictWhen): string {
  switch (when.kind) {
    case "any":
      return "anything";
    case "target":
      return `'${when.pattern}'`;
    case "kind":
      return `any ${when.value}`;
    case "group":
      return `group '${when.group}'`;
  }
}

export function analyzeCoexistence(
  policy: VisualPolicy,
  loading: TargetOption,
  running: TargetOption,
): CoexistenceResult {
  if (loading.id === running.id && loading.kind === running.kind) {
    return { relation: "self", reasons: ["Same target"] };
  }

  const loadingGroups = targetGroups(policy, loading);
  const runningGroups = targetGroups(policy, running);
  const loadingGroupNames = new Set(loadingGroups.map((g) => g.name));
  const runningGroupNames = new Set(runningGroups.map((g) => g.name));

  const persistentGroups = runningGroups.filter((g) => g.mode === "persistent");
  const evictReasons: string[] = [];
  const swapReasons: string[] = [];
  let evictVia: EvictVia | undefined;

  for (const g of loadingGroups) {
    if (g.mode === "exclusive" && !runningGroupNames.has(g.name)) {
      evictReasons.push(`Loading belongs to exclusive group '${g.name}'`);
    }
  }
  for (const g of runningGroups) {
    if (g.mode === "exclusive" && !loadingGroupNames.has(g.name)) {
      evictReasons.push(`Running belongs to exclusive group '${g.name}'`);
    }
  }

  for (const g of loadingGroups) {
    if (g.mode === "swap" && runningGroupNames.has(g.name)) {
      swapReasons.push(`Both belong to swap group '${g.name}'`);
    }
  }

  let evictDone = false;
  let maxLoadedOne = false;
  for (const rule of policy.rules) {
    if (rule.type === "evict") {
      if (evictDone) continue;
      if (!matchesEvictWhen(rule.when, loading, loadingGroups)) continue;
      evictDone = true;
      if (matchesSelector(rule.target, running, runningGroups)) {
        evictReasons.push(`Rule evicts ${describeSelector(rule.target)} when ${describeWhen(rule.when)} loads`);
        if (rule.via) {
          evictVia = rule.via;
        }
      }
    } else if (rule.type === "max_loaded" && rule.maxLoaded === 1 && !maxLoadedOne) {
      if (rule.whenRaw) {
        const parsed = parseEvictWhen(rule.whenRaw);
        if (parsed.supported && !matchesEvictWhen(parsed.when, loading, loadingGroups)) {
          continue;
        }
      }
      maxLoadedOne = true;
      evictReasons.push("Policy limits max_loaded to 1");
    }
  }

  if (persistentGroups.length > 0) {
    const reasons = [
      ...evictReasons,
      ...swapReasons,
      ...persistentGroups.map((g) => `Protected by persistent group '${g.name}'`),
    ];
    return { relation: "pinned", reasons };
  }

  if (evictReasons.length > 0) {
    const reasons = [...evictReasons, ...swapReasons];
    const via = maxLoadedOne && evictVia === "free" ? "stop" : evictVia;
    return via ? { relation: "evict", reasons, via } : { relation: "evict", reasons };
  }

  if (swapReasons.length > 0) {
    return { relation: "swap", reasons: swapReasons };
  }

  return {
    relation: "coexist",
    reasons: ["Can run together (subject to available memory)"],
  };
}

export function uniqueGroupName(existing: PolicyGroup[], base: string): string {
  const taken = new Set(existing.map((g) => g.name));
  let clean = base
    .trim()
    .replace(/[^A-Za-z0-9._-]+/g, "-")
    .replace(/^[^A-Za-z0-9]+/, "")
    .replace(/-+$/, "");
  if (!clean) clean = "group";

  const candidate0 = clean.slice(0, 64);
  if (!taken.has(candidate0)) return candidate0;

  let n = 2;
  while (true) {
    const suffix = `-${n}`;
    const prefix = clean.slice(0, 64 - suffix.length);
    const candidate = `${prefix}${suffix}`;
    if (!taken.has(candidate)) return candidate;
    n++;
  }
}
