import { useMemo, useState } from "react";
import { ArrowRight, Pin, PinOff, RefreshCw, Search, Trash2, X, Zap } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge, type Tone } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  analyzeCoexistence,
  matchesPattern,
  targetPriority,
  uniqueGroupName,
  type CoexistenceRelation,
  type EvictRule,
  type PolicyGroup,
  type TargetOption,
  type VisualPolicy,
} from "./scheduling-policy";

export type SchedulingMatrixProps = {
  policy: VisualPolicy;
  targetOptions: TargetOption[];
  canEdit: boolean;
  onCommit: (updater: (prev: VisualPolicy) => VisualPolicy) => void;
};

type SelectedCell = {
  loadingKey: string;
  runningKey: string;
};

const RELATION_META: Record<
  Exclude<CoexistenceRelation, "self">,
  {
    label: string;
    cellLabel: string;
    tone: Tone;
    cellClass: string;
    legendClass: string;
  }
> = {
  coexist: {
    label: "Coexist",
    cellLabel: "OK",
    tone: "ok",
    cellClass: "bg-ok-soft/40 text-ok hover:bg-ok-soft/75",
    legendClass: "border-ok/30 bg-ok-soft",
  },
  swap: {
    label: "Swap",
    cellLabel: "Swap",
    tone: "warn",
    cellClass: "bg-warn-soft text-warn hover:brightness-95",
    legendClass: "border-warn/30 bg-warn-soft",
  },
  evict: {
    label: "Evicts",
    cellLabel: "Evict",
    tone: "bad",
    cellClass: "bg-bad-soft text-bad hover:brightness-95",
    legendClass: "border-bad/30 bg-bad-soft",
  },
  pinned: {
    label: "Pinned",
    cellLabel: "Pin",
    tone: "accent",
    cellClass: "bg-accent-soft text-accent hover:brightness-95",
    legendClass: "border-accent/30 bg-accent-soft",
  },
};

const LEGEND_ITEMS: ReadonlyArray<{ relation: Exclude<CoexistenceRelation, "self">; label: string }> = [
  { relation: "coexist", label: "Coexist" },
  { relation: "swap", label: "Swap" },
  { relation: "evict", label: "Evicts" },
  { relation: "pinned", label: "Pinned" },
];

function targetKey(t: TargetOption): string {
  return `${t.kind}:${t.id}`;
}

function targetTooltip(t: TargetOption): string {
  return t.label !== t.id ? `${t.label} (${t.id})` : t.label;
}

function isExactPairEvictRule(rule: VisualPolicy["rules"][number], loadingId: string, runningId: string): rule is EvictRule {
  return (
    rule.type === "evict" &&
    rule.when.kind === "target" &&
    rule.when.pattern === loadingId &&
    rule.target.target === runningId &&
    !rule.target.group &&
    !rule.target.kind
  );
}

function addTargetToPersistentGroup(groups: PolicyGroup[], targetId: string): PolicyGroup[] {
  const next = groups.map((g) => ({ ...g, members: [...g.members] }));
  const persistentIdx = next.findIndex((g) => g.mode === "persistent");
  if (persistentIdx >= 0) {
    if (!next[persistentIdx].members.includes(targetId)) {
      next[persistentIdx].members.push(targetId);
    }
    return next;
  }
  const name = uniqueGroupName(next, "pinned");
  next.push({ name, mode: "persistent", members: [targetId] });
  return next;
}

