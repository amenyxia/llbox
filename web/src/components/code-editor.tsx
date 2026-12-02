import { useEffect, useRef } from "react";
import { EditorView, basicSetup } from "codemirror";
import { EditorState } from "@codemirror/state";
import { yaml } from "@codemirror/lang-yaml";
import { lintGutter, setDiagnostics, type Diagnostic } from "@codemirror/lint";
import { problemRange, type Problem } from "@/lib/check";
import { cn } from "@/lib/utils";

const theme = EditorView.theme({
  "&": { fontSize: "12.5px", backgroundColor: "var(--color-surface)", color: "var(--color-fg)" },
  ".cm-content": { fontFamily: "var(--font-mono)", caretColor: "var(--color-accent)" },
  ".cm-gutters": { backgroundColor: "var(--color-raised)", color: "var(--color-faint)", border: "none" },
  ".cm-activeLine": { backgroundColor: "color-mix(in oklch, var(--color-accent) 6%, transparent)" },
  ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--color-fg)" },
  "&.cm-focused": { outline: "none" },
  ".cm-selectionBackground, &.cm-focused .cm-selectionBackground": { backgroundColor: "var(--color-accent-soft) !important" },
  ".cm-cursor": { borderLeftColor: "var(--color-accent)" },
  // Problems: a marker in the gutter, an underline, and the message on hover.
  ".cm-lintRange-error": { backgroundImage: "none", textDecoration: "underline wavy var(--color-bad)", textUnderlineOffset: "3px" },
  ".cm-lintRange-warning": { backgroundImage: "none", textDecoration: "underline wavy var(--color-warn)", textUnderlineOffset: "3px" },
  ".cm-lint-marker-error": { content: "none", width: "9px", height: "9px", borderRadius: "50%", backgroundColor: "var(--color-bad)", backgroundImage: "none" },
  ".cm-lint-marker-warning": { content: "none", width: "9px", height: "9px", borderRadius: "50%", backgroundColor: "var(--color-warn)", backgroundImage: "none" },
  ".cm-gutter-lint": { width: "1.1em" },
  ".cm-tooltip": { backgroundColor: "var(--color-raised)", color: "var(--color-fg)", border: "1px solid var(--color-line)", borderRadius: "8px", overflow: "hidden" },
  ".cm-tooltip-lint": { padding: "0" },
  ".cm-diagnostic": { padding: "6px 10px", fontFamily: "var(--font-sans)", fontSize: "12.5px", maxWidth: "26rem", whiteSpace: "pre-wrap" },
  ".cm-diagnostic-error": { borderLeft: "3px solid var(--color-bad)" },
  ".cm-diagnostic-warning": { borderLeft: "3px solid var(--color-warn)" },
});

/** Ask the editor to move to a line (and column) and focus. A new `seq` repeats a jump to the same place. */
export type Jump = { line: number; column?: number; seq: number };

function toDiagnostics(text: string, problems: Problem[]): Diagnostic[] {
  const out: Diagnostic[] = [];
  for (const p of problems) {
    if (!p.line) continue; // about the whole text: shown in the list only
    const { from, to } = problemRange(text, p.line, p.column);
    out.push({ from, to, severity: p.severity, message: p.message, source: "llbox" });
  }
  return out;
}

/** A CodeMirror editor for YAML (or plain text such as INI). */
export function CodeEditor({
  value,
  onChange,
  language = "yaml",
  readOnly,
  className,
  minHeight = 240,
  problems,
  problemsFor,
  jump,
}: {
  value: string;
  onChange?: (v: string) => void;
  language?: "yaml" | "text";
  readOnly?: boolean;
  className?: string;
  minHeight?: number;
  /** Problems to mark at their lines. They were found in the text `problemsFor`; they show only once the editor holds that text. */
  problems?: Problem[];
  problemsFor?: string;
  jump?: Jump | null;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const cb = useRef(onChange);
  cb.current = onChange;

  useEffect(() => {
    const v = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: value,
        extensions: [
          basicSetup,
          lintGutter(),
          theme,
          ...(language === "yaml" ? [yaml()] : []),
          EditorState.readOnly.of(!!readOnly),
          EditorView.lineWrapping,
          EditorView.updateListener.of((u) => {
            if (u.docChanged) cb.current?.(u.state.doc.toString());
          }),
        ],
      }),
    });
    view.current = v;
    return () => v.destroy();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [language, readOnly]);

  // Accept external value changes without clobbering local typing.
  useEffect(() => {
    const v = view.current;
    if (v && v.state.doc.toString() !== value) {
      v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value } });
    }
  }, [value]);

  // Mark problems once the editor holds the text they were found in (they are for older text while typing).
  useEffect(() => {
    const v = view.current;
    if (!v) return;
    const text = v.state.doc.toString();
    const fresh = problemsFor === undefined || problemsFor === text;
    v.dispatch(setDiagnostics(v.state, fresh && problems ? toDiagnostics(text, problems) : []));
  }, [problems, problemsFor, value, language, readOnly]);

  const lastJump = useRef(0);
  useEffect(() => {
    const v = view.current;
    if (!v || !jump || jump.seq === lastJump.current) return;
    lastJump.current = jump.seq;
    const { from } = problemRange(v.state.doc.toString(), jump.line, jump.column);
    v.dispatch({ selection: { anchor: from }, effects: EditorView.scrollIntoView(from, { y: "center" }) });
    v.focus();
  }, [jump]);

  return (
    <div
      ref={host}
      style={{ minHeight }}
      className={cn("overflow-hidden rounded-xl border border-line [&_.cm-editor]:min-h-[inherit] [&_.cm-scroller]:min-h-[inherit]", className)}
    />
  );
}
