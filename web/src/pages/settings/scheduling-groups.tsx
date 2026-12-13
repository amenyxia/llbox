import { useMemo, useState, type Dispatch, type DragEvent, type SetStateAction } from "react";
import { Check, GripVertical, Pencil, Plus, Sparkles, Trash2, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  GROUP_MODES,
  isValidGroupName,
  matchedTargets,
  matchesPattern,
  uniqueGroupName,
  type GroupMode,
  type PolicyGroup,
  type TargetOption,
  type VisualPolicy,
} from "./scheduling-policy";

export type SchedulingGroupsBoardProps = {
  policy: VisualPolicy;
  targetOptions: TargetOption[];
  canEdit: boolean;
  suggestionsId: string;
  draftGroups: PolicyGroup[];
  onDraftGroupsChange: Dispatch<SetStateAction<PolicyGroup[]>>;
  onCommit: (updater: (prev: VisualPolicy) => VisualPolicy) => void;
};

type DragPayload = {
  member: string;
  fromGroup?: string;
};

const NEW_GROUP_DROP_ID = "__new_group__";

const GROUP_MODE_META: Record<GroupMode, { label: string; meaning: string }> = {
  swap: { label: "Swap", meaning: "One at a time" },
  exclusive: { label: "Exclusive", meaning: "Runs alone" },
  persistent: { label: "Persistent", meaning: "Never evicted" },
  shared: { label: "Shared", meaning: "Coexist freely" },
};

function isGlobPattern(pattern: string): boolean {
  return /[*?[\]]/.test(pattern);
}

type GroupCardProps = {
  group: PolicyGroup;
  isDraft: boolean;
  existingNames: Set<string>;
  targetOptions: TargetOption[];
  canEdit: boolean;
  dragActive: boolean;
  dragOver: boolean;
  suggestionsId: string;
  onDragOverCard: (e: DragEvent<HTMLDivElement>) => void;
  onDragLeaveCard: (e: DragEvent<HTMLDivElement>) => void;
  onDropCard: (e: DragEvent<HTMLDivElement>) => void;
  onDragMemberStart: (e: DragEvent<HTMLSpanElement>, member: string) => void;
  onDragMemberEnd: () => void;
  onRename: (newName: string) => void;
  onChangeMode: (mode: GroupMode) => void;
  onDelete: () => void;
  onAddMember: (member: string) => void;
  onRemoveMember: (member: string) => void;
};

