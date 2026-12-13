import { useEffect, useState } from "react";
import { ArrowRight, ChevronDown, ChevronRight, Plus, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, type Option } from "@/components/ui/select";
import {
  matchedTargets,
  type EvictRule,
  type EvictVia,
  type EvictWhen,
  type IdleRule,
  type MaxLoadedRule,
  type PolicyClaim,
  type PolicyGroup,
  type PolicyPrefer,
  type PolicyRule,
  type Selector,
  type SelectorKind,
  type TargetOption,
  type VisualPolicy,
} from "./scheduling-policy";

export type SchedulingRulesSectionProps = {
  policy: VisualPolicy;
  targetOptions: TargetOption[];
  canEdit: boolean;
  suggestionsId: string;
  resourceSuggestionsId: string;
  onCommit: (updater: (prev: VisualPolicy) => VisualPolicy) => void;
};

const PRIORITY_PRESETS = [-10, 0, 10, 50] as const;

const KIND_OPTIONS: Option[] = [
  { value: "service", label: "service" },
  { value: "runner", label: "runner" },
];

const PREFER_OPTIONS: Option[] = [
  { value: "free", label: "free", hint: "Release VRAM, keep process" },
  { value: "stop", label: "stop", hint: "Stop process" },
];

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

function buildGroupSelectOptions(groups: PolicyGroup[], currentGroup: string | undefined): Option[] {
  const options: Option[] = groups.map((g) => ({
    value: g.name,
    label: `${g.name} (${g.mode})`,
  }));
  if (currentGroup && !groups.some((g) => g.name === currentGroup)) {
    options.push({ value: currentGroup, label: currentGroup });
  }
  return options;
}

function MatchCountPill({
  pattern,
  targetOptions,
}: {
  pattern: string;
  targetOptions: TargetOption[];
}) {
  const trimmed = pattern.trim();
  if (!trimmed) return null;
  const matched = matchedTargets(trimmed, targetOptions);
  const count = matched.length;
  const zeroWithTargets = count === 0 && targetOptions.length > 0;
  return (
    <span
      title={
        count > 0
          ? matched.map((t) => t.label || t.id).join(", ")
          : "No installed targets match this pattern"
      }
      className={cn(
        "inline-flex h-5 items-center rounded-[2px] border px-1.5 text-[11px] font-medium tabular-nums whitespace-nowrap",
        zeroWithTargets
          ? "border-warn/40 bg-warn-soft/50 text-warn"
          : "border-line bg-bg text-muted",
      )}
    >
      {count === 1 ? "1 match" : `${count} matches`}
    </span>
  );
}

function GroupSelect({
  value,
  groups,
  disabled,
  ariaLabel,
  onChange,
}: {
  value: string | undefined;
  groups: PolicyGroup[];
  disabled: boolean;
  ariaLabel: string;
  onChange: (group: string) => void;
}) {
  const options = buildGroupSelectOptions(groups, value);
  return (
    <Select
      aria-label={ariaLabel}
      disabled={disabled || options.length === 0}
      value={value || undefined}
      onChange={onChange}
      placeholder={options.length === 0 ? "No groups defined" : "Choose group…"}
      options={options}
      className="h-7 w-auto min-w-36 px-2 text-[12px]"
    />
  );
}

function NumericInput({
  value,
  min,
  ariaLabel,
  disabled,
  className,
  onCommit,
}: {
  value: number;
  min?: number;
  ariaLabel: string;
  disabled: boolean;
  className?: string;
  onCommit: (next: number) => void;
}) {
  const [draft, setDraft] = useState(String(value));
  const [focused, setFocused] = useState(false);

  useEffect(() => {
    setDraft(String(value));
  }, [value]);

  const parse = (raw: string): number | null => {
    const trimmed = raw.trim();
    if (!/^-?\d+$/.test(trimmed)) return null;
    const n = Number.parseInt(trimmed, 10);
    if (!Number.isFinite(n)) return null;
    if (min !== undefined && n < min) return null;
    return n;
  };

  return (
    <Input
      type="text"
      inputMode="numeric"
      aria-label={ariaLabel}
      disabled={disabled}
      value={focused ? draft : String(value)}
      onFocus={() => {
        setDraft(String(value));
        setFocused(true);
      }}
      onChange={(e) => {
        const raw = e.target.value;
        setDraft(raw);
        const parsed = parse(raw);
        if (parsed !== null && parsed !== value) {
          onCommit(parsed);
        }
      }}
      onBlur={() => {
        setFocused(false);
        const parsed = parse(draft);
        if (parsed !== null) {
          if (parsed !== value) onCommit(parsed);
          setDraft(String(parsed));
        } else {
          setDraft(String(value));
        }
      }}
      className={className}
    />
  );
}

