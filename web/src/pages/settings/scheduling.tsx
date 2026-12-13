import { useEffect, useId, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ChevronDown, ChevronRight, Code2, FlaskConical } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useCheck } from "@/lib/check";
import { useInstalls, useModels } from "@/lib/queries";
import type { Plan } from "@/lib/types";
import { CheckedEditor } from "@/components/checked-editor";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { SchedulingGroupsBoard } from "./scheduling-groups";
import { SchedulingMatrix } from "./scheduling-matrix";
import {
  emptyVisualPolicy,
  parsePolicyYaml,
  serializePolicyYaml,
  type PolicyGroup,
  type TargetOption,
  type VisualPolicy,
} from "./scheduling-policy";
import { SchedulingRulesSection } from "./scheduling-rules";

type EditorMode = "visual" | "yaml";
type VisualSubView = "board" | "matrix";

const MODE_OPTIONS = [
  { value: "visual", label: "Visual" },
  { value: "yaml", label: "YAML" },
] as const;

const SUBVIEW_OPTIONS = [
  { value: "board", label: "Board" },
  { value: "matrix", label: "Matrix" },
] as const;

const EXAMPLES: { title: string; text: string; yaml: string }[] = [
  {
    title: "Take turns (swap)",
    text: "Only one of these models is loaded at a time; loading one unloads the other.",
    yaml: `groups:
  chat-models:
    mode: swap
    members: ["qwen*", "llama*"]
`,
  },
  {
    title: "Keep memory free",
    text: "Always leave some memory spare so the computer stays responsive.",
    yaml: `reserve:
  gpu0: 1GiB
  ram: 4GiB
`,
  },
  {
    title: "Favourite model stays",
    text: "Higher priority models are the last to be unloaded.",
    yaml: `priority:
  "my-main-model": 10
`,
  },
  {
    title: "Unload when idle",
    text: "Free memory after a model sits unused for a while.",
    yaml: `rules:
  - idle:
      after: 30m
`,
  },
  {
    title: "At most two loaded",
    text: "Never keep more than two models in memory at once.",
    yaml: `rules:
  - max_loaded: 2
`,
  },
];

