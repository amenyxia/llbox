import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Play } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { Button, type ButtonProps } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tooltip } from "@/components/ui/tooltip";
import { Spinner } from "@/components/ui/misc";
import { ResultView, type ActionResult } from "./render";

export type ActionInput = {
  name: string;
  type: string;
  label: string;
  help?: string;
  default?: unknown;
  min?: number;
  max?: number;
  step?: number;
  options: { value: string; label: string }[];
  required: boolean;
};

export type ActionDef = {
  name: string;
  label: string;
  help?: string;
  type: "button" | "toggle" | string;
  tone?: string;
  confirm?: string;
  output: string;
  hidden?: boolean;
  inputs: ActionInput[];
  state?: boolean;
  state_error?: string;
};

function actionButtonStyle(tone?: string): { variant: ButtonProps["variant"]; className?: string } {
  switch (tone) {
    case "ok":
      return { variant: "outline", className: "border-ok/35 bg-ok-soft text-ok hover:border-ok/55 hover:bg-ok-soft/80" };
    case "bad":
      return { variant: "danger" };
    case "warn":
      return { variant: "outline", className: "border-warn/35 bg-warn-soft text-warn hover:border-warn/55 hover:bg-warn-soft/80" };
    case "accent":
      return { variant: "primary" };
    default:
      return { variant: "outline" };
  }
}

type Raw = Record<string, unknown>;
const pick = (o: Raw, k: string) => o[k] ?? o[k.charAt(0).toUpperCase() + k.slice(1)];

// Go encodes action inputs without json tags, so keys may be capitalised.
function normInput(o: Raw): ActionInput {
  const opts = (pick(o, "options") as Raw[] | null) ?? [];
  const num = (k: string) => {
    const v = pick(o, k);
    return typeof v === "number" ? v : undefined;
  };
  const name = String(pick(o, "name") ?? "");
  return {
    name,
    type: String(pick(o, "type") ?? "text"),
    label: String(pick(o, "label") || name),
    help: (pick(o, "help") as string) || undefined,
    default: pick(o, "default"),
    min: num("min"),
    max: num("max"),
    step: num("step"),
    options: opts.map((x) => {
      const v = pick(x, "value");
      return { value: String(v), label: String(pick(x, "label") || v) };
    }),
    required: !!pick(o, "required"),
  };
}

export function useActions(install: string, instance?: string, state = false) {
  return useQuery({
    queryKey: ["actions", install, instance ?? "", state],
    queryFn: async () => {
      const r = await api.get<{ actions: (Omit<ActionDef, "inputs"> & { inputs: Raw[] })[]; instance: string }>(
        `/installs/${seg(install)}/actions`,
        { state: state ? 1 : undefined, instance },
      );
      return r.actions.map((a): ActionDef => ({ ...a, inputs: (a.inputs ?? []).map(normInput) }));
    },
    refetchInterval: state ? 20_000 : false,
  });
}

export type RunOut = { task?: { id: string }; result?: ActionResult; error?: string };

export function useRunAction(install: string, instance?: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: { name: string; inputs?: Record<string, unknown>; to?: boolean }) =>
      api.post<RunOut>(
        `/installs/${seg(install)}/actions/${seg(v.name)}`,
        { instance, inputs: v.inputs, to: v.to },
        { wait: 1 },
      ),
    onSettled: () => qc.invalidateQueries({ queryKey: ["actions", install] }),
  });
}

function initialValues(inputs: ActionInput[]): Record<string, unknown> {
  const v: Record<string, unknown> = {};
  for (const i of inputs) {
    if (i.default !== undefined && i.default !== null) v[i.name] = i.default;
    else if (i.type === "bool") v[i.name] = false;
    else if (i.type === "choice" && i.options[0]) v[i.name] = i.options[0].value;
  }
  return v;
}

/** The fields for an action's inputs. Values are held by the caller. */
export function InputFields({
  inputs,
  values,
  onChange,
  idPrefix,
}: {
  inputs: ActionInput[];
  values: Record<string, unknown>;
  onChange: (name: string, v: unknown) => void;
  idPrefix: string;
}) {
  return (
    <div className="space-y-3.5">
      {inputs.map((i) => {
        const id = `${idPrefix}-${i.name}`;
        const v = values[i.name];
        const label = i.required ? i.label : `${i.label} (optional)`;
        if (i.type === "bool") {
          return (
            <div key={i.name} className="flex items-start justify-between gap-3">
              <div>
                <label htmlFor={id} className="text-[13px] font-medium">{i.label}</label>
                {i.help ? <p className="text-xs text-muted">{i.help}</p> : null}
              </div>
              <Switch id={id} checked={!!v} onChange={(x) => onChange(i.name, x)} />
            </div>
          );
        }
        return (
          <Field key={i.name} label={label} help={i.help} htmlFor={id}>
            {i.type === "choice" ? (
              <Select id={id} value={v == null ? "" : String(v)} onChange={(x) => onChange(i.name, x)} options={i.options} />
            ) : i.type === "number" ? (
              <Input
                id={id}
                type="number"
                inputMode="decimal"
                min={i.min}
                max={i.max}
                step={i.step ?? "any"}
                value={v == null ? "" : String(v)}
                onChange={(e) => onChange(i.name, e.target.value === "" ? undefined : Number(e.target.value))}
              />
            ) : (
              <Input
                id={id}
                type={i.type === "secret" ? "password" : "text"}
                autoComplete="off"
                value={v == null ? "" : String(v)}
                onChange={(e) => onChange(i.name, e.target.value)}
              />
            )}
          </Field>
        );
      })}
    </div>
  );
}

