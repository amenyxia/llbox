import { useEffect, useState } from "react";
import { AlertTriangle, CircleAlert, CircleCheck } from "lucide-react";
import { CodeEditor, type Jump } from "@/components/code-editor";
import { useCheck, type CheckKind, type Problem } from "@/lib/check";
import { cn } from "@/lib/utils";

/**
 * The list of problems under an editor. A problem with a line is a button that
 * moves the editor there; one without (about the text as a whole) is plain.
 */
export function ProblemList({ problems, onJump, checking }: { problems: Problem[]; onJump: (p: Problem) => void; checking?: boolean }) {
  if (!problems.length) return null;
  const errors = problems.filter((p) => p.severity === "error").length;
  return (
    <div
      role="status"
      aria-live="polite"
      aria-label={`${errors} problem${errors === 1 ? "" : "s"}, ${problems.length - errors} warning${problems.length - errors === 1 ? "" : "s"}`}
      className={cn("rounded-[3px] border border-line bg-raised/60 text-[13px] transition-opacity", checking && "opacity-70")}
    >
      <ul className="max-h-40 divide-y divide-line overflow-y-auto">
        {problems.map((p, i) => {
          const Icon = p.severity === "error" ? CircleAlert : AlertTriangle;
          const tone = p.severity === "error" ? "text-bad" : "text-warn";
          const body = (
            <>
              <Icon className={cn("mt-0.5 size-3.5 shrink-0", tone)} aria-hidden />
              <span className="sr-only">{p.severity === "error" ? "Problem: " : "Warning: "}</span>
              <span className="min-w-0 flex-1 break-words">{p.message}</span>
              {p.line ? <span className="tabular shrink-0 text-xs text-muted">line {p.line}</span> : null}
            </>
          );
          return (
            <li key={i}>
              {p.line ? (
                <button type="button" onClick={() => onJump(p)} className="flex w-full items-start gap-2 px-3 py-1.5 text-left hover:bg-raised focus-visible:bg-raised">
                  {body}
                </button>
              ) : (
                <div className="flex items-start gap-2 px-3 py-1.5">{body}</div>
              )}
            </li>
          );
        })}
      </ul>
      {errors === 0 ? <p className="border-t border-line px-3 py-1.5 text-xs text-muted">These are warnings. You can still save.</p> : null}
    </div>
  );
}

/**
 * An editor that checks its text with the server as you type: problems get a
 * marker at their line, an underline, a message on hover, and a list below
 * that jumps to the line. `onChecked` reports whether the text has errors.
 */
export function CheckedEditor({
  kind,
  value,
  onChange,
  language,
  readOnly,
  minHeight,
  extra,
  okMessage,
  onChecked,
}: {
  kind: CheckKind;
  value: string;
  onChange?: (v: string) => void;
  language?: "yaml" | "text";
  readOnly?: boolean;
  minHeight?: number;
  extra?: Record<string, unknown>;
  /** Shown when the check finds nothing wrong (nothing is shown if omitted). */
  okMessage?: string;
  onChecked?: (hasErrors: boolean) => void;
}) {
  const check = useCheck(kind, value, { enabled: value.trim() !== "", extra });
  const [jump, setJump] = useState<Jump | null>(null);
  const [seq, setSeq] = useState(0);
  const settled = !check.stale && check.problems.length === 0 && value.trim() !== "";
  // Tell the page, so it can hold back Save while the text has errors.
  const errs = check.hasErrors && !check.stale;
  useEffect(() => {
    onChecked?.(errs);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [errs]);
  return (
    <div className="space-y-2">
      <CodeEditor
        language={language}
        value={value}
        onChange={onChange}
        readOnly={readOnly}
        minHeight={minHeight}
        problems={check.problems}
        problemsFor={check.forText}
        jump={jump}
      />
      <ProblemList
        problems={check.problems}
        checking={check.stale}
        onJump={(p) => {
          setSeq(seq + 1);
          setJump({ line: p.line ?? 1, column: p.column, seq: seq + 1 });
        }}
      />
      {okMessage && settled ? (
        <p className="flex items-center gap-1.5 text-[13px] text-muted">
          <CircleCheck className="size-3.5 text-ok" aria-hidden /> {okMessage}
        </p>
      ) : null}
    </div>
  );
}