function RuleRow({
  rule,
  index,
  groups,
  targetOptions,
  suggestionsId,
  canEdit,
  onChange,
  onRemove,
}: {
  rule: PolicyRule;
  index: number;
  groups: PolicyGroup[];
  targetOptions: TargetOption[];
  suggestionsId: string;
  canEdit: boolean;
  onChange: (next: PolicyRule) => void;
  onRemove: () => void;
}) {
  if (rule.type === "max_loaded") {
    return (
      <div className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-surface px-3 py-2 text-[13px]">
        <span className="font-medium text-muted">Limit:</span>
        <span>Max</span>
        <NumericInput
          min={1}
          ariaLabel={`Max loaded limit for rule ${index + 1}`}
          disabled={!canEdit}
          value={rule.maxLoaded}
          onCommit={(maxLoaded) => onChange({ ...rule, maxLoaded })}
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
    const showGroupOption = groups.length > 0 || selType === "group";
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
                    : { group: groups[0]?.name ?? "" };
            onChange({ ...rule, target: nextTarget });
          }}
          options={[
            { value: "any", label: "Any loaded" },
            { value: "target", label: "Target / pattern" },
            { value: "kind", label: "Kind" },
            ...(showGroupOption ? [{ value: "group", label: "Group" }] : []),
          ]}
          className="h-7 w-auto min-w-28 px-2 text-[12px]"
        />
        {selType === "target" ? (
          <div className="flex items-center gap-1.5">
            <Input
              aria-label={`Idle target pattern for rule ${index + 1}`}
              disabled={!canEdit}
              list={suggestionsId}
              value={rule.target.target ?? ""}
              onChange={(e) => onChange({ ...rule, target: { target: e.target.value } })}
              placeholder="e.g. comfyui or qwen*"
              className="h-7 w-40 px-2 font-mono text-[12px]"
            />
            <MatchCountPill pattern={rule.target.target ?? ""} targetOptions={targetOptions} />
          </div>
        ) : null}
        {selType === "kind" ? (
          <Select
            aria-label={`Idle kind for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.target.kind ?? "service"}
            onChange={(v) => onChange({ ...rule, target: { kind: v as SelectorKind } })}
            options={KIND_OPTIONS}
            className="h-7 w-auto min-w-24 px-2 text-[12px]"
          />
        ) : null}
        {selType === "group" ? (
          <GroupSelect
            ariaLabel={`Idle group for rule ${index + 1}`}
            disabled={!canEdit}
            groups={groups}
            value={rule.target.group}
            onChange={(group) => onChange({ ...rule, target: { group } })}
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
  const evictTargetType =
    selectorMode(rule.target) === "any"
      ? "target"
      : (selectorMode(rule.target) as "target" | "group" | "kind");
  const missingTarget =
    (evictTargetType === "target" && !(rule.target.target ?? "").trim()) ||
    (evictTargetType === "group" && !(rule.target.group ?? "").trim());
  const showWhenGroupOption = groups.length > 0 || rule.when.kind === "group";
  const showTargetGroupOption = groups.length > 0 || evictTargetType === "group";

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
            ...(showWhenGroupOption ? [{ value: "group", label: "Group" }] : []),
          ]}
          className="h-7 w-auto min-w-28 px-2 text-[12px]"
        />
        {rule.when.kind === "target" ? (
          <div className="flex items-center gap-1.5">
            <Input
              aria-label={`Trigger pattern for rule ${index + 1}`}
              disabled={!canEdit}
              list={suggestionsId}
              value={rule.when.pattern}
              onChange={(e) => onChange({ ...rule, when: { kind: "target", pattern: e.target.value } })}
              placeholder="e.g. Qwen-27B or qwen*"
              className="h-7 w-40 px-2 font-mono text-[12px]"
            />
            <MatchCountPill pattern={rule.when.pattern} targetOptions={targetOptions} />
          </div>
        ) : null}
        {rule.when.kind === "kind" ? (
          <Select
            aria-label={`Trigger kind for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.when.value}
            onChange={(v) => onChange({ ...rule, when: { kind: "kind", value: v as SelectorKind } })}
            options={KIND_OPTIONS}
            className="h-7 w-auto min-w-24 px-2 text-[12px]"
          />
        ) : null}
        {rule.when.kind === "group" ? (
          <GroupSelect
            ariaLabel={`Trigger group for rule ${index + 1}`}
            disabled={!canEdit}
            groups={groups}
            value={rule.when.group}
            onChange={(group) => onChange({ ...rule, when: { kind: "group", group } })}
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
            ...(showTargetGroupOption ? [{ value: "group", label: "Group" }] : []),
          ]}
          className="h-7 w-auto min-w-28 px-2 text-[12px]"
        />
        {evictTargetType === "target" ? (
          <div className="flex items-center gap-1.5">
            <Input
              aria-label={`Evict target pattern for rule ${index + 1}`}
              disabled={!canEdit}
              list={suggestionsId}
              value={rule.target.target ?? ""}
              onChange={(e) => onChange({ ...rule, target: { target: e.target.value } })}
              placeholder="e.g. comfyui or llama/*"
              className="h-7 w-40 px-2 font-mono text-[12px]"
            />
            <MatchCountPill pattern={rule.target.target ?? ""} targetOptions={targetOptions} />
          </div>
        ) : null}
        {evictTargetType === "kind" ? (
          <Select
            aria-label={`Evict kind for rule ${index + 1}`}
            disabled={!canEdit}
            value={rule.target.kind ?? "service"}
            onChange={(v) => onChange({ ...rule, target: { kind: v as SelectorKind } })}
            options={KIND_OPTIONS}
            className="h-7 w-auto min-w-24 px-2 text-[12px]"
          />
        ) : null}
        {evictTargetType === "group" ? (
          <GroupSelect
            ariaLabel={`Evict group for rule ${index + 1}`}
            disabled={!canEdit}
            groups={groups}
            value={rule.target.group}
            onChange={(group) => onChange({ ...rule, target: { group } })}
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

export function SchedulingRulesSection({
  policy,
  targetOptions,
  canEdit,
  suggestionsId,
  resourceSuggestionsId,
  onCommit,
}: SchedulingRulesSectionProps) {
  const hasOverrides = policy.prefer.length > 0 || policy.claims.length > 0;
  const [advancedManual, setAdvancedManual] = useState<boolean | null>(null);
  const advancedOpen = advancedManual ?? hasOverrides;
  const overrideCount = policy.prefer.length + policy.claims.length;

  const addRule = (kind: PolicyRule["type"]) => {
    onCommit((prev) => {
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

  const addReserveEntry = (resource: string, size: string) => {
    onCommit((prev) => ({
      ...prev,
      reserve: [...prev.reserve, { resource, size }],
    }));
  };

  const updateClaim = (idx: number, updater: (claim: PolicyClaim) => PolicyClaim) => {
    onCommit((prev) => ({
      ...prev,
      claims: prev.claims.map((c, i) => (i === idx ? updater(c) : c)),
    }));
  };

  const updatePrefer = (idx: number, next: PolicyPrefer) => {
    onCommit((prev) => ({
      ...prev,
      prefer: prev.prefer.map((p, i) => (i === idx ? next : p)),
    }));
  };

  return (
    <>
      {/* 3. Visual When -> Then Rule Blocks */}
      <div className="space-y-2.5 border-t border-line pt-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Rules</h4>
            <p className="text-xs text-muted">Automatic eviction, idle timeouts, and concurrency caps.</p>
          </div>
          {canEdit ? (
            <div className="flex flex-wrap gap-1.5">
              <Button variant="outline" size="sm" onClick={() => addRule("evict")}>
                <Plus className="size-3.5" />
                Evict
              </Button>
              <Button variant="outline" size="sm" onClick={() => addRule("idle")}>
                <Plus className="size-3.5" />
                Idle timeout
              </Button>
              <Button variant="outline" size="sm" onClick={() => addRule("max_loaded")}>
                <Plus className="size-3.5" />
                Max loaded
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
                targetOptions={targetOptions}
                suggestionsId={suggestionsId}
                canEdit={canEdit}
                onChange={(nextRule) =>
                  onCommit((prev) => ({
                    ...prev,
                    rules: prev.rules.map((r, i) => (i === idx ? nextRule : r)),
                  }))
                }
                onRemove={() =>
                  onCommit((prev) => ({
                    ...prev,
                    rules: prev.rules.filter((_, i) => i !== idx),
                  }))
                }
              />
            ))}
          </div>
        )}
      </div>

      {/* 4. Reserves & Priorities (2-column grid) */}
      <div className="grid gap-4 border-t border-line pt-4 md:grid-cols-2">
        <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Reserves</h4>
              <p className="text-xs text-muted">Memory headroom kept free</p>
            </div>
            {canEdit ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  addReserveEntry(policy.reserve.some((r) => r.resource === "gpu0") ? "ram" : "gpu0", "1GiB")
                }
              >
                <Plus className="size-3.5" />
                Add reserve
              </Button>
            ) : null}
          </div>
          {policy.reserve.length === 0 ? (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <p className="text-xs text-muted">No reserved headroom configured.</p>
              {canEdit ? (
                <div className="flex flex-wrap gap-1.5">
                  <button
                    type="button"
                    onClick={() => addReserveEntry("gpu0", "1GiB")}
                    className="inline-flex items-center gap-1 rounded-[2px] border border-line bg-surface px-2 py-0.5 font-mono text-[11px] text-muted hover:border-line-strong hover:text-fg"
                  >
                    <Plus className="size-3" />
                    gpu0 1GiB
                  </button>
                  <button
                    type="button"
                    onClick={() => addReserveEntry("ram", "4GiB")}
                    className="inline-flex items-center gap-1 rounded-[2px] border border-line bg-surface px-2 py-0.5 font-mono text-[11px] text-muted hover:border-line-strong hover:text-fg"
                  >
                    <Plus className="size-3" />
                    ram 4GiB
                  </button>
                </div>
              ) : null}
            </div>
          ) : (
            <div className="space-y-1.5">
              {policy.reserve.map((res, idx) => (
                <div key={idx} className="flex items-center gap-1.5">
                  <Input
                    aria-label={`Reserve resource ${idx + 1}`}
                    disabled={!canEdit}
                    list={resourceSuggestionsId}
                    value={res.resource}
                    onChange={(e) =>
                      onCommit((prev) => ({
                        ...prev,
                        reserve: prev.reserve.map((r, i) =>
                          i === idx ? { ...r, resource: e.target.value } : r,
                        ),
                      }))
                    }
                    placeholder="gpu0"
                    className="h-7 min-w-0 flex-1 px-2 font-mono text-[12px]"
                  />
                  <Input
                    aria-label={`Reserve size ${idx + 1}`}
                    disabled={!canEdit}
                    value={res.size}
                    onChange={(e) =>
                      onCommit((prev) => ({
                        ...prev,
                        reserve: prev.reserve.map((r, i) =>
                          i === idx ? { ...r, size: e.target.value } : r,
                        ),
                      }))
                    }
                    placeholder="1GiB"
                    className="h-7 w-24 px-2 font-mono text-[12px]"
                  />
                  {canEdit ? (
                    <button
                      type="button"
                      aria-label={`Remove reserve ${res.resource || idx + 1}`}
                      onClick={() =>
                        onCommit((prev) => ({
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
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Priorities</h4>
              <p className="text-xs text-muted">Higher priority stays loaded longer (default 0)</p>
            </div>
            {canEdit ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  onCommit((prev) => ({
                    ...prev,
                    priority: [...prev.priority, { pattern: targetOptions[0]?.id ?? "", priority: 10 }],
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
                <div
                  key={idx}
                  className="flex flex-wrap items-center gap-1.5 rounded-[3px] border border-line bg-surface px-2 py-1.5"
                >
                  <Input
                    aria-label={`Priority pattern ${idx + 1}`}
                    disabled={!canEdit}
                    list={suggestionsId}
                    value={item.pattern}
                    onChange={(e) =>
                      onCommit((prev) => ({
                        ...prev,
                        priority: prev.priority.map((p, i) =>
                          i === idx ? { ...p, pattern: e.target.value } : p,
                        ),
                      }))
                    }
                    placeholder="model or pattern"
                    className="h-7 min-w-28 flex-1 px-2 font-mono text-[12px]"
                  />
                  <div className="flex items-center gap-1">
                    {PRIORITY_PRESETS.map((preset) => {
                      const active = item.priority === preset;
                      const label = preset > 0 ? `+${preset}` : String(preset);
                      return (
                        <button
                          key={preset}
                          type="button"
                          disabled={!canEdit}
                          aria-label={`Set priority ${label} for ${item.pattern || `row ${idx + 1}`}`}
                          aria-pressed={active}
                          onClick={() =>
                            onCommit((prev) => ({
                              ...prev,
                              priority: prev.priority.map((p, i) =>
                                i === idx ? { ...p, priority: preset } : p,
                              ),
                            }))
                          }
                          className={cn(
                            "h-6 rounded-[2px] border px-1.5 font-mono text-[11px] tabular-nums transition-colors disabled:opacity-50",
                            active
                              ? "border-accent bg-accent-soft text-accent font-medium"
                              : "border-line bg-bg text-muted hover:border-line-strong hover:text-fg",
                          )}
                        >
                          {label}
                        </button>
                      );
                    })}
                  </div>
                  <NumericInput
                    ariaLabel={`Priority value ${idx + 1}`}
                    disabled={!canEdit}
                    value={item.priority}
                    onCommit={(priority) =>
                      onCommit((prev) => ({
                        ...prev,
                        priority: prev.priority.map((p, i) => (i === idx ? { ...p, priority } : p)),
                      }))
                    }
                    className="h-7 w-16 px-2 font-mono text-[12px]"
                  />
                  {canEdit ? (
                    <button
                      type="button"
                      aria-label={`Remove priority ${item.pattern || idx + 1}`}
                      onClick={() =>
                        onCommit((prev) => ({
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

      {/* 5. Collapsible Advanced Overrides (Prefer & Memory claims) */}
      <div className="rounded-[3px] border border-line bg-bg">
        <button
          type="button"
          aria-expanded={advancedOpen}
          onClick={() => setAdvancedManual(!advancedOpen)}
          className="flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left text-[13px] font-medium text-fg hover:bg-raised/50"
        >
          <span className="inline-flex items-center gap-2">
            {advancedOpen ? (
              <ChevronDown className="size-3.5 shrink-0 text-muted" aria-hidden />
            ) : (
              <ChevronRight className="size-3.5 shrink-0 text-muted" aria-hidden />
            )}
            <span>Advanced overrides — eviction method &amp; memory claims</span>
          </span>
          {overrideCount > 0 ? <Badge tone="neutral">{overrideCount}</Badge> : null}
        </button>

        {advancedOpen ? (
          <div className="space-y-4 border-t border-line p-3">
            {/* Prefer (free vs stop) */}
            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h5 className="text-[13px] font-semibold tracking-[-0.01em]">Prefer</h5>
                  <p className="text-xs text-muted">
                    Evict via <span className="font-mono">free</span> (release VRAM, keep process) or{" "}
                    <span className="font-mono">stop</span> (stop process).
                  </p>
                </div>
                {canEdit ? (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      onCommit((prev) => ({
                        ...prev,
                        prefer: [...prev.prefer, { pattern: targetOptions[0]?.id ?? "", via: "free" }],
                      }))
                    }
                  >
                    <Plus className="size-3.5" />
                    Add prefer
                  </Button>
                ) : null}
              </div>

              {policy.prefer.length === 0 ? (
                <p className="text-xs text-muted">No per-target eviction method overrides.</p>
              ) : (
                <div className="space-y-1.5">
                  {policy.prefer.map((item, idx) => (
                    <div
                      key={idx}
                      className="flex flex-wrap items-center gap-2 rounded-[3px] border border-line bg-surface px-2.5 py-1.5"
                    >
                      <Input
                        aria-label={`Prefer pattern ${idx + 1}`}
                        disabled={!canEdit}
                        list={suggestionsId}
                        value={item.pattern}
                        onChange={(e) => updatePrefer(idx, { ...item, pattern: e.target.value })}
                        placeholder="model or pattern"
                        className="h-7 min-w-36 flex-1 px-2 font-mono text-[12px]"
                      />
                      <MatchCountPill pattern={item.pattern} targetOptions={targetOptions} />
                      <Select
                        aria-label={`Prefer eviction method ${idx + 1}`}
                        disabled={!canEdit}
                        value={item.via}
                        onChange={(v) => updatePrefer(idx, { ...item, via: v as EvictVia })}
                        options={PREFER_OPTIONS}
                        className="h-7 w-auto min-w-24 px-2 font-mono text-[12px]"
                      />
                      {canEdit ? (
                        <button
                          type="button"
                          aria-label={`Remove prefer ${item.pattern || idx + 1}`}
                          onClick={() =>
                            onCommit((prev) => ({
                              ...prev,
                              prefer: prev.prefer.filter((_, i) => i !== idx),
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

            {/* Memory claims */}
            <div className="space-y-2 border-t border-line pt-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h5 className="text-[13px] font-semibold tracking-[-0.01em]">Memory claims</h5>
                  <p className="text-xs text-muted">
                    Override estimated resource usage per target or pattern.
                  </p>
                </div>
                {canEdit ? (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      onCommit((prev) => ({
                        ...prev,
                        claims: [
                          ...prev.claims,
                          {
                            pattern: targetOptions[0]?.id ?? "",
                            resources: [{ resource: "gpu0", size: "12GiB" }],
                          },
                        ],
                      }))
                    }
                  >
                    <Plus className="size-3.5" />
                    Add claim
                  </Button>
                ) : null}
              </div>

              {policy.claims.length === 0 ? (
                <p className="text-xs text-muted">No memory claim overrides configured.</p>
              ) : (
                <div className="space-y-2">
                  {policy.claims.map((claim, idx) => (
                    <div
                      key={idx}
                      className="space-y-1.5 rounded-[3px] border border-line bg-surface px-2.5 py-2"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <Input
                          aria-label={`Claim pattern ${idx + 1}`}
                          disabled={!canEdit}
                          list={suggestionsId}
                          value={claim.pattern}
                          onChange={(e) =>
                            updateClaim(idx, (c) => ({ ...c, pattern: e.target.value }))
                          }
                          placeholder="model or pattern"
                          className="h-7 min-w-36 flex-1 px-2 font-mono text-[12px]"
                        />
                        <MatchCountPill pattern={claim.pattern} targetOptions={targetOptions} />
                        {canEdit ? (
                          <>
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() =>
                                updateClaim(idx, (c) => ({
                                  ...c,
                                  resources: [
                                    ...c.resources,
                                    {
                                      resource: c.resources.some((r) => r.resource === "gpu0")
                                        ? "ram"
                                        : "gpu0",
                                      size: "4GiB",
                                    },
                                  ],
                                }))
                              }
                            >
                              <Plus className="size-3.5" />
                              Resource
                            </Button>
                            <button
                              type="button"
                              aria-label={`Remove claim ${claim.pattern || idx + 1}`}
                              onClick={() =>
                                onCommit((prev) => ({
                                  ...prev,
                                  claims: prev.claims.filter((_, i) => i !== idx),
                                }))
                              }
                              className="rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
                            >
                              <X className="size-3.5" />
                            </button>
                          </>
                        ) : null}
                      </div>

                      {claim.resources.length > 0 ? (
                        <div className="flex flex-wrap gap-1.5">
                          {claim.resources.map((res, resIdx) => (
                            <div
                              key={resIdx}
                              className="flex items-center gap-1 rounded-[2px] border border-line bg-bg px-1.5 py-1"
                            >
                              <Input
                                aria-label={`Claim ${idx + 1} resource ${resIdx + 1}`}
                                disabled={!canEdit}
                                list={resourceSuggestionsId}
                                value={res.resource}
                                onChange={(e) =>
                                  updateClaim(idx, (c) => ({
                                    ...c,
                                    resources: c.resources.map((r, ri) =>
                                      ri === resIdx ? { ...r, resource: e.target.value } : r,
                                    ),
                                  }))
                                }
                                placeholder="gpu0"
                                className="h-6 w-20 px-1.5 font-mono text-[12px]"
                              />
                              <Input
                                aria-label={`Claim ${idx + 1} size ${resIdx + 1}`}
                                disabled={!canEdit}
                                value={res.size}
                                onChange={(e) =>
                                  updateClaim(idx, (c) => ({
                                    ...c,
                                    resources: c.resources.map((r, ri) =>
                                      ri === resIdx ? { ...r, size: e.target.value } : r,
                                    ),
                                  }))
                                }
                                placeholder="12GiB"
                                className="h-6 w-24 px-1.5 font-mono text-[12px]"
                              />
                              {canEdit && claim.resources.length > 1 ? (
                                <button
                                  type="button"
                                  aria-label={`Remove resource ${res.resource || resIdx + 1} from claim ${claim.pattern || idx + 1}`}
                                  onClick={() =>
                                    updateClaim(idx, (c) => ({
                                      ...c,
                                      resources: c.resources.filter((_, ri) => ri !== resIdx),
                                    }))
                                  }
                                  className="rounded-[2px] p-0.5 text-muted hover:bg-raised hover:text-fg"
                                >
                                  <X className="size-3" />
                                </button>
                              ) : null}
                            </div>
                          ))}
                        </div>
                      ) : null}
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        ) : null}
      </div>
    </>
  );
}