export function missingRequired(inputs: ActionInput[], values: Record<string, unknown>) {
  return inputs.some((i) => i.required && i.type !== "bool" && (values[i.name] === undefined || values[i.name] === ""));
}

/** Show an outcome from the run endpoint (error, result, or "still running"). */
export function RunOutcome({ out }: { out: RunOut }) {
  if (out.error) {
    // Engine errors come back as "action <name>: request refused: ..."; say it in plain words.
    const needsRunning = /talks to the running engine/i.test(out.error);
    return (
      <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] break-words text-bad">
        {needsRunning ? "This only works while a model is loaded. Load a model on the Models page, then try again." : out.error}
      </p>
    );
  }
  if (out.result) return <ResultView result={out.result} />;
  return <p className="text-[13px] text-muted">Still running in the background. Check Activity for the result.</p>;
}

/**
 * One action: a button (or a switch for toggles). Asks for inputs/confirmation
 * first when the action needs them, and shows non-trivial results in a dialog.
 */
export function ActionControl({ install, instance, action, canRun = true }: { install: string; instance?: string; action: ActionDef; canRun?: boolean }) {
  const run = useRunAction(install, instance);
  const [open, setOpen] = useState(false);
  const [values, setValues] = useState<Record<string, unknown>>(() => initialValues(action.inputs));
  const [to, setTo] = useState<boolean | undefined>();
  const [out, setOut] = useState<RunOut | null>(null);
  const needsDialog = action.inputs.length > 0 || !!action.confirm;
  const toggle = action.type === "toggle";

  const go = (target?: boolean) => {
    setOut(null);
    run.mutate(
      { name: action.name, inputs: action.inputs.length ? values : undefined, to: toggle ? target : undefined },
      {
        onSuccess: (r) => {
          const quiet = !r.error && r.result && (r.result.output === "toast" || !r.result.text);
          if (r.error) {
            setOut(r);
            setOpen(true);
          } else if (quiet) {
            toast.success(r.result?.text || `${action.label} done`);
            setOpen(false);
          } else if (r.result || r.task) {
            setOut(r);
            setOpen(true);
          }
        },
        onError: (e) => toast.error(errorMessage(e)),
      },
    );
  };

  const start = (target?: boolean) => {
    setTo(target);
    if (needsDialog) {
      setOut(null);
      setOpen(true);
    } else go(target);
  };

  const btnStyle = actionButtonStyle(action.tone);
  const control = toggle ? (
    <div className="flex items-center justify-between gap-3 rounded-[3px] border border-line bg-surface px-3 py-2.5">
      <div className="min-w-0">
        <div className="truncate text-[13px] font-medium">{action.label}</div>
        {action.state_error ? <div className="truncate text-xs text-bad" title={action.state_error}>Can't tell right now</div> : action.help ? <div className="truncate text-xs text-muted">{action.help}</div> : null}
      </div>
      {run.isPending ? <Spinner /> : null}
      <Switch label={action.label} checked={!!action.state} disabled={!canRun || run.isPending || action.state === undefined} onChange={(v) => start(v)} />
    </div>
  ) : (
    <Tooltip content={action.help}>
      <Button {...btnStyle} disabled={!canRun} loading={run.isPending && !open} onClick={() => start()}>
        <Play /> {action.label}
      </Button>
    </Tooltip>
  );

  return (
    <>
      {control}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          title={action.label}
          description={out ? undefined : action.confirm || action.help}
          footer={
            out ? (
              <Button onClick={() => setOpen(false)}>Close</Button>
            ) : (
              <>
                <Button variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
                <Button variant={action.tone === "bad" ? "danger" : "primary"} loading={run.isPending} disabled={missingRequired(action.inputs, values)} onClick={() => go(to)}>
                  {toggle ? (to ? "Turn on" : "Turn off") : "Run"}
                </Button>
              </>
            )
          }
        >
          {out ? (
            <RunOutcome out={out} />
          ) : action.inputs.length ? (
            <InputFields inputs={action.inputs} values={values} onChange={(k, v) => setValues((s) => ({ ...s, [k]: v }))} idPrefix={`act-${action.name}`} />
          ) : null}
        </DialogContent>
      </Dialog>
    </>
  );
}