function DryRun() {
  const models = useModels();
  const [id, setId] = useState("");
  const m = useMutation({
    mutationFn: () => api.post<Plan>("/scheduler/plan", { model_id: id }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const plan = m.data;
  return (
    <Card>
      <CardHeader
        icon={<FlaskConical />}
        title="Try it first"
        description="Pick a model to see what llbox would unload to load it. Nothing actually happens."
      />
      <CardBody className="space-y-3">
        <div className="flex flex-wrap gap-2">
          <div className="min-w-56 flex-1">
            <Select
              aria-label="Model to try"
              value={id}
              onChange={setId}
              placeholder="Choose a model…"
              options={(models.data ?? []).map((x) => ({ value: x.id, label: x.name || x.id }))}
            />
          </div>
          <Button variant="outline" disabled={!id} loading={m.isPending} onClick={() => m.mutate()}>
            Explain
          </Button>
        </div>
        {plan ? (
          <div className="space-y-2 rounded-[3px] border border-line bg-raised p-3 text-[13px] leading-relaxed">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={plan.already_loaded ? "accent" : plan.fits ? "ok" : "bad"}>
                {plan.already_loaded ? "Already loaded" : plan.fits ? "Fits" : "Won't fit"}
              </Badge>
              {plan.evict.length ? <Badge tone="warn">Unloads {plan.evict.length}</Badge> : null}
            </div>
            <p>{plan.summary}</p>
            {plan.evict.length ? (
              <ul className="list-disc pl-5 text-muted">
                {plan.evict.map((e) => (
                  <li key={e.id}>
                    {e.id} ({e.via === "free" ? "memory released" : "stopped"}) — {e.reason}
                  </li>
                ))}
              </ul>
            ) : null}
            {plan.notes?.length ? (
              <ul className="list-disc pl-5 text-muted">
                {plan.notes.map((n) => (
                  <li key={n}>{n}</li>
                ))}
              </ul>
            ) : null}
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}

export function SchedulingPanel() {
  const can = useCan("settings.manage");
  const canInstalls = useCan("installs.read");
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["scheduler", "policy"],
    queryFn: () => api.get<{ yaml: string }>("/scheduler/policy"),
  });
  const modelsQ = useModels();
  const installsQ = useInstalls(canInstalls);

  const [text, setText] = useState("");
  const [baseYaml, setBaseYaml] = useState<string | null>(null);
  const [mode, setMode] = useState<EditorMode>("visual");
  const [modeTouched, setModeTouched] = useState(false);
  const [subView, setSubView] = useState<VisualSubView>("board");
  const [draftGroups, setDraftGroups] = useState<PolicyGroup[]>([]);
  const [showYamlPreview, setShowYamlPreview] = useState(false);
  const [examplesOpen, setExamplesOpen] = useState(false);
  const [err, setErr] = useState("");
  const [yamlBroken, setYamlBroken] = useState(false);

  const suggestionsId = useId();
  const resourceSuggestionsId = useId();

  useEffect(() => {
    if (!q.data) return;
    // Only adopt refreshed server YAML when the user has no unsaved local edits.
    if (baseYaml === null || text === baseYaml) {
      setText(q.data.yaml);
      setBaseYaml(q.data.yaml);
      if (!modeTouched) {
        const parsed = parsePolicyYaml(q.data.yaml);
        setMode(parsed.unsupported ? "yaml" : "visual");
      }
    }
  }, [q.data, baseYaml, text, modeTouched]);

  const parsed = useMemo(() => parsePolicyYaml(text), [text]);
  const visualCheck = useCheck("policy", text, { enabled: mode === "visual" && text.trim() !== "" });
  const broken = mode === "yaml" ? yamlBroken : visualCheck.hasErrors && !visualCheck.stale;

  const save = useMutation({
    mutationFn: () => api.put("/scheduler/policy", { yaml: text }),
    onSuccess: () => {
      setErr("");
      setBaseYaml(text);
      toast.success("Scheduling saved");
      qc.invalidateQueries({ queryKey: ["scheduler"] });
    },
    onError: (e) => setErr(errorMessage(e)),
  });

  const dirty = q.data != null && text !== q.data.yaml;
  const insertSnippet = (y: string) => setText((t) => (t.trim() && t.trim() !== "{}" ? t.replace(/\s*$/, "\n") + y : y));

  const targetOptions = useMemo<TargetOption[]>(() => {
    const out: TargetOption[] = [];
    for (const m of modelsQ.data ?? []) {
      out.push({
        id: m.id,
        label: m.name || m.id,
        kind: "runner",
        names: [m.id, m.install_id, `${m.install_id}/${m.id}`],
      });
    }
    for (const inst of installsQ.data ?? []) {
      if (inst.kind !== "service") continue;
      out.push({
        id: inst.id,
        label: inst.name || inst.id,
        kind: "service",
        names: [inst.id],
      });
    }
    return out;
  }, [modelsQ.data, installsQ.data]);

  const commitPolicy = (updater: (prev: VisualPolicy) => VisualPolicy) => {
    if (!can || parsed.unsupported) return;
    const next = updater(parsed.policy);
    setText(serializePolicyYaml(next));
    setErr("");
  };

  const policy = parsed.unsupported ? emptyVisualPolicy() : parsed.policy;
  const visualEditable = can && !parsed.unsupported;

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Scheduling policy"
          description="Control which models swap, stay pinned, or unload when idle. Leave empty to use defaults."
          actions={
            <SegmentedControl
              label="Policy editor mode"
              value={mode}
              onChange={(next) => {
                setModeTouched(true);
                setMode(next);
              }}
              options={MODE_OPTIONS}
            />
          }
        />
        <CardBody className="space-y-4">
          {q.isLoading ? (
            <Skeleton className="h-60" />
          ) : mode === "visual" ? (
            <div className="space-y-4">
              {parsed.unsupported ? (
                <div className="flex flex-wrap items-start justify-between gap-3 rounded-[3px] border border-line bg-raised p-3 text-[13px]">
                  <div className="flex min-w-0 flex-1 items-start gap-2.5">
                    <AlertTriangle className="mt-0.5 size-4 shrink-0 text-warn" aria-hidden />
                    <div className="space-y-1">
                      <p className="font-medium text-fg">
                        This policy uses advanced YAML features and cannot be edited visually without changing it.
                      </p>
                      <p className="text-xs text-muted">
                        {parsed.unsupportedReasons[0] ?? "Switch to YAML mode to inspect or edit it safely."}
                      </p>
                    </div>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      setModeTouched(true);
                      setMode("yaml");
                    }}
                  >
                    Switch to YAML
                  </Button>
                </div>
              ) : null}

              <datalist id={suggestionsId}>
                {targetOptions.map((t) => (
                  <option key={`${t.kind}:${t.id}`} value={t.id}>
                    {t.label !== t.id ? `${t.label} (${t.kind})` : t.kind}
                  </option>
                ))}
              </datalist>
              <datalist id={resourceSuggestionsId}>
                <option value="gpu0" />
                <option value="gpu1" />
                <option value="ram" />
              </datalist>

              <div className="flex flex-wrap items-center justify-between gap-2">
                <SegmentedControl
                  label="Visual policy view"
                  value={subView}
                  onChange={setSubView}
                  options={SUBVIEW_OPTIONS}
                />
                <Button
                  type="button"
                  variant={showYamlPreview ? "secondary" : "ghost"}
                  size="sm"
                  aria-expanded={showYamlPreview}
                  onClick={() => setShowYamlPreview((v) => !v)}
                  className="text-xs"
                >
                  <Code2 className="size-3.5" aria-hidden />
                  {showYamlPreview ? "Hide YAML" : "Show YAML"}
                </Button>
              </div>

              {showYamlPreview ? (
                <div className="rounded-[3px] border border-line bg-bg">
                  <div className="border-b border-line px-3 py-1.5 text-[11px] font-medium text-muted">
                    Generated YAML (read-only)
                  </div>
                  <pre className="max-h-56 overflow-auto p-3 font-mono text-[12px] leading-relaxed text-fg">
                    {text || "# Empty policy (defaults)"}
                  </pre>
                </div>
              ) : null}

              {subView === "board" ? (
                <div className="space-y-5">
                  <SchedulingGroupsBoard
                    policy={policy}
                    targetOptions={targetOptions}
                    canEdit={visualEditable}
                    suggestionsId={suggestionsId}
                    draftGroups={draftGroups}
                    onDraftGroupsChange={setDraftGroups}
                    onCommit={commitPolicy}
                  />
                  <SchedulingRulesSection
                    policy={policy}
                    targetOptions={targetOptions}
                    canEdit={visualEditable}
                    suggestionsId={suggestionsId}
                    resourceSuggestionsId={resourceSuggestionsId}
                    onCommit={commitPolicy}
                  />
                </div>
              ) : (
                <SchedulingMatrix
                  policy={policy}
                  targetOptions={targetOptions}
                  canEdit={visualEditable}
                  onCommit={commitPolicy}
                />
              )}

              {!parsed.unsupported && visualCheck.problems.length > 0 && !visualCheck.stale ? (
                <div className="rounded-[3px] border border-line bg-raised p-2.5 text-[12px]">
                  {visualCheck.problems.map((p, i) => (
                    <div key={i} className={p.severity === "error" ? "text-bad" : "text-warn"}>
                      {p.message}
                    </div>
                  ))}
                </div>
              ) : null}
            </div>
          ) : (
            <div className="space-y-3">
              <CheckedEditor
                kind="policy"
                value={text}
                onChange={setText}
                readOnly={!can}
                minHeight={280}
                onChecked={setYamlBroken}
              />
              {can ? (
                <div className="rounded-[3px] border border-line bg-bg">
                  <button
                    type="button"
                    onClick={() => setExamplesOpen((o) => !o)}
                    aria-expanded={examplesOpen}
                    className="flex w-full items-center justify-between px-3 py-2 text-left text-xs font-medium text-muted hover:text-fg"
                  >
                    <span>Quick examples (click to append)</span>
                    {examplesOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                  </button>
                  {examplesOpen ? (
                    <div className="grid gap-2 border-t border-line p-3 sm:grid-cols-2 lg:grid-cols-3">
                      {EXAMPLES.map((e) => (
                        <button
                          key={e.title}
                          type="button"
                          onClick={() => insertSnippet(e.yaml)}
                          className="rounded-[3px] border border-line bg-surface p-2.5 text-left hover:border-line-strong hover:bg-raised"
                        >
                          <div className="text-[12px] font-medium text-fg">{e.title}</div>
                          <div className="mt-0.5 text-[11px] leading-snug text-muted">{e.text}</div>
                        </button>
                      ))}
                    </div>
                  ) : null}
                </div>
              ) : null}
            </div>
          )}

          {err ? (
            <pre className="rounded-[3px] border border-line bg-bad-soft p-2.5 font-mono text-[12px] whitespace-pre-wrap text-bad">
              {err}
            </pre>
          ) : null}
          {q.error ? <p className="text-[13px] text-bad">{errorMessage(q.error)}</p> : null}

          {can ? (
            <div className="flex flex-wrap gap-2 border-t border-line pt-3">
              <Button variant="primary" loading={save.isPending} disabled={!dirty || broken} onClick={() => save.mutate()}>
                Save policy
              </Button>
              <Button
                variant="ghost"
                disabled={!dirty}
                onClick={() => {
                  setText(q.data?.yaml ?? "");
                  setDraftGroups([]);
                  setErr("");
                }}
              >
                Discard changes
              </Button>
            </div>
          ) : (
            <p className="text-xs text-muted">Only people who can change settings can edit the policy.</p>
          )}
        </CardBody>
      </Card>

      <DryRun />
    </div>
  );
}
