import { useEffect, useRef } from "react";
import { EditorView, basicSetup } from "codemirror";
import { EditorState } from "@codemirror/state";
import { yaml } from "@codemirror/lang-yaml";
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
});

/** A CodeMirror editor for YAML (or plain text such as INI). */
export function CodeEditor({
  value,
  onChange,
  language = "yaml",
  readOnly,
  className,
  minHeight = 240,
}: {
  value: string;
  onChange?: (v: string) => void;
  language?: "yaml" | "text";
  readOnly?: boolean;
  className?: string;
  minHeight?: number;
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

  return (
    <div
      ref={host}
      style={{ minHeight }}
      className={cn("overflow-hidden rounded-xl border border-line [&_.cm-editor]:min-h-[inherit] [&_.cm-scroller]:min-h-[inherit]", className)}
    />
  );
}
