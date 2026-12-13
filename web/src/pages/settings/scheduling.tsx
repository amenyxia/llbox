import { useEffect, useId, useMemo, useState, type DragEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowRight,
  ChevronDown,
  ChevronRight,
  FlaskConical,
  GripVertical,
  Plus,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useCheck } from "@/lib/check";
import { useInstalls, useModels } from "@/lib/queries";
import type { Plan } from "@/lib/types";
import { cn } from "@/lib/utils";
import { CheckedEditor } from "@/components/checked-editor";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/misc";
import { SegmentedControl } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import {
  emptyVisualPolicy,
  matchesPattern,
  parsePolicyYaml,
  serializePolicyYaml,
  type EvictRule,
  type EvictVia,
  type EvictWhen,
  type GroupMode,
  type IdleRule,
  type MaxLoadedRule,
  type PolicyGroup,
  type PolicyRule,
  type Selector,
  type SelectorKind,
  type VisualPolicy,
} from "./scheduling-policy";

type EditorMode = "visual" | "yaml";

const MODE_OPTIONS = [
  { value: "visual", label: "Visual" },
  { value: "yaml", label: "YAML" },
] as const;

const LANE_META: ReadonlyArray<{ mode: GroupMode; title: string; subtitle: string }> = [
  { mode: "swap", title: "Swap", subtitle: "Swap: one at a time" },
  { mode: "exclusive", title: "Exclusive", subtitle: "Exclusive: runs alone" },
  { mode: "persistent", title: "Persistent", subtitle: "Persistent: never evicted" },
  { mode: "shared", title: "Shared", subtitle: "Shared: run side by side" },
];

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

type TargetOption = {
  id: string;
  label: string;
  kind: SelectorKind;
  names: string[];
};

type DragPayload = {
  member: string;
  fromGroup?: string;
};

function selectorMode(sel: Selector): "any" | "target" | "group" | "kind" {
  if (sel.group !== undefined) return "group";
  if (sel.kind !== undefined) return "kind";
  if (sel.target !== undefined) return "target";
  return "any";
}

function defaultEvictSelector(targets: TargetOption[], groups: PolicyGroup[]): Selector {
  if (targets.some((t) => t.kind === "service")) return { kind: "service" };
  if (groups.length > 0) return { group: groups[0].name };
  return { kind: "runner" };
}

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