function GroupCard({
  group,
  isDraft,
  existingNames,
  targetOptions,
  canEdit,
  dragActive,
  dragOver,
  suggestionsId,
  onDragOverCard,
  onDragLeaveCard,
  onDropCard,
  onDragMemberStart,
  onDragMemberEnd,
  onRename,
  onChangeMode,
  onDelete,
  onAddMember,
  onRemoveMember,
}: GroupCardProps) {
  const [editingName, setEditingName] = useState(false);
  const [nameDraft, setNameDraft] = useState(group.name);
  const [nameError, setNameError] = useState("");
  const [memberDraft, setMemberDraft] = useState("");

  const startRename = () => {
    if (!canEdit) return;
    setNameDraft(group.name);
    setNameError("");
    setEditingName(true);
  };

  const cancelRename = () => {
    setEditingName(false);
    setNameDraft(group.name);
    setNameError("");
  };

  const commitRename = () => {
    const trimmed = nameDraft.trim();
    if (!trimmed) {
      setNameError("Group name cannot be empty.");
      return;
    }
    if (trimmed === group.name) {
      cancelRename();
      return;
    }
    if (!isValidGroupName(trimmed)) {
      setNameError("Use letters, numbers, '.', '_' or '-', starting with a letter or number.");
      return;
    }
    if (existingNames.has(trimmed)) {
      setNameError(`Group '${trimmed}' already exists.`);
      return;
    }
    onRename(trimmed);
    setEditingName(false);
    setNameError("");
  };

  const submitMember = () => {
    const trimmed = memberDraft.trim();
    if (!trimmed) return;
    onAddMember(trimmed);
    setMemberDraft("");
  };

  return (
    <div
      onDragOver={onDragOverCard}
      onDragLeave={onDragLeaveCard}
      onDrop={onDropCard}
      data-group={group.name}
      className={cn(
        "flex flex-col justify-between gap-2.5 rounded-[3px] border bg-bg p-3 transition-colors",
        dragOver ? "border-accent bg-accent-soft/20" : dragActive ? "border-line-strong" : "border-line",
      )}
    >
      <div className="space-y-2.5">
        {/* Card header: group name + delete */}
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0 flex-1 space-y-1">
            {editingName ? (
              <div className="space-y-1">
                <div className="flex items-center gap-1">
                  <Input
                    aria-label={`Rename group ${group.name}`}
                    value={nameDraft}
                    onChange={(e) => {
                      setNameDraft(e.target.value);
                      if (nameError) setNameError("");
                    }}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        commitRename();
                      } else if (e.key === "Escape") {
                        e.preventDefault();
                        cancelRename();
                      }
                    }}
                    autoFocus
                    className="h-7 min-w-0 flex-1 px-2 font-mono text-[12px]"
                  />
                  <button
                    type="button"
                    aria-label="Save group name"
                    onClick={commitRename}
                    className="rounded-[2px] border border-line bg-surface p-1 text-fg hover:border-line-strong hover:bg-raised"
                  >
                    <Check className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    aria-label="Cancel rename"
                    onClick={cancelRename}
                    className="rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
                  >
                    <X className="size-3.5" />
                  </button>
                </div>
                {nameError ? <p className="text-[11px] text-bad">{nameError}</p> : null}
              </div>
            ) : (
              <div className="flex items-center gap-1.5">
                {canEdit ? (
                  <button
                    type="button"
                    onClick={startRename}
                    title="Click to rename group"
                    className="group inline-flex min-w-0 items-center gap-1.5 rounded-[2px] px-1 py-0.5 -ml-1 text-left hover:bg-raised"
                  >
                    <span className="truncate font-mono text-[13px] font-semibold text-fg">{group.name}</span>
                    <Pencil className="size-3 shrink-0 text-faint group-hover:text-muted" aria-hidden />
                  </button>
                ) : (
                  <span className="truncate font-mono text-[13px] font-semibold text-fg">{group.name}</span>
                )}
                {group.members.length > 0 ? <Badge tone="neutral">{group.members.length}</Badge> : null}
              </div>
            )}
          </div>

          {canEdit ? (
            <button
              type="button"
              aria-label={`Delete group ${group.name}`}
              onClick={onDelete}
              className="rounded-[2px] p-1 text-muted hover:bg-raised hover:text-bad"
            >
              <Trash2 className="size-3.5" />
            </button>
          ) : null}
        </div>

        {/* Mode selector + 1-line meaning */}
        <div className="space-y-1">
          <div className="flex flex-wrap gap-1" role="group" aria-label={`Mode for ${group.name}`}>
            {GROUP_MODES.map((m) => {
              const active = group.mode === m;
              return (
                <button
                  key={m}
                  type="button"
                  disabled={!canEdit}
                  aria-pressed={active}
                  onClick={() => onChangeMode(m)}
                  className={cn(
                    "rounded-[2px] border px-2 py-0.5 text-[11px] font-medium transition-colors disabled:opacity-60",
                    active
                      ? "border-accent bg-accent-soft text-accent"
                      : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
                  )}
                >
                  {GROUP_MODE_META[m].label}
                </button>
              );
            })}
          </div>
          <div className="text-[11px] text-muted">{GROUP_MODE_META[group.mode].meaning}</div>
        </div>

        {/* Member chips / empty drop zone */}
        {group.members.length === 0 ? (
          <div
            className={cn(
              "rounded-[2px] border border-dashed px-2.5 py-2 text-xs text-faint",
              dragOver ? "border-accent text-accent" : "border-line",
            )}
          >
            {dragOver
              ? `Drop to assign to ${group.name}`
              : isDraft
                ? "Empty draft group — drop a model/service or add a pattern below to save it"
                : "Drop a model/service here or add a pattern below"}
          </div>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {group.members.map((m) => {
              const isGlob = isGlobPattern(m);
              const matched = isGlob ? matchedTargets(m, targetOptions) : [];
              const matchTitle = isGlob
                ? matched.length > 0
                  ? `Matches ${matched.length}: ${matched.map((t) => t.label).join(", ")}`
                  : "Matches 0 installed models or services"
                : undefined;

              return (
                <span
                  key={`${group.name}:${m}`}
                  draggable={canEdit}
                  onDragStart={(e) => onDragMemberStart(e, m)}
                  onDragEnd={onDragMemberEnd}
                  title={matchTitle}
                  className={cn(
                    "inline-flex max-w-full items-center gap-1 rounded-[2px] border border-line bg-surface px-2 py-0.5 font-mono text-[12px] text-fg",
                    canEdit && "cursor-grab select-none active:cursor-grabbing",
                  )}
                >
                  {canEdit ? <GripVertical className="size-3 shrink-0 text-faint" aria-hidden /> : null}
                  <span className="min-w-0 truncate">{m}</span>
                  {isGlob ? (
                    <span
                      className={cn(
                        "rounded-[2px] px-1 text-[10px] font-medium",
                        matched.length === 0 ? "bg-warn-soft text-warn" : "bg-raised text-muted",
                      )}
                    >
                      {matched.length}
                    </span>
                  ) : null}
                  {canEdit ? (
                    <button
                      type="button"
                      aria-label={`Remove ${m} from ${group.name}`}
                      onClick={() => onRemoveMember(m)}
                      className="ml-0.5 rounded-[2px] p-0.5 text-muted hover:bg-raised hover:text-fg"
                    >
                      <X className="size-3" />
                    </button>
                  ) : null}
                </span>
              );
            })}
          </div>
        )}
      </div>

      {canEdit ? (
        <div className="flex items-center gap-1.5 pt-0.5">
          <Input
            aria-label={`Add member or pattern to ${group.name}`}
            list={suggestionsId}
            value={memberDraft}
            onChange={(e) => setMemberDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                submitMember();
              }
            }}
            placeholder="Add member or pattern (e.g. qwen*)"
            className="h-7 flex-1 px-2 font-mono text-[12px]"
          />
          <Button variant="outline" size="sm" disabled={!memberDraft.trim()} onClick={submitMember}>
            Add
          </Button>
        </div>
      ) : null}
    </div>
  );
}