export function SchedulingMatrix({ policy, targetOptions, canEdit, onCommit }: SchedulingMatrixProps) {
  const [filter, setFilter] = useState("");
  const [selected, setSelected] = useState<SelectedCell | null>(null);

  const showFilter = targetOptions.length > 8;
  const visibleTargets = useMemo(() => {
    const q = showFilter ? filter.trim().toLowerCase() : "";
    if (!q) return targetOptions;
    return targetOptions.filter(
      (t) =>
        t.label.toLowerCase().includes(q) ||
        t.id.toLowerCase().includes(q) ||
        t.names.some((n) => n.toLowerCase().includes(q)),
    );
  }, [targetOptions, showFilter, filter]);

  const selectedPair = useMemo(() => {
    if (!selected) return null;
    const loading = targetOptions.find((t) => targetKey(t) === selected.loadingKey);
    const running = targetOptions.find((t) => targetKey(t) === selected.runningKey);
    if (!loading || !running) return null;
    const result = analyzeCoexistence(policy, loading, running);
    if (result.relation === "self") return null;
    return { loading, running, result };
  }, [selected, targetOptions, policy]);

  if (targetOptions.length < 2) {
    return (
      <div className="rounded-[3px] border border-dashed border-line bg-raised/40 px-4 py-5 text-center text-[13px] text-muted">
        At least 2 models or services are needed to display the pairwise coexistence matrix.
      </div>
    );
  }

  const handleSwapPair = (loading: TargetOption, running: TargetOption) => {
    onCommit((prev) => {
      const nextGroups = prev.groups.map((g) => ({ ...g, members: [...g.members] }));
      const existingIdx = nextGroups.findIndex(
        (g) =>
          g.mode === "swap" &&
          (g.members.some((m) => matchesPattern(m, loading.names)) ||
            g.members.some((m) => matchesPattern(m, running.names))),
      );

      if (existingIdx >= 0) {
        const group = nextGroups[existingIdx];
        if (!group.members.some((m) => matchesPattern(m, loading.names))) {
          group.members.push(loading.id);
        }
        if (!group.members.some((m) => matchesPattern(m, running.names))) {
          group.members.push(running.id);
        }
      } else {
        const name = uniqueGroupName(nextGroups, "swap");
        nextGroups.push({
          name,
          mode: "swap",
          members: [loading.id, running.id],
        });
      }

      return { ...prev, groups: nextGroups };
    });
  };

  const handleAddEvictRule = (loading: TargetOption, running: TargetOption) => {
    onCommit((prev) => ({
      ...prev,
      rules: [
        ...prev.rules,
        {
          type: "evict",
          when: { kind: "target", pattern: loading.id },
          target: { target: running.id },
        },
      ],
    }));
  };

  const handleRemoveExactEvictRule = (loading: TargetOption, running: TargetOption) => {
    onCommit((prev) => ({
      ...prev,
      rules: prev.rules.filter((r) => !isExactPairEvictRule(r, loading.id, running.id)),
    }));
  };

  const handlePinRunning = (running: TargetOption) => {
    onCommit((prev) => ({
      ...prev,
      groups: addTargetToPersistentGroup(prev.groups, running.id),
    }));
  };

  const handleUnpinRunning = (running: TargetOption) => {
    onCommit((prev) => ({
      ...prev,
      groups: prev.groups
        .map((g) =>
          g.mode === "persistent"
            ? { ...g, members: g.members.filter((m) => m !== running.id) }
            : g,
        )
        .filter((g) => g.members.length > 0),
    }));
  };

  const hasExactEvict =
    selectedPair !== null &&
    policy.rules.some((r) => isExactPairEvictRule(r, selectedPair.loading.id, selectedPair.running.id));

  const hasExactPersistent =
    selectedPair !== null &&
    policy.groups.some((g) => g.mode === "persistent" && g.members.includes(selectedPair.running.id));

  return (
    <div className="space-y-3">
      {/* Filter & Legend bar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        {showFilter ? (
          <div className="relative w-full sm:w-64">
            <Search
              className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint"
              aria-hidden
            />
            <Input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="Filter targets…"
              aria-label="Filter matrix targets"
              className="h-7 pr-7 pl-8 text-[12px]"
            />
            {filter ? (
              <button
                type="button"
                aria-label="Clear target filter"
                onClick={() => setFilter("")}
                className="absolute top-1/2 right-1.5 -translate-y-1/2 rounded-[2px] p-0.5 text-muted hover:bg-raised hover:text-fg"
              >
                <X className="size-3" />
              </button>
            ) : null}
          </div>
        ) : (
          <span className="text-xs text-muted">
            Click any cell to inspect rules or adjust coexistence.
          </span>
        )}

        <div className="flex flex-wrap items-center gap-3 text-[11px] text-muted" aria-label="Matrix legend">
          {LEGEND_ITEMS.map((item) => {
            const meta = RELATION_META[item.relation];
            return (
              <span key={item.relation} className="inline-flex items-center gap-1.5">
                <span className={cn("inline-block size-2.5 shrink-0 rounded-[2px] border", meta.legendClass)} />
                <span>{item.label}</span>
              </span>
            );
          })}
        </div>
      </div>

      {/* Matrix table */}
      {visibleTargets.length === 0 ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-[3px] border border-dashed border-line bg-raised/40 px-3 py-3 text-[12px] text-muted">
          <span>No targets match &ldquo;{filter.trim()}&rdquo;.</span>
          <Button type="button" variant="outline" size="sm" onClick={() => setFilter("")} className="h-6 px-2 text-[11px]">
            Clear filter
          </Button>
        </div>
      ) : (
        <div className="overflow-x-auto rounded-[3px] border border-line bg-surface">
          <table className="w-full border-collapse text-left text-[12px]">
            <thead>
              <tr className="border-b border-line bg-raised">
                <th
                  scope="col"
                  className="sticky left-0 z-10 min-w-[110px] border-r border-line bg-raised px-2.5 py-2 text-[11px] font-medium text-muted sm:min-w-[160px]"
                >
                  <span className="block leading-tight">When loading ↓</span>
                  <span className="block text-[10px] font-normal text-faint">…while running →</span>
                </th>
                {visibleTargets.map((running) => (
                  <th
                    key={targetKey(running)}
                    scope="col"
                    title={targetTooltip(running)}
                    className="min-w-[78px] border-r border-line px-2 py-2 text-center text-[11px] font-medium text-fg last:border-r-0"
                  >
                    <div className="mx-auto max-w-[104px] truncate">{running.label}</div>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {visibleTargets.map((loading) => {
                const lKey = targetKey(loading);
                const prio = targetPriority(policy, loading);
                return (
                  <tr key={lKey} className="border-b border-line last:border-b-0">
                    <th
                      scope="row"
                      title={targetTooltip(loading)}
                      className="sticky left-0 z-10 border-r border-line bg-surface px-2.5 py-1.5 font-medium text-fg"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="max-w-[96px] truncate sm:max-w-[140px]">{loading.label}</span>
                        {prio !== 0 ? (
                          <span
                            title={`Priority ${prio > 0 ? `+${prio}` : prio}`}
                            className="shrink-0 rounded-[2px] border border-line bg-raised px-1 font-mono text-[10px] font-medium text-muted"
                          >
                            {prio > 0 ? `+${prio}` : prio}
                          </span>
                        ) : null}
                      </div>
                    </th>
                    {visibleTargets.map((running) => {
                      const rKey = targetKey(running);
                      const res = analyzeCoexistence(policy, loading, running);
                      if (res.relation === "self") {
                        return (
                          <td
                            key={rKey}
                            className="border-r border-line bg-bg/50 px-1.5 py-1.5 text-center text-faint select-none last:border-r-0"
                          >
                            —
                          </td>
                        );
                      }

                      const meta = RELATION_META[res.relation];
                      const isSelected =
                        selectedPair !== null &&
                        targetKey(selectedPair.loading) === lKey &&
                        targetKey(selectedPair.running) === rKey;

                      return (
                        <td
                          key={rKey}
                          className="border-r border-line p-1 text-center last:border-r-0"
                        >
                          <button
                            type="button"
                            aria-pressed={isSelected}
                            aria-label={`Loading ${loading.label} while ${running.label} is running: ${meta.label}`}
                            onClick={() =>
                              setSelected(isSelected ? null : { loadingKey: lKey, runningKey: rKey })
                            }
                            className={cn(
                              "inline-flex h-6 w-full min-w-[54px] items-center justify-center rounded-[2px] border border-transparent px-1.5 text-[11px] font-medium transition-colors",
                              meta.cellClass,
                              isSelected && "border-accent ring-1 ring-accent",
                            )}
                          >
                            {meta.cellLabel}
                          </button>
                        </td>
                      );
                    })}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {/* Inspector strip */}
      {selectedPair ? (
        <div className="space-y-2.5 rounded-[3px] border border-line bg-raised p-3 text-[12px]">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5 font-medium text-fg">
              <span>
                Loading <span className="font-mono text-fg">{selectedPair.loading.label}</span> while{" "}
                <span className="font-mono text-fg">{selectedPair.running.label}</span> is running
              </span>
              <ArrowRight className="size-3.5 text-faint" aria-hidden />
              <Badge tone={RELATION_META[selectedPair.result.relation as Exclude<CoexistenceRelation, "self">].tone}>
                {RELATION_META[selectedPair.result.relation as Exclude<CoexistenceRelation, "self">].label}
                {selectedPair.result.via ? ` (${selectedPair.result.via})` : ""}
              </Badge>
            </div>
            <button
              type="button"
              aria-label="Close inspector"
              onClick={() => setSelected(null)}
              className="rounded-[2px] p-0.5 text-muted hover:bg-surface hover:text-fg"
            >
              <X className="size-3.5" />
            </button>
          </div>

          <ul className="list-disc space-y-0.5 pl-4 text-muted">
            {selectedPair.result.reasons.map((reason, idx) => (
              <li key={idx}>{reason}</li>
            ))}
            {selectedPair.result.via ? (
              <li>
                Eviction method: <span className="font-mono text-fg">{selectedPair.result.via}</span>
              </li>
            ) : null}
          </ul>

          {canEdit ? (
            <div className="flex flex-wrap items-center gap-2 border-t border-line pt-2.5">
              {selectedPair.result.relation === "coexist" ? (
                <>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => handleSwapPair(selectedPair.loading, selectedPair.running)}
                    className="h-auto min-h-7 px-2.5 py-1 text-left text-[12px] whitespace-normal"
                  >
                    <RefreshCw className="size-3.5 shrink-0" />
                    Swap pair
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => handleAddEvictRule(selectedPair.loading, selectedPair.running)}
                    className="h-auto min-h-7 px-2.5 py-1 text-left text-[12px] whitespace-normal"
                  >
                    <Zap className="size-3.5 shrink-0" />
                    Evict {selectedPair.running.label} when {selectedPair.loading.label} loads
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => handlePinRunning(selectedPair.running)}
                    className="h-auto min-h-7 px-2.5 py-1 text-left text-[12px] whitespace-normal"
                  >
                    <Pin className="size-3.5 shrink-0" />
                    Pin {selectedPair.running.label}
                  </Button>
                </>
              ) : null}

              {selectedPair.result.relation === "swap" || selectedPair.result.relation === "evict" ? (
                <>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => handlePinRunning(selectedPair.running)}
                    className="h-auto min-h-7 px-2.5 py-1 text-left text-[12px] whitespace-normal"
                  >
                    <Pin className="size-3.5 shrink-0" />
                    Pin {selectedPair.running.label}
                  </Button>
                  {hasExactEvict ? (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => handleRemoveExactEvictRule(selectedPair.loading, selectedPair.running)}
                      className="h-auto min-h-7 px-2.5 py-1 text-left text-[12px] whitespace-normal"
                    >
                      <Trash2 className="size-3.5 shrink-0" />
                      Remove evict rule
                    </Button>
                  ) : null}
                </>
              ) : null}

              {selectedPair.result.relation === "pinned" ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={!hasExactPersistent}
                  title={
                    hasExactPersistent
                      ? undefined
                      : "Pinned by a wildcard pattern in a persistent group; edit the group directly."
                  }
                  onClick={() => handleUnpinRunning(selectedPair.running)}
                  className="h-auto min-h-7 px-2.5 py-1 text-left text-[12px] whitespace-normal"
                >
                  <PinOff className="size-3.5 shrink-0" />
                  Unpin {selectedPair.running.label}
                </Button>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