function GroupLane({
  mode,
  title,
  subtitle,
  groups,
  canEdit,
  dragActive,
  dragOver,
  suggestionsId,
  onDragOverLane,
  onDragLeaveLane,
  onDropLane,
  onDragMemberStart,
  onDragMemberEnd,
  onAddMember,
  onRemoveMember,
}: {
  mode: GroupMode;
  title: string;
  subtitle: string;
  groups: PolicyGroup[];
  canEdit: boolean;
  dragActive: boolean;
  dragOver: boolean;
  suggestionsId: string;
  onDragOverLane: (e: DragEvent<HTMLDivElement>) => void;
  onDragLeaveLane: (e: DragEvent<HTMLDivElement>) => void;
  onDropLane: (e: DragEvent<HTMLDivElement>) => void;
  onDragMemberStart: (e: DragEvent<HTMLSpanElement>, member: string, groupName: string) => void;
  onDragMemberEnd: () => void;
  onAddMember: (mode: GroupMode, member: string) => void;
  onRemoveMember: (groupName: string, member: string) => void;
}) {
  const [draft, setDraft] = useState("");
  const totalMembers = groups.reduce((sum, g) => sum + g.members.length, 0);
  const showGroupLabels = groups.length > 1 || (groups.length === 1 && groups[0].name !== mode);

  const submitDraft = () => {
    const trimmed = draft.trim();
    if (!trimmed) return;
    onAddMember(mode, trimmed);
    setDraft("");
  };

  return (
    <div
      onDragOver={onDragOverLane}
      onDragLeave={onDragLeaveLane}
      onDrop={onDropLane}
      data-lane={mode}
      className={cn(
        "flex flex-col justify-between gap-2.5 rounded-[3px] border bg-bg p-3 transition-colors",
        dragOver ? "border-accent bg-accent-soft/20" : dragActive ? "border-line-strong" : "border-line",
      )}
    >
      <div className="space-y-2">
        <div className="flex items-baseline justify-between gap-2">
          <div>
            <div className="text-[13px] font-semibold tracking-[-0.01em]">{title}</div>
            <div className="text-xs text-muted">{subtitle}</div>
          </div>
          {totalMembers > 0 ? <Badge tone="neutral">{totalMembers}</Badge> : null}
        </div>

        {totalMembers === 0 ? (
          <div
            className={cn(
              "rounded-[2px] border border-dashed px-2.5 py-2 text-xs text-faint",
              dragOver ? "border-accent text-accent" : "border-line",
            )}
          >
            {dragOver ? `Drop to assign to ${title}` : "Drop a model/service here or add a pattern below"}
          </div>
        ) : (
          <div className="space-y-1.5">
            {groups.map((g) => (
              <div key={g.name} className="space-y-1">
                {showGroupLabels ? (
                  <div className="font-mono text-[11px] text-muted">{g.name}</div>
                ) : null}
                <div className="flex flex-wrap gap-1.5">
                  {g.members.map((m) => (
                    <span
                      key={`${g.name}:${m}`}
                      draggable={canEdit}
                      onDragStart={(e) => onDragMemberStart(e, m, g.name)}
                      onDragEnd={onDragMemberEnd}
                      className={cn(
                        "inline-flex items-center gap-1 rounded-[2px] border border-line bg-surface px-2 py-0.5 font-mono text-[12px] text-fg",
                        canEdit && "cursor-grab active:cursor-grabbing",
                      )}
                    >
                      {canEdit ? <GripVertical className="size-3 text-faint" aria-hidden /> : null}
                      <span>{m}</span>
                      {canEdit ? (
                        <button
                          type="button"
                          aria-label={`Remove ${m} from ${g.name}`}
                          onClick={() => onRemoveMember(g.name, m)}
                          className="ml-0.5 rounded-[2px] p-0.5 text-muted hover:bg-raised hover:text-fg"
                        >
                          <X className="size-3" />
                        </button>
                      ) : null}
                    </span>
                  ))}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {canEdit ? (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            submitDraft();
          }}
          className="flex items-center gap-1.5"
        >
          <Input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            list={suggestionsId}
            placeholder="+ Add member or pattern (e.g. qwen*)"
            aria-label={`Add member or pattern to ${title}`}
            className="h-7 px-2 font-mono text-[12px]"
          />
          <Button type="submit" variant="outline" size="sm" disabled={!draft.trim()} className="h-7 px-2 text-[12px]">
            <Plus className="size-3.5" />
            Add
          </Button>
        </form>
      ) : null}
    </div>
  );
}

function RuleRow({
  rule,
  index,
  groups,
  suggestionsId,
  canEdit,
  onChange,
  onRemove,
}: {
  rule: PolicyRule;
  index: number;
  groups: PolicyGroup[];
  suggestionsId: string;
  canEdit: boolean;
  onChange: (next: PolicyRule) => void;
  onRemove: () => void;
}) {
  const groupOptions = groups.map((g) => ({ value: g.name, label: g.name }));

  if (rule.type === "max_loaded") {
    return (
      <div className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-surface px-3 py-2 text-[13px]">
        <span className="font-medium text-muted">Limit:</span>
        <span>Max</span>
        <Input
          type="number"
          min={1}
          aria-label={`Max loaded limit for rule ${index + 1}`}
          disabled={!canEdit}
          value={String(rule.maxLoaded)}
          onChange={(e) => {
            const parsed = Number.parseInt(e.target.value, 10);
            onChange({
              ...rule,
              maxLoaded: Number.isFinite(parsed) && parsed >= 1 ? parsed : 1,
            });
          }}
          className="h-7 w-16 px-2 font-mono text-[12px]"
        />
        <span>loaded</span>
        {canEdit ? (
          <button
            type="button"
            aria-label={`Delete rule ${index + 1}`}
            onClick={onRemove}
            className="ml-auto rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
          >
            <X className="size-3.5" />
          </button>
        ) : null}
      </div>
    );
  }

  if (rule.type === "idle") {
    const selType = selectorMode(rule.target);
    return (
      <div className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-surface px-3 py-2 text-[13px]">
        <span className="font-medium text-muted">When:</span>
        <Select
          aria-label={`Idle selector type for rule ${index + 1}`}
          disabled={!canEdit}
          value={selType}
          onChange={(v) => {
            const nextTarget: Selector =
              v === "any"
                ? {}
                : v === "target"
                  ? { target: "*" }
                  : v === "kind"
                    ? { kind: "service" }
                    : { group: groups[0]?.name ?? "swap" };
            onChange({ ...rule, target: nextTarget });
          }}
          options={[
            { value: "any", label: "Any loaded" },
            { value: "target", label: "Target / pattern" },
            { value: "kind", label: "Kind" },
            ...(groupOptions.length > 0 ? [{ value: "group", label: "Group" }] : []),
          ]}
          className="h-7 w-auto min-w-28 px-2 text-[12px]"
        />
        {selType === "target" ? (
          <Input
            aria-label={`Idle target pattern for rule ${index + 1}`}
            disabled={!canEdit}
            list={suggestionsId}
            value={rule.target.target ?? ""}
            onChange={(e) => onChange({ ...rule, target: { target: e.target.value } })}
            placeholder="e.g. comfyui or qwen*"
            className="h-7 w-40 px-2 font-mono text-[12px]"
          />
        ) : null}
        {selType === "kind" ? (
          <Select
            aria-label={`Idle kind for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.target.kind ?? "service"}
            onChange={(v) => onChange({ ...rule, target: { kind: v as SelectorKind } })}
            options={[
              { value: "service", label: "service" },
              { value: "runner", label: "runner" },
            ]}
            className="h-7 w-auto min-w-24 px-2 text-[12px]"
          />
        ) : null}
        {selType === "group" ? (
          <Input
            aria-label={`Idle group for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.target.group ?? ""}
            onChange={(e) => onChange({ ...rule, target: { group: e.target.value } })}
            placeholder="group name"
            className="h-7 w-32 px-2 font-mono text-[12px]"
          />
        ) : null}
        <span className="text-muted">idle for</span>
        <Input
          aria-label={`Idle duration for rule ${index + 1}`}
          disabled={!canEdit}
          value={rule.after}
          onChange={(e) => onChange({ ...rule, after: e.target.value })}
          placeholder="30m"
          className="h-7 w-20 px-2 font-mono text-[12px]"
        />
        <ArrowRight className="size-3.5 shrink-0 text-muted" aria-hidden />
        <span className="font-medium">Unload</span>
        <Select
          aria-label={`Idle unload method for rule ${index + 1}`}
          disabled={!canEdit}
          value={rule.via ?? "__default"}
          onChange={(v) => onChange({ ...rule, via: v === "__default" ? undefined : (v as EvictVia) })}
          options={[
            { value: "__default", label: "default" },
            { value: "free", label: "free" },
            { value: "stop", label: "stop" },
          ]}
          className="h-7 w-auto min-w-24 px-2 text-[12px]"
        />
        {canEdit ? (
          <button
            type="button"
            aria-label={`Delete rule ${index + 1}`}
            onClick={onRemove}
            className="ml-auto rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
          >
            <X className="size-3.5" />
          </button>
        ) : null}
      </div>
    );
  }

  // Evict rule
  const evictTargetType = selectorMode(rule.target) === "any" ? "target" : (selectorMode(rule.target) as "target" | "group" | "kind");
  const missingTarget =
    (evictTargetType === "target" && !(rule.target.target ?? "").trim()) ||
    (evictTargetType === "group" && !(rule.target.group ?? "").trim());

  const changeWhenKind = (nextKind: EvictWhen["kind"]) => {
    if (nextKind === "any") onChange({ ...rule, when: { kind: "any" } });
    else if (nextKind === "target") onChange({ ...rule, when: { kind: "target", pattern: "" } });
    else if (nextKind === "kind") onChange({ ...rule, when: { kind: "kind", value: "service" } });
    else onChange({ ...rule, when: { kind: "group", group: groups[0]?.name ?? "" } });
  };

  return (
    <div className="space-y-1 rounded-[3px] border border-line bg-surface px-3 py-2 text-[13px]">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium text-muted">When:</span>
        <Select
          aria-label={`Trigger condition for rule ${index + 1}`}
          disabled={!canEdit}
          value={rule.when.kind}
          onChange={(v) => changeWhenKind(v as EvictWhen["kind"])}
          options={[
            { value: "any", label: "Anything" },
            { value: "target", label: "Model / pattern" },
            { value: "kind", label: "Kind" },
            ...(groupOptions.length > 0 ? [{ value: "group", label: "Group" }] : []),
          ]}
          className="h-7 w-auto min-w-28 px-2 text-[12px]"
        />
        {rule.when.kind === "target" ? (
          <Input
            aria-label={`Trigger pattern for rule ${index + 1}`}
            disabled={!canEdit}
            list={suggestionsId}
            value={rule.when.pattern}
            onChange={(e) => onChange({ ...rule, when: { kind: "target", pattern: e.target.value } })}
            placeholder="e.g. Qwen-27B or qwen*"
            className="h-7 w-40 px-2 font-mono text-[12px]"
          />
        ) : null}
        {rule.when.kind === "kind" ? (
          <Select
            aria-label={`Trigger kind for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.when.value}
            onChange={(v) => onChange({ ...rule, when: { kind: "kind", value: v as SelectorKind } })}
            options={[
              { value: "service", label: "service" },
              { value: "runner", label: "runner" },
            ]}
            className="h-7 w-auto min-w-24 px-2 text-[12px]"
          />
        ) : null}
        {rule.when.kind === "group" ? (
          <Input
            aria-label={`Trigger group for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.when.group}
            onChange={(e) => onChange({ ...rule, when: { kind: "group", group: e.target.value } })}
            placeholder="group name"
            className="h-7 w-32 px-2 font-mono text-[12px]"
          />
        ) : null}
        <span className="text-muted">loads</span>

        <ArrowRight className="size-3.5 shrink-0 text-muted" aria-hidden />

        <span className="font-medium">Evict:</span>
        <Select
          aria-label={`Evict selector type for rule ${index + 1}`}
          disabled={!canEdit}
          value={evictTargetType}
          onChange={(v) => {
            const nextTarget: Selector =
              v === "kind"
                ? { kind: "service" }
                : v === "group"
                  ? { group: groups[0]?.name ?? "" }
                  : { target: "" };
            onChange({ ...rule, target: nextTarget });
          }}
          options={[
            { value: "kind", label: "Kind" },
            { value: "target", label: "Target / pattern" },
            ...(groupOptions.length > 0 ? [{ value: "group", label: "Group" }] : []),
          ]}
          className="h-7 w-auto min-w-28 px-2 text-[12px]"
        />
        {evictTargetType === "target" ? (
          <Input
            aria-label={`Evict target pattern for rule ${index + 1}`}
            disabled={!canEdit}
            list={suggestionsId}
            value={rule.target.target ?? ""}
            onChange={(e) => onChange({ ...rule, target: { target: e.target.value } })}
            placeholder="e.g. comfyui or llama/*"
            className="h-7 w-40 px-2 font-mono text-[12px]"
          />
        ) : null}
        {evictTargetType === "kind" ? (
          <Select
            aria-label={`Evict kind for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.target.kind ?? "service"}
            onChange={(v) => onChange({ ...rule, target: { kind: v as SelectorKind } })}
            options={[
              { value: "service", label: "service" },
              { value: "runner", label: "runner" },
            ]}
            className="h-7 w-auto min-w-24 px-2 text-[12px]"
          />
        ) : null}
        {evictTargetType === "group" ? (
          <Input
            aria-label={`Evict group for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.target.group ?? ""}
            onChange={(e) => onChange({ ...rule, target: { group: e.target.value } })}
            placeholder="group name"
            className="h-7 w-32 px-2 font-mono text-[12px]"
          />
        ) : null}
        <Select
          aria-label={`Evict method for rule ${index + 1}`}
          disabled={!canEdit}
          value={rule.via ?? "__default"}
          onChange={(v) => onChange({ ...rule, via: v === "__default" ? undefined : (v as EvictVia) })}
          options={[
            { value: "__default", label: "via: default" },
            { value: "free", label: "via: free" },
            { value: "stop", label: "via: stop" },
          ]}
          className="h-7 w-auto min-w-24 px-2 text-[12px]"
        />
        {canEdit ? (
          <button
            type="button"
            aria-label={`Delete rule ${index + 1}`}
            onClick={onRemove}
            className="ml-auto rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
          >
            <X className="size-3.5" />
          </button>
        ) : null}
      </div>
      {missingTarget ? <p className="text-xs text-warn">Specify a target or group to evict.</p> : null}
    </div>
  );
}

export function SchedulingPanel() {
  const can = useCan("settings.manage");
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["scheduler", "policy"],
    queryFn: () => api.get<{ yaml: string }>("/scheduler/policy"),
  });
  const modelsQ = useModels();
  const installsQ = useInstalls();

  const [text, setText] = useState("");
  const [baseYaml, setBaseYaml] = useState<string | null>(null);
  const [mode, setMode] = useState<EditorMode>("visual");
  const [modeTouched, setModeTouched] = useState(false);
  const [examplesOpen, setExamplesOpen] = useState(false);
  const [err, setErr] = useState("");
  const [yamlBroken, setYamlBroken] = useState(false);
  const [dragPayload, setDragPayload] = useState<DragPayload | null>(null);
  const [dragOverMode, setDragOverMode] = useState<GroupMode | null>(null);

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

  const unassignedTargets = useMemo(() => {
    const patterns = parsed.policy.groups.flatMap((g) => g.members);
    if (patterns.length === 0) return targetOptions;
    return targetOptions.filter((t) => !patterns.some((pat) => matchesPattern(pat, t.names)));
  }, [targetOptions, parsed.policy.groups]);

  const commitPolicy = (updater: (prev: VisualPolicy) => VisualPolicy) => {
    if (!can || parsed.unsupported) return;
    const next = updater(parsed.policy);
    setText(serializePolicyYaml(next));
    setErr("");
  };

  const addMemberToMode = (laneMode: GroupMode, member: string, fromGroup?: string) => {
    const trimmed = member.trim();
    if (!trimmed) return;
    commitPolicy((prev) => {
      let groups = prev.groups.map((g) => ({ ...g, members: [...g.members] }));
      if (fromGroup) {
        groups = groups
          .map((g) => (g.name === fromGroup ? { ...g, members: g.members.filter((m) => m !== trimmed) } : g))
          .filter((g) => g.members.length > 0);
      }
      const existingIdx = groups.findIndex((g) => g.mode === laneMode);
      if (existingIdx >= 0) {
        if (!groups[existingIdx].members.includes(trimmed)) {
          groups[existingIdx].members.push(trimmed);
        }
      } else {
        let name: string = laneMode;
        let suffix = 2;
        while (groups.some((g) => g.name === name)) {
          name = `${laneMode}-${suffix++}`;
        }
        groups.push({ name, mode: laneMode, members: [trimmed] });
      }
      return { ...prev, groups };
    });
  };

  const removeMemberFromGroup = (groupName: string, member: string) => {
    commitPolicy((prev) => ({
      ...prev,
      groups: prev.groups
        .map((g) => (g.name === groupName ? { ...g, members: g.members.filter((m) => m !== member) } : g))
        .filter((g) => g.members.length > 0),
    }));
  };

  const addRule = (kind: PolicyRule["type"]) => {
    commitPolicy((prev) => {
      let nextRule: PolicyRule;
      if (kind === "evict") {
        nextRule = {
          type: "evict",
          when: { kind: "any" },
          target: defaultEvictSelector(targetOptions, prev.groups),
        } satisfies EvictRule;
      } else if (kind === "idle") {
        nextRule = {
          type: "idle",
          target: {},
          after: "30m",
        } satisfies IdleRule;
      } else {
        nextRule = {
          type: "max_loaded",
          maxLoaded: 2,
        } satisfies MaxLoadedRule;
      }
      return { ...prev, rules: [...prev.rules, nextRule] };
    });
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
            <div className="space-y-5">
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

              {/* 1. Unassigned Models & Services Strip */}
              <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <span className="text-[13px] font-semibold tracking-[-0.01em]">
                    Unassigned models &amp; services
                  </span>
                  <span className="text-xs text-muted">Drag any chip into a group lane below</span>
                </div>
                {unassignedTargets.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {unassignedTargets.map((item) => (
                      <span
                        key={`${item.kind}:${item.id}`}
                        draggable={visualEditable}
                        title={item.id}
                        onDragStart={(e) => {
                          e.dataTransfer.setData("text/plain", item.id);
                          e.dataTransfer.effectAllowed = "move";
                          setDragPayload({ member: item.id });
                        }}
                        onDragEnd={() => {
                          setDragPayload(null);
                          setDragOverMode(null);
                        }}
                        className={cn(
                          "inline-flex items-center gap-1.5 rounded-[2px] border border-line bg-surface px-2 py-1 text-[12px]",
                          visualEditable && "cursor-grab select-none hover:border-line-strong active:cursor-grabbing",
                        )}
                      >
                        {visualEditable ? <GripVertical className="size-3 text-faint" aria-hidden /> : null}
                        <span className="font-medium text-fg">{item.label}</span>
                        {item.kind === "service" ? (
                          <span className="rounded-[2px] bg-raised px-1 text-[10px] text-muted">service</span>
                        ) : null}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="text-xs text-muted">
                    {targetOptions.length === 0
                      ? "No models or services installed yet — add a pattern like qwen* directly in any lane."
                      : "All installed models and services belong to a group. You can still add glob patterns like qwen* in any lane."}
                  </p>
                )}
              </div>

              {/* 2. Drag-and-Drop Group Lanes */}
              <div className="grid gap-3 md:grid-cols-2">
                {LANE_META.map((lane) => (
                  <GroupLane
                    key={lane.mode}
                    mode={lane.mode}
                    title={lane.title}
                    subtitle={lane.subtitle}
                    groups={policy.groups.filter((g) => g.mode === lane.mode)}
                    canEdit={visualEditable}
                    dragActive={dragPayload !== null}
                    dragOver={dragOverMode === lane.mode}
                    suggestionsId={suggestionsId}
                    onDragOverLane={(e) => {
                      if (!visualEditable) return;
                      e.preventDefault();
                      e.dataTransfer.dropEffect = "move";
                      if (dragOverMode !== lane.mode) setDragOverMode(lane.mode);
                    }}
                    onDragLeaveLane={(e) => {
                      if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                        setDragOverMode((curr) => (curr === lane.mode ? null : curr));
                      }
                    }}
                    onDropLane={(e) => {
                      if (!visualEditable) return;
                      e.preventDefault();
                      const dropped = dragPayload?.member ?? e.dataTransfer.getData("text/plain");
                      const fromGroup = dragPayload?.fromGroup;
                      setDragOverMode(null);
                      setDragPayload(null);
                      if (dropped) {
                        addMemberToMode(lane.mode, dropped, fromGroup);
                      }
                    }}
                    onDragMemberStart={(e, member, groupName) => {
                      e.dataTransfer.setData("text/plain", member);
                      e.dataTransfer.effectAllowed = "move";
                      setDragPayload({ member, fromGroup: groupName });
                    }}
                    onDragMemberEnd={() => {
                      setDragPayload(null);
                      setDragOverMode(null);
                    }}
                    onAddMember={(m, pat) => addMemberToMode(m, pat)}
                    onRemoveMember={removeMemberFromGroup}
                  />
                ))}
              </div>

              {/* 3. Visual When -> Then Rule Blocks */}
              <div className="space-y-2.5 border-t border-line pt-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Rules</h4>
                    <p className="text-xs text-muted">Automatic eviction, idle timeouts, and concurrency caps.</p>
                  </div>
                  {visualEditable ? (
                    <div className="flex flex-wrap gap-1.5">
                      <Button variant="outline" size="sm" onClick={() => addRule("evict")}>
                        <Plus className="size-3.5" />
                        Add evict rule
                      </Button>
                      <Button variant="outline" size="sm" onClick={() => addRule("idle")}>
                        <Plus className="size-3.5" />
                        Add idle rule
                      </Button>
                      <Button variant="outline" size="sm" onClick={() => addRule("max_loaded")}>
                        <Plus className="size-3.5" />
                        Add max loaded
                      </Button>
                    </div>
                  ) : null}
                </div>

                {policy.rules.length === 0 ? (
                  <p className="rounded-[3px] border border-line bg-bg px-3 py-2 text-xs text-muted">
                    No rules yet. When memory runs short, llbox unloads the lowest-priority, least-recently-used model.
                  </p>
                ) : (
                  <div className="space-y-2">
                    {policy.rules.map((rule, idx) => (
                      <RuleRow
                        key={idx}
                        rule={rule}
                        index={idx}
                        groups={policy.groups}
                        suggestionsId={suggestionsId}
                        canEdit={visualEditable}
                        onChange={(nextRule) =>
                          commitPolicy((prev) => ({
                            ...prev,
                            rules: prev.rules.map((r, i) => (i === idx ? nextRule : r)),
                          }))
                        }
                        onRemove={() =>
                          commitPolicy((prev) => ({
                            ...prev,
                            rules: prev.rules.filter((_, i) => i !== idx),
                          }))
                        }
                      />
                    ))}
                  </div>
                )}
              </div>

              {/* 4. Reserves & Priorities (compact 2-column section) */}
              <div className="grid gap-4 border-t border-line pt-4 md:grid-cols-2">
                <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3">
                  <div className="flex items-center justify-between gap-2">
                    <div>
                      <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Reserves</h4>
                      <p className="text-xs text-muted">Memory headroom kept free</p>
                    </div>
                    {visualEditable ? (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() =>
                          commitPolicy((prev) => ({
                            ...prev,
                            reserve: [
                              ...prev.reserve,
                              {
                                resource: prev.reserve.some((r) => r.resource === "gpu0") ? "ram" : "gpu0",
                                size: "1GiB",
                              },
                            ],
                          }))
                        }
                      >
                        <Plus className="size-3.5" />
                        Add reserve
                      </Button>
                    ) : null}
                  </div>
                  {policy.reserve.length === 0 ? (
                    <p className="text-xs text-muted">No reserved headroom configured.</p>
                  ) : (
                    <div className="space-y-1.5">
                      {policy.reserve.map((res, idx) => (
                        <div key={idx} className="flex items-center gap-1.5">
                          <Input
                            aria-label={`Reserve resource ${idx + 1}`}
                            disabled={!visualEditable}
                            list={resourceSuggestionsId}
                            value={res.resource}
                            onChange={(e) =>
                              commitPolicy((prev) => ({
                                ...prev,
                                reserve: prev.reserve.map((r, i) =>
                                  i === idx ? { ...r, resource: e.target.value } : r,
                                ),
                              }))
                            }
                            placeholder="gpu0"
                            className="h-7 flex-1 px-2 font-mono text-[12px]"
                          />
                          <Input
                            aria-label={`Reserve size ${idx + 1}`}
                            disabled={!visualEditable}
                            value={res.size}
                            onChange={(e) =>
                              commitPolicy((prev) => ({
                                ...prev,
                                reserve: prev.reserve.map((r, i) => (i === idx ? { ...r, size: e.target.value } : r)),
                              }))
                            }
                            placeholder="1GiB"
                            className="h-7 w-24 px-2 font-mono text-[12px]"
                          />
                          {visualEditable ? (
                            <button
                              type="button"
                              aria-label={`Remove reserve ${res.resource || idx + 1}`}
                              onClick={() =>
                                commitPolicy((prev) => ({
                                  ...prev,
                                  reserve: prev.reserve.filter((_, i) => i !== idx),
                                }))
                              }
                              className="rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
                            >
                              <X className="size-3.5" />
                            </button>
                          ) : null}
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3">
                  <div className="flex items-center justify-between gap-2">
                    <div>
                      <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Priorities</h4>
                      <p className="text-xs text-muted">Higher priority stays loaded longer</p>
                    </div>
                    {visualEditable ? (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() =>
                          commitPolicy((prev) => ({
                            ...prev,
                            priority: [
                              ...prev.priority,
                              { pattern: targetOptions[0]?.id ?? "", priority: 10 },
                            ],
                          }))
                        }
                      >
                        <Plus className="size-3.5" />
                        Add priority
                      </Button>
                    ) : null}
                  </div>
                  {policy.priority.length === 0 ? (
                    <p className="text-xs text-muted">All targets use default priority (0).</p>
                  ) : (
                    <div className="space-y-1.5">
                      {policy.priority.map((item, idx) => (
                        <div key={idx} className="flex items-center gap-1.5">
                          <Input
                            aria-label={`Priority pattern ${idx + 1}`}
                            disabled={!visualEditable}
                            list={suggestionsId}
                            value={item.pattern}
                            onChange={(e) =>
                              commitPolicy((prev) => ({
                                ...prev,
                                priority: prev.priority.map((p, i) =>
                                  i === idx ? { ...p, pattern: e.target.value } : p,
                                ),
                              }))
                            }
                            placeholder="model or pattern"
                            className="h-7 flex-1 px-2 font-mono text-[12px]"
                          />
                          <Input
                            type="number"
                            aria-label={`Priority value ${idx + 1}`}
                            disabled={!visualEditable}
                            value={String(item.priority)}
                            onChange={(e) => {
                              const parsedNum = Number.parseInt(e.target.value, 10);
                              commitPolicy((prev) => ({
                                ...prev,
                                priority: prev.priority.map((p, i) =>
                                  i === idx ? { ...p, priority: Number.isFinite(parsedNum) ? parsedNum : 0 } : p,
                                ),
                              }));
                            }}
                            className="h-7 w-20 px-2 font-mono text-[12px]"
                          />
                          {visualEditable ? (
                            <button
                              type="button"
                              aria-label={`Remove priority ${item.pattern || idx + 1}`}
                              onClick={() =>
                                commitPolicy((prev) => ({
                                  ...prev,
                                  priority: prev.priority.filter((_, i) => i !== idx),
                                }))
                              }
                              className="rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
                            >
                              <X className="size-3.5" />
                            </button>
                          ) : null}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>

              {policy.claims.length > 0 || policy.prefer.length > 0 ? (
                <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3 text-xs">
                  <div className="font-medium text-fg">Overrides preserved from policy</div>
                  <div className="flex flex-wrap gap-1.5">
                    {policy.claims.map((c, idx) => (
                      <span
                        key={`claim:${c.pattern}:${idx}`}
                        className="inline-flex items-center gap-1 rounded-[2px] border border-line bg-surface px-2 py-0.5 font-mono"
                      >
                        claims {c.pattern}: {c.resources.map((r) => `${r.resource}=${r.size}`).join(", ")}
                        {visualEditable ? (
                          <button
                            type="button"
                            aria-label={`Remove claims for ${c.pattern}`}
                            onClick={() =>
                              commitPolicy((prev) => ({
                                ...prev,
                                claims: prev.claims.filter((_, i) => i !== idx),
                              }))
                            }
                            className="ml-0.5 text-muted hover:text-fg"
                          >
                            <X className="size-3" />
                          </button>
                        ) : null}
                      </span>
                    ))}
                    {policy.prefer.map((p, idx) => (
                      <span
                        key={`prefer:${p.pattern}:${idx}`}
                        className="inline-flex items-center gap-1 rounded-[2px] border border-line bg-surface px-2 py-0.5 font-mono"
                      >
                        prefer {p.pattern}: {p.via}
                        {visualEditable ? (
                          <button
                            type="button"
                            aria-label={`Remove prefer for ${p.pattern}`}
                            onClick={() =>
                              commitPolicy((prev) => ({
                                ...prev,
                                prefer: prev.prefer.filter((_, i) => i !== idx),
                              }))
                            }
                            className="ml-0.5 text-muted hover:text-fg"
                          >
                            <X className="size-3" />
                          </button>
                        ) : null}
                      </span>
                    ))}
                  </div>
                </div>
              ) : null}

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