export function SchedulingGroupsBoard({
  policy,
  targetOptions,
  canEdit,
  suggestionsId,
  draftGroups,
  onDraftGroupsChange: setDraftGroups,
  onCommit,
}: SchedulingGroupsBoardProps) {
  const [dragPayload, setDragPayload] = useState<DragPayload | null>(null);
  const [dragOverGroup, setDragOverGroup] = useState<string | null>(null);
  const [pickerTargetId, setPickerTargetId] = useState<string | null>(null);

  const [newGroupOpen, setNewGroupOpen] = useState(false);
  const [newGroupName, setNewGroupName] = useState("");
  const [newGroupMode, setNewGroupMode] = useState<GroupMode>("swap");
  const [newGroupMember, setNewGroupMember] = useState("");
  const [newGroupError, setNewGroupError] = useState("");

  // Keep draft groups that are not yet present in policy.groups (since serializePolicyYaml drops empty groups).
  const visibleDraftGroups = useMemo(() => {
    const committedNames = new Set(policy.groups.map((g) => g.name));
    return draftGroups.filter((d) => !committedNames.has(d.name));
  }, [draftGroups, policy.groups]);

  const allGroups = useMemo(
    () => [...policy.groups, ...visibleDraftGroups],
    [policy.groups, visibleDraftGroups],
  );

  const existingGroupNames = useMemo(() => new Set(allGroups.map((g) => g.name)), [allGroups]);

  const unassignedTargets = useMemo(() => {
    const patterns = policy.groups.flatMap((g) => g.members);
    if (patterns.length === 0) return targetOptions;
    return targetOptions.filter((t) => !patterns.some((pat) => matchesPattern(pat, t.names)));
  }, [targetOptions, policy.groups]);

  const activePickerTarget = useMemo(
    () => unassignedTargets.find((t) => t.id === pickerTargetId) ?? null,
    [unassignedTargets, pickerTargetId],
  );

  const runnerInstallGlobs = useMemo(() => {
    const globs: string[] = [];
    const seen = new Set<string>();
    for (const t of targetOptions) {
      if (t.kind !== "runner") continue;
      const installId = t.names[1];
      if (installId && installId !== t.id && !seen.has(installId)) {
        seen.add(installId);
        globs.push(`${installId}/*`);
      }
    }
    return globs;
  }, [targetOptions]);

  const showQuickStart =
    policy.groups.length === 0 &&
    policy.rules.length === 0 &&
    policy.reserve.length === 0 &&
    policy.priority.length === 0 &&
    canEdit;

  const openNewGroupForm = () => {
    setNewGroupName(uniqueGroupName(allGroups, "group"));
    setNewGroupMode("swap");
    setNewGroupMember("");
    setNewGroupError("");
    setNewGroupOpen(true);
  };

  const submitNewGroup = () => {
    const name = newGroupName.trim();
    if (!name) {
      setNewGroupError("Group name cannot be empty.");
      return;
    }
    if (!isValidGroupName(name)) {
      setNewGroupError("Use letters, numbers, '.', '_' or '-', starting with a letter or number.");
      return;
    }
    if (existingGroupNames.has(name)) {
      setNewGroupError(`Group '${name}' already exists.`);
      return;
    }
    const firstMember = newGroupMember.trim();
    if (firstMember) {
      onCommit((prev) => ({
        ...prev,
        groups: [...prev.groups, { name, mode: newGroupMode, members: [firstMember] }],
      }));
    } else {
      setDraftGroups((prev) => [...prev.filter((g) => g.name !== name), { name, mode: newGroupMode, members: [] }]);
    }
    setNewGroupOpen(false);
    setNewGroupError("");
  };

  const assignMemberToGroup = (targetGroupName: string, member: string, fromGroup?: string) => {
    const trimmed = member.trim();
    if (!trimmed) return;
    if (fromGroup === targetGroupName) return;

    const draftTarget = visibleDraftGroups.find((d) => d.name === targetGroupName);

    onCommit((prev) => {
      let groups = prev.groups.map((g) => ({ ...g, members: [...g.members] }));
      if (fromGroup) {
        groups = groups
          .map((g) => (g.name === fromGroup ? { ...g, members: g.members.filter((m) => m !== trimmed) } : g))
          .filter((g) => g.members.length > 0);
      }

      const idx = groups.findIndex((g) => g.name === targetGroupName);
      if (idx >= 0) {
        if (!groups[idx].members.includes(trimmed)) {
          groups[idx].members.push(trimmed);
        }
      } else if (draftTarget) {
        groups.push({ name: draftTarget.name, mode: draftTarget.mode, members: [trimmed] });
      }
      return { ...prev, groups };
    });

    if (draftTarget) {
      setDraftGroups((prev) => prev.filter((d) => d.name !== targetGroupName));
    }
  };

  const assignMemberToNewSwapGroup = (member: string, fromGroup?: string) => {
    const trimmed = member.trim();
    if (!trimmed) return;
    const newName = uniqueGroupName(allGroups, "group");
    onCommit((prev) => {
      let groups = prev.groups.map((g) => ({ ...g, members: [...g.members] }));
      if (fromGroup) {
        groups = groups
          .map((g) => (g.name === fromGroup ? { ...g, members: g.members.filter((m) => m !== trimmed) } : g))
          .filter((g) => g.members.length > 0);
      }
      groups.push({ name: newName, mode: "swap", members: [trimmed] });
      return { ...prev, groups };
    });
  };

  const removeMemberFromGroup = (group: PolicyGroup, member: string) => {
    const isInPolicy = policy.groups.some((g) => g.name === group.name);
    if (!isInPolicy) {
      setDraftGroups((prev) =>
        prev.map((d) => (d.name === group.name ? { ...d, members: d.members.filter((m) => m !== member) } : d)),
      );
      return;
    }

    const remaining = group.members.filter((m) => m !== member);
    if (remaining.length === 0) {
      // Preserve as an empty draft card so the card does not vanish when clearing its last pattern.
      setDraftGroups((prev) => [...prev.filter((d) => d.name !== group.name), { ...group, members: [] }]);
    }

    onCommit((prev) => ({
      ...prev,
      groups: prev.groups
        .map((g) => (g.name === group.name ? { ...g, members: g.members.filter((m) => m !== member) } : g))
        .filter((g) => g.members.length > 0),
    }));
  };

  const renameGroup = (oldName: string, newName: string) => {
    const isInPolicy = policy.groups.some((g) => g.name === oldName);
    if (!isInPolicy) {
      setDraftGroups((prev) => prev.map((d) => (d.name === oldName ? { ...d, name: newName } : d)));
      return;
    }

    onCommit((prev) => ({
      ...prev,
      groups: prev.groups.map((g) => (g.name === oldName ? { ...g, name: newName } : g)),
      rules: prev.rules.map((r) => {
        if (r.type === "evict") {
          const nextWhen =
            r.when.kind === "group" && r.when.group === oldName
              ? { kind: "group" as const, group: newName }
              : r.when;
          const nextTarget = r.target.group === oldName ? { ...r.target, group: newName } : r.target;
          return { ...r, when: nextWhen, target: nextTarget };
        }
        if (r.type === "idle" && r.target.group === oldName) {
          return { ...r, target: { ...r.target, group: newName } };
        }
        return r;
      }),
    }));
  };

  const changeGroupMode = (groupName: string, nextMode: GroupMode) => {
    const isInPolicy = policy.groups.some((g) => g.name === groupName);
    if (!isInPolicy) {
      setDraftGroups((prev) => prev.map((d) => (d.name === groupName ? { ...d, mode: nextMode } : d)));
      return;
    }
    onCommit((prev) => ({
      ...prev,
      groups: prev.groups.map((g) => (g.name === groupName ? { ...g, mode: nextMode } : g)),
    }));
  };

  const deleteGroup = (groupName: string) => {
    setDraftGroups((prev) => prev.filter((d) => d.name !== groupName));
    if (policy.groups.some((g) => g.name === groupName)) {
      onCommit((prev) => ({
        ...prev,
        groups: prev.groups.filter((g) => g.name !== groupName),
      }));
    }
  };

  return (
    <div className="space-y-4">
      {/* 1. Quick-start templates */}
      {showQuickStart ? (
        <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3">
          <div className="flex items-center gap-1.5 text-[12px] font-medium text-fg">
            <Sparkles className="size-3.5 text-accent" aria-hidden />
            <span>Quick-start templates</span>
          </div>
          <div className="flex flex-wrap gap-1.5">
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                onCommit((prev) => ({
                  ...prev,
                  groups: [
                    {
                      name: "chat-models",
                      mode: "swap",
                      members: runnerInstallGlobs.length > 0 ? runnerInstallGlobs : ["*"],
                    },
                  ],
                }))
              }
            >
              Swap all LLMs
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                onCommit((prev) => ({
                  ...prev,
                  groups: [
                    { name: "always-on", mode: "persistent", members: ["*embed*"] },
                    { name: "chat-models", mode: "swap", members: ["*"] },
                  ],
                }))
              }
            >
              Pin embeddings + swap chat
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                onCommit((prev) => ({
                  ...prev,
                  rules: [
                    ...prev.rules,
                    { type: "evict", when: { kind: "kind", value: "runner" }, target: { kind: "service" } },
                  ],
                }))
              }
            >
              Evict services when LLM loads
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                onCommit((prev) => ({
                  ...prev,
                  rules: [...prev.rules, { type: "idle", target: {}, after: "30m" }],
                }))
              }
            >
              30m idle unload
            </Button>
          </div>
        </div>
      ) : null}

      {/* 2. Unassigned models & services strip */}
      <div className="space-y-2 rounded-[3px] border border-line bg-bg p-3">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <span className="text-[13px] font-semibold tracking-[-0.01em]">
            Unassigned models &amp; services
          </span>
          <span className="text-xs text-muted">
            {canEdit ? "Drag any chip into a group below or click to assign" : "Unassigned installed targets"}
          </span>
        </div>

        {unassignedTargets.length > 0 ? (
          <div className="flex flex-wrap gap-1.5">
            {unassignedTargets.map((item) => {
              const pickerOpen = pickerTargetId === item.id;
              return (
                <span
                  key={`${item.kind}:${item.id}`}
                  draggable={canEdit}
                  title={item.id}
                  onDragStart={(e) => {
                    e.dataTransfer.setData("text/plain", item.id);
                    e.dataTransfer.effectAllowed = "move";
                    setDragPayload({ member: item.id });
                    setPickerTargetId(null);
                  }}
                  onDragEnd={() => {
                    setDragPayload(null);
                    setDragOverGroup(null);
                  }}
                  className={cn(
                    "inline-flex max-w-full items-center gap-1.5 rounded-[2px] border bg-surface px-2 py-1 text-[12px]",
                    pickerOpen ? "border-accent" : "border-line",
                    canEdit && "cursor-grab select-none hover:border-line-strong active:cursor-grabbing",
                  )}
                >
                  {canEdit ? <GripVertical className="size-3 shrink-0 text-faint" aria-hidden /> : null}
                  {canEdit ? (
                    <button
                      type="button"
                      onClick={() => setPickerTargetId((curr) => (curr === item.id ? null : item.id))}
                      className="inline-flex min-w-0 items-center gap-1.5 text-left font-medium text-fg hover:text-accent"
                    >
                      <span className="min-w-0 truncate">{item.label}</span>
                      {item.kind === "service" ? (
                        <span className="shrink-0 rounded-[2px] bg-raised px-1 text-[10px] font-normal text-muted">
                          service
                        </span>
                      ) : null}
                      <Plus className="size-3 shrink-0 text-muted" aria-hidden />
                    </button>
                  ) : (
                    <>
                      <span className="min-w-0 truncate font-medium text-fg">{item.label}</span>
                      {item.kind === "service" ? (
                        <span className="shrink-0 rounded-[2px] bg-raised px-1 text-[10px] text-muted">service</span>
                      ) : null}
                    </>
                  )}
                </span>
              );
            })}
          </div>
        ) : (
          <p className="text-xs text-muted">
            {targetOptions.length === 0
              ? "No models or services installed yet — add a pattern like qwen* directly in any group."
              : "All installed models and services belong to a group. You can still add glob patterns like qwen* in any group."}
          </p>
        )}

        {canEdit && activePickerTarget ? (
          <div className="flex flex-wrap items-center gap-1.5 rounded-[2px] border border-line bg-surface px-2.5 py-2 text-xs">
            <span className="text-muted">
              Assign <span className="font-mono font-medium text-fg">{activePickerTarget.label}</span> to:
            </span>
            {allGroups.map((g) => (
              <Button
                key={g.name}
                variant="outline"
                size="sm"
                onClick={() => {
                  assignMemberToGroup(g.name, activePickerTarget.id);
                  setPickerTargetId(null);
                }}
              >
                <span className="font-mono text-[12px]">{g.name}</span>
                <span className="text-[11px] text-muted">({GROUP_MODE_META[g.mode].label.toLowerCase()})</span>
              </Button>
            ))}
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                assignMemberToNewSwapGroup(activePickerTarget.id);
                setPickerTargetId(null);
              }}
            >
              <Plus className="size-3.5" />
              New swap group
            </Button>
            <button
              type="button"
              aria-label="Close group picker"
              onClick={() => setPickerTargetId(null)}
              className="ml-auto rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
            >
              <X className="size-3.5" />
            </button>
          </div>
        ) : null}
      </div>

      {/* 3. Named Group Cards */}
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <h4 className="text-[13px] font-semibold tracking-[-0.01em]">Groups</h4>
            <Badge tone="neutral">{allGroups.length}</Badge>
          </div>
          {canEdit && !newGroupOpen ? (
            <Button variant="outline" size="sm" onClick={openNewGroupForm}>
              <Plus className="size-3.5" />
              New group
            </Button>
          ) : null}
        </div>

        {canEdit && newGroupOpen ? (
          <div className="space-y-2.5 rounded-[3px] border border-line-strong bg-bg p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[12px] font-semibold text-fg">Create group</span>
              <button
                type="button"
                aria-label="Cancel new group"
                onClick={() => setNewGroupOpen(false)}
                className="rounded-[2px] p-1 text-muted hover:bg-raised hover:text-fg"
              >
                <X className="size-3.5" />
              </button>
            </div>
            <div className="grid gap-2 sm:grid-cols-[minmax(160px,1fr)_auto_minmax(180px,1fr)] sm:items-center">
              <Input
                aria-label="New group name"
                value={newGroupName}
                onChange={(e) => {
                  setNewGroupName(e.target.value);
                  if (newGroupError) setNewGroupError("");
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    submitNewGroup();
                  } else if (e.key === "Escape") {
                    e.preventDefault();
                    setNewGroupOpen(false);
                  }
                }}
                placeholder="e.g. chat-models"
                autoFocus
                className="h-7 px-2 font-mono text-[12px]"
              />
              <div className="flex flex-wrap gap-1" role="group" aria-label="New group mode">
                {GROUP_MODES.map((m) => {
                  const active = newGroupMode === m;
                  return (
                    <button
                      key={m}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setNewGroupMode(m)}
                      className={cn(
                        "rounded-[2px] border px-2 py-0.5 text-[11px] font-medium transition-colors",
                        active
                          ? "border-accent bg-accent-soft text-accent"
                          : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
                      )}
                    >
                      {GROUP_MODE_META[m].label}
                    </button>
                  );
                })}
              </div>
              <Input
                aria-label="Initial member or pattern"
                list={suggestionsId}
                value={newGroupMember}
                onChange={(e) => setNewGroupMember(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    submitNewGroup();
                  }
                }}
                placeholder="Initial member/pattern (optional)"
                className="h-7 px-2 font-mono text-[12px]"
              />
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] text-muted">
                {GROUP_MODE_META[newGroupMode].label}: {GROUP_MODE_META[newGroupMode].meaning}
              </span>
              <div className="flex items-center gap-1.5">
                <Button variant="ghost" size="sm" onClick={() => setNewGroupOpen(false)}>
                  Cancel
                </Button>
                <Button variant="primary" size="sm" onClick={submitNewGroup}>
                  Create group
                </Button>
              </div>
            </div>
            {newGroupError ? <p className="text-[11px] text-bad">{newGroupError}</p> : null}
          </div>
        ) : null}

        {allGroups.length === 0 && dragPayload === null ? (
          <p className="rounded-[3px] border border-line bg-bg px-3 py-2.5 text-xs text-muted">
            {canEdit
              ? "No groups yet. Pick a quick-start template above or click New group."
              : "No scheduling groups configured."}
          </p>
        ) : (
          <div className="grid gap-3 md:grid-cols-2">
            {allGroups.map((group) => {
              const isDraft = !policy.groups.some((g) => g.name === group.name);
              return (
                <GroupCard
                  key={group.name}
                  group={group}
                  isDraft={isDraft}
                  existingNames={existingGroupNames}
                  targetOptions={targetOptions}
                  canEdit={canEdit}
                  dragActive={dragPayload !== null}
                  dragOver={dragOverGroup === group.name}
                  suggestionsId={suggestionsId}
                  onDragOverCard={(e) => {
                    if (!canEdit) return;
                    e.preventDefault();
                    e.dataTransfer.dropEffect = "move";
                    if (dragOverGroup !== group.name) setDragOverGroup(group.name);
                  }}
                  onDragLeaveCard={(e) => {
                    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                      setDragOverGroup((curr) => (curr === group.name ? null : curr));
                    }
                  }}
                  onDropCard={(e) => {
                    if (!canEdit) return;
                    e.preventDefault();
                    const dropped = dragPayload?.member ?? e.dataTransfer.getData("text/plain");
                    const fromGroup = dragPayload?.fromGroup;
                    setDragOverGroup(null);
                    setDragPayload(null);
                    if (dropped) {
                      assignMemberToGroup(group.name, dropped, fromGroup);
                    }
                  }}
                  onDragMemberStart={(e, member) => {
                    e.dataTransfer.setData("text/plain", member);
                    e.dataTransfer.effectAllowed = "move";
                    setDragPayload({ member, fromGroup: group.name });
                  }}
                  onDragMemberEnd={() => {
                    setDragPayload(null);
                    setDragOverGroup(null);
                  }}
                  onRename={(nextName) => renameGroup(group.name, nextName)}
                  onChangeMode={(nextMode) => changeGroupMode(group.name, nextMode)}
                  onDelete={() => deleteGroup(group.name)}
                  onAddMember={(pat) => assignMemberToGroup(group.name, pat)}
                  onRemoveMember={(pat) => removeMemberFromGroup(group, pat)}
                />
              );
            })}

            {canEdit && dragPayload !== null ? (
              <div
                onDragOver={(e) => {
                  e.preventDefault();
                  e.dataTransfer.dropEffect = "move";
                  if (dragOverGroup !== NEW_GROUP_DROP_ID) setDragOverGroup(NEW_GROUP_DROP_ID);
                }}
                onDragLeave={(e) => {
                  if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                    setDragOverGroup((curr) => (curr === NEW_GROUP_DROP_ID ? null : curr));
                  }
                }}
                onDrop={(e) => {
                  e.preventDefault();
                  const dropped = dragPayload.member ?? e.dataTransfer.getData("text/plain");
                  const fromGroup = dragPayload.fromGroup;
                  setDragOverGroup(null);
                  setDragPayload(null);
                  if (dropped) {
                    assignMemberToNewSwapGroup(dropped, fromGroup);
                  }
                }}
                className={cn(
                  "flex min-h-24 items-center justify-center rounded-[3px] border border-dashed p-3 text-xs font-medium transition-colors",
                  dragOverGroup === NEW_GROUP_DROP_ID
                    ? "border-accent bg-accent-soft/20 text-accent"
                    : "border-line-strong bg-bg text-muted",
                )}
              >
                + Drop here to create new group
              </div>
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}
