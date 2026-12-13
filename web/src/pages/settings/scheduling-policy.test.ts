import { describe, expect, it } from "vitest";
import {
  analyzeCoexistence,
  emptyVisualPolicy,
  isValidGroupName,
  matchedTargets,
  matchesPattern,
  parsePolicyYaml,
  serializePolicyYaml,
  targetGroups,
  targetPriority,
  uniqueGroupName,
  type TargetOption,
  type VisualPolicy,
} from "./scheduling-policy";

describe("parsePolicyYaml & serializePolicyYaml", () => {
  it("handles empty, whitespace, comments-only, and {} as empty policy", () => {
    for (const input of ["", "   \n\n", "# nothing here\n", "{}\n"]) {
      const res = parsePolicyYaml(input);
      expect(res.unsupported).toBe(false);
      expect(res.policy).toEqual(emptyVisualPolicy());
      expect(serializePolicyYaml(res.policy)).toBe("");
    }
  });

  it("parses and round-trips all four group modes in block and flow YAML", () => {
    const blockYaml = `groups:
  chat-models:
    mode: swap
    members:
      - qwen*
      - llama*
  heavy:
    mode: exclusive
    members:
      - Qwen-235B
  keep:
    mode: persistent
    members:
      - embed
  side-by-side:
    mode: shared
    members:
      - "*"
`;
    const parsed = parsePolicyYaml(blockYaml);
    expect(parsed.unsupported).toBe(false);
    expect(parsed.policy.groups).toEqual([
      { name: "chat-models", mode: "swap", members: ["qwen*", "llama*"] },
      { name: "heavy", mode: "exclusive", members: ["Qwen-235B"] },
      { name: "keep", mode: "persistent", members: ["embed"] },
      { name: "side-by-side", mode: "shared", members: ["*"] },
    ]);

    const serialized = serializePolicyYaml(parsed.policy);
    expect(serialized).toBe(blockYaml);
    expect(parsePolicyYaml(serialized)).toEqual(parsed);

    const flowYaml = `groups: {chat: {mode: swap, members: [llama/*, qwen*]}}`;
    const parsedFlow = parsePolicyYaml(flowYaml);
    expect(parsedFlow.unsupported).toBe(false);
    expect(parsedFlow.policy.groups).toEqual([
      { name: "chat", mode: "swap", members: ["llama/*", "qwen*"] },
    ]);
  });

  it("omits groups with zero members when serializing", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [
        { name: "swap", mode: "swap", members: [] },
        { name: "persistent", mode: "persistent", members: ["nomic-embed"] },
      ],
    };
    const yaml = serializePolicyYaml(policy);
    expect(yaml).toBe(`groups:
  persistent:
    mode: persistent
    members:
      - nomic-embed
`);
  });

  it("parses and round-trips evict, idle, and max_loaded rules", () => {
    const yaml = `groups:
  chat:
    mode: swap
    members:
      - llama/*
rules:
  - when: \${{ loading.id == 'Qwen-27B' }}
    evict:
      kind: service
      via: free
  - when: \${{ loading.id startsWith 'flux' }}
    evict:
      group: chat
      via: stop
  - when: \${{ loading.kind == 'service' }}
    evict:
      target: llama/*
  - when: \${{ 'chat' in loading.groups }}
    evict:
      target: comfyui
  - evict:
      kind: service
  - idle:
      target: comfyui
      after: 10m
  - idle:
      after: 30m
      via: stop
  - max_loaded: 2
`;
    const parsed = parsePolicyYaml(yaml);
    expect(parsed.unsupported).toBe(false);
    expect(parsed.policy.rules).toEqual([
      {
        type: "evict",
        when: { kind: "target", pattern: "Qwen-27B" },
        target: { kind: "service" },
        via: "free",
      },
      {
        type: "evict",
        when: { kind: "target", pattern: "flux*" },
        target: { group: "chat" },
        via: "stop",
      },
      {
        type: "evict",
        when: { kind: "kind", value: "service" },
        target: { target: "llama/*" },
      },
      {
        type: "evict",
        when: { kind: "group", group: "chat" },
        target: { target: "comfyui" },
      },
      {
        type: "evict",
        when: { kind: "any" },
        target: { kind: "service" },
      },
      {
        type: "idle",
        target: { target: "comfyui" },
        after: "10m",
      },
      {
        type: "idle",
        target: {},
        after: "30m",
        via: "stop",
      },
      {
        type: "max_loaded",
        maxLoaded: 2,
      },
    ]);

    const serialized = serializePolicyYaml(parsed.policy);
    const reparsed = parsePolicyYaml(serialized);
    expect(reparsed.unsupported).toBe(false);
    expect(reparsed.policy).toEqual(parsed.policy);
  });

  it("handles flow-style rules from sched tests", () => {
    const yaml = `
groups: {chat: {mode: shared, members: [llama/*]}}
rules:
  - when: \${{ loading.kind == 'service' }}
    evict: {group: chat, via: stop}
  - idle: {target: comfyui, after: 10m}
  - max_loaded: 3
`;
    const parsed = parsePolicyYaml(yaml);
    expect(parsed.unsupported).toBe(false);
    expect(parsed.policy.groups).toHaveLength(1);
    expect(parsed.policy.rules).toHaveLength(3);

    const roundTrip = parsePolicyYaml(serializePolicyYaml(parsed.policy));
    expect(roundTrip.unsupported).toBe(false);
    expect(roundTrip.policy).toEqual(parsed.policy);
  });

  it("handles wildcard glob patterns with middle or multiple wildcards in evict when", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      rules: [
        {
          type: "evict",
          when: { kind: "target", pattern: "llama/*/instruct" },
          target: { kind: "service" },
        },
        {
          type: "evict",
          when: { kind: "target", pattern: "*vision" },
          target: { target: "embed" },
        },
        {
          type: "evict",
          when: { kind: "target", pattern: "*70b*" },
          target: { kind: "runner" },
        },
      ],
    };
    const yaml = serializePolicyYaml(policy);
    const reparsed = parsePolicyYaml(yaml);
    expect(reparsed.unsupported).toBe(false);
    expect(reparsed.policy).toEqual(policy);
  });

  it("parses and round-trips reserve, priority, claims, and prefer", () => {
    const yaml = `priority:
  my-main-model: 10
  "test-*": -5
claims:
  Qwen-235B:
    gpu0: 24GiB
    ram: 16GiB
prefer:
  comfyui: stop
reserve:
  gpu0: 1GiB
  ram: 4GiB
`;
    const parsed = parsePolicyYaml(yaml);
    expect(parsed.unsupported).toBe(false);
    expect(parsed.policy.priority).toEqual([
      { pattern: "my-main-model", priority: 10 },
      { pattern: "test-*", priority: -5 },
    ]);
    expect(parsed.policy.claims).toEqual([
      {
        pattern: "Qwen-235B",
        resources: [
          { resource: "gpu0", size: "24GiB" },
          { resource: "ram", size: "16GiB" },
        ],
      },
    ]);
    expect(parsed.policy.prefer).toEqual([{ pattern: "comfyui", via: "stop" }]);
    expect(parsed.policy.reserve).toEqual([
      { resource: "gpu0", size: "1GiB" },
      { resource: "ram", size: "4GiB" },
    ]);

    const serialized = serializePolicyYaml(parsed.policy);
    expect(parsePolicyYaml(serialized)).toEqual(parsed);
  });

  it("flags unsupported=true for complex when expressions, anchors, merge keys, and unknown fields", () => {
    const complexWhen = `rules:
  - when: \${{ loading.kind == 'service' && len(loaded) > 1 }}
    evict: { kind: runner }
`;
    expect(parsePolicyYaml(complexWhen).unsupported).toBe(true);

    const maxLoadedWhen = `rules:
  - when: \${{ loading.kind == 'runner' }}
    max_loaded: 2
`;
    expect(parsePolicyYaml(maxLoadedWhen).unsupported).toBe(true);

    const anchors = `groups:
  a: &base
    mode: swap
    members: [qwen*]
  b:
    <<: *base
`;
    expect(parsePolicyYaml(anchors).unsupported).toBe(true);

    const unknownTop = `unknown_section: true\n`;
    expect(parsePolicyYaml(unknownTop).unsupported).toBe(true);

    const docMarker = `---\nreserve:\n  gpu0: 1GiB\n`;
    expect(parsePolicyYaml(docMarker).unsupported).toBe(true);

    const blockScalar = `rules:\n  - when: >-\n      loading.kind == 'service'\n    evict: { kind: runner }\n`;
    expect(parsePolicyYaml(blockScalar).unsupported).toBe(true);
  });

  it("does not misclassify globs or comments as unsupported syntax", () => {
    const yaml = `# User comment
groups:
  chat:
    mode: swap
    members:
      - "*" # catch-all
      - qwen*
      - llama/*
`;
    const res = parsePolicyYaml(yaml);
    expect(res.unsupported).toBe(false);
    expect(res.policy.groups[0].members).toEqual(["*", "qwen*", "llama/*"]);
  });
});

describe("matchesPattern", () => {
  it("matches exact ids and Go path.Match style globs", () => {
    expect(matchesPattern("Qwen-27B", ["Qwen-27B", "llama", "llama/Qwen-27B"])).toBe(true);
    expect(matchesPattern("qwen*", ["qwen2.5-7b", "llama", "llama/qwen2.5-7b"])).toBe(true);
    expect(matchesPattern("llama/*", ["Qwen-27B", "llama", "llama/Qwen-27B"])).toBe(true);
    expect(matchesPattern("llama/*", ["comfyui"])).toBe(false);
    expect(matchesPattern("*", ["comfyui"])).toBe(true);
    expect(matchesPattern("qwen?", ["qwen1"])).toBe(true);
    expect(matchesPattern("qwen?", ["qwen12"])).toBe(false);
  });
});

const qwen: TargetOption = {
  id: "llama/Qwen-27B",
  label: "Qwen-27B",
  kind: "runner",
  names: ["Qwen-27B", "llama", "llama/Qwen-27B"],
};
const llamaSmall: TargetOption = {
  id: "llama/small",
  label: "small",
  kind: "runner",
  names: ["small", "llama", "llama/small"],
};
const qwenBig: TargetOption = {
  id: "llama/Qwen-235B",
  label: "Qwen-235B",
  kind: "runner",
  names: ["Qwen-235B", "llama", "llama/Qwen-235B"],
};
const embed: TargetOption = {
  id: "llama/embed",
  label: "embed",
  kind: "runner",
  names: ["embed", "llama", "llama/embed"],
};
const comfyui: TargetOption = {
  id: "comfyui",
  label: "comfyui",
  kind: "service",
  names: ["comfyui"],
};

const ALL_TARGETS: TargetOption[] = [qwen, llamaSmall, qwenBig, embed, comfyui];

describe("matchedTargets", () => {
  it("filters targets matching exact or glob patterns", () => {
    expect(matchedTargets("Qwen*", ALL_TARGETS).map((t) => t.id)).toEqual([
      "llama/Qwen-27B",
      "llama/Qwen-235B",
    ]);
    expect(matchedTargets("llama/*", ALL_TARGETS).map((t) => t.id)).toEqual([
      "llama/Qwen-27B",
      "llama/small",
      "llama/Qwen-235B",
      "llama/embed",
    ]);
    expect(matchedTargets("comfyui", ALL_TARGETS).map((t) => t.id)).toEqual(["comfyui"]);
    expect(matchedTargets("nonexistent", ALL_TARGETS)).toEqual([]);
  });
});

describe("targetGroups", () => {
  it("returns all policy groups with at least one matching member pattern", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [
        { name: "chat", mode: "swap", members: ["Qwen-27B", "small"] },
        { name: "heavy", mode: "exclusive", members: ["Qwen-235B"] },
        { name: "keep", mode: "persistent", members: ["embed"] },
        { name: "all", mode: "shared", members: ["*"] },
      ],
    };

    expect(targetGroups(policy, qwen).map((g) => g.name)).toEqual(["chat", "all"]);
    expect(targetGroups(policy, qwenBig).map((g) => g.name)).toEqual(["heavy", "all"]);
    expect(targetGroups(policy, embed).map((g) => g.name)).toEqual(["keep", "all"]);
    expect(targetGroups(policy, comfyui).map((g) => g.name)).toEqual(["all"]);
  });
});

describe("targetPriority", () => {
  it("returns highest matching priority or 0 if none match", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      priority: [
        { pattern: "llama/*", priority: 5 },
        { pattern: "Qwen-27B", priority: 20 },
        { pattern: "small", priority: -10 },
        { pattern: "llama/small", priority: -3 },
      ],
    };

    expect(targetPriority(policy, qwen)).toBe(20);
    // Matches llama/* (5), small (-10), llama/small (-3) -> highest is 5
    expect(targetPriority(policy, llamaSmall)).toBe(5);
    expect(targetPriority(policy, comfyui)).toBe(0);
  });

  it("preserves negative highest priority when only negative patterns match", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      priority: [
        { pattern: "comfyui", priority: -5 },
        { pattern: "comfy*", priority: -10 },
      ],
    };

    expect(targetPriority(policy, comfyui)).toBe(-5);
  });
});

describe("analyzeCoexistence", () => {
  it("identifies self when id and kind match, but not when kind differs", () => {
    const policy = emptyVisualPolicy();
    expect(analyzeCoexistence(policy, comfyui, { ...comfyui })).toEqual({
      relation: "self",
      reasons: ["Same target"],
    });

    const runnerSameId: TargetOption = { ...comfyui, kind: "runner" };
    expect(analyzeCoexistence(policy, comfyui, runnerSameId).relation).toBe("coexist");
  });

  it("defaults to coexist when no rules or groups conflict (including shared groups and max_loaded > 1)", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [{ name: "side-by-side", mode: "shared", members: ["*"] }],
      rules: [{ type: "max_loaded", maxLoaded: 2 }],
    };

    const res = analyzeCoexistence(policy, qwen, comfyui);
    expect(res).toEqual({
      relation: "coexist",
      reasons: ["Can run together (subject to available memory)"],
    });
  });

  it("detects swap between members of a swap group", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [{ name: "chat", mode: "swap", members: ["Qwen-27B", "small"] }],
    };

    const res = analyzeCoexistence(policy, qwen, llamaSmall);
    expect(res).toEqual({
      relation: "swap",
      reasons: ["Both belong to swap group 'chat'"],
    });

    // Outsider can coexist with a swap group member
    expect(analyzeCoexistence(policy, qwen, comfyui).relation).toBe("coexist");
  });

  it("detects exclusive group evictions in both directions and coexists within the same exclusive group", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [{ name: "heavy", mode: "exclusive", members: ["Qwen-235B", "Qwen-27B"] }],
    };

    // Loading is in exclusive group, running is not -> evict
    const loadingExcl = analyzeCoexistence(policy, qwenBig, comfyui);
    expect(loadingExcl).toEqual({
      relation: "evict",
      reasons: ["Loading belongs to exclusive group 'heavy'"],
    });

    // Running is in exclusive group, loading is not -> evict
    const runningExcl = analyzeCoexistence(policy, comfyui, qwenBig);
    expect(runningExcl).toEqual({
      relation: "evict",
      reasons: ["Running belongs to exclusive group 'heavy'"],
    });

    // Both belong to the same exclusive group -> coexist
    expect(analyzeCoexistence(policy, qwenBig, qwen).relation).toBe("coexist");
  });

  it("protects persistent members (pinned) even against exclusive, swap, evict rules, and max_loaded: 1", () => {
    const basePolicy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [
        { name: "keep", mode: "persistent", members: ["embed"] },
        { name: "heavy", mode: "exclusive", members: ["Qwen-235B"] },
        { name: "chat", mode: "swap", members: ["llama/*"] },
      ],
      rules: [
        { type: "evict", when: { kind: "any" }, target: { kind: "runner" }, via: "stop" },
        { type: "max_loaded", maxLoaded: 1 },
      ],
    };

    // Threatened by exclusive, swap, evict rule, and max_loaded: 1 -> still pinned, no via
    const threatened = analyzeCoexistence(basePolicy, qwenBig, embed);
    expect(threatened.relation).toBe("pinned");
    expect(threatened.via).toBeUndefined();
    expect(threatened.reasons).toEqual([
      "Loading belongs to exclusive group 'heavy'",
      "Rule evicts runners when anything loads",
      "Policy limits max_loaded to 1",
      "Both belong to swap group 'chat'",
      "Protected by persistent group 'keep'",
    ]);

    // Unthreatened persistent member is also pinned
    const calmPolicy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [{ name: "keep", mode: "persistent", members: ["embed"] }],
    };
    expect(analyzeCoexistence(calmPolicy, comfyui, embed)).toEqual({
      relation: "pinned",
      reasons: ["Protected by persistent group 'keep'"],
    });
  });

  it("evaluates evict rules with target, kind, group, and any conditions and selectors", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [{ name: "chat", mode: "shared", members: ["Qwen-27B", "small"] }],
      rules: [
        {
          type: "evict",
          when: { kind: "target", pattern: "Qwen-235B" },
          target: { group: "chat" },
          via: "stop",
        },
        {
          type: "evict",
          when: { kind: "kind", value: "service" },
          target: { target: "llama/*" },
          via: "free",
        },
        {
          type: "evict",
          when: { kind: "group", group: "chat" },
          target: { kind: "service" },
          via: "free",
        },
        {
          type: "evict",
          when: { kind: "any" },
          target: {},
        },
      ],
    };

    // Rule 1 matches when: target Qwen-235B -> evicts group chat
    const r1 = analyzeCoexistence(policy, qwenBig, qwen);
    expect(r1).toEqual({
      relation: "evict",
      reasons: ["Rule evicts group 'chat' when 'Qwen-235B' loads"],
      via: "stop",
    });

    // Rule 1 matches when: target Qwen-235B, does NOT select comfyui;
    // Go semantics: first matching evict rule applies (rule 4 does NOT run!)
    expect(analyzeCoexistence(policy, qwenBig, comfyui).relation).toBe("coexist");

    // Rule 2 matches when: kind service -> evicts target llama/*
    const r2 = analyzeCoexistence(policy, comfyui, llamaSmall);
    expect(r2).toEqual({
      relation: "evict",
      reasons: ["Rule evicts 'llama/*' when any service loads"],
      via: "free",
    });

    // Rule 3 matches when: group chat -> evicts kind service
    const r3 = analyzeCoexistence(policy, qwen, comfyui);
    expect(r3).toEqual({
      relation: "evict",
      reasons: ["Rule evicts services when group 'chat' loads"],
      via: "free",
    });

    // Rule 4 fallback matches when: any -> evicts empty selector (everything)
    const r4 = analyzeCoexistence(policy, embed, comfyui);
    expect(r4).toEqual({
      relation: "evict",
      reasons: ["Rule evicts everything when anything loads"],
    });
  });

  it("evicts on max_loaded: 1 and collects multiple reasons prioritizing evict > swap", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      groups: [{ name: "chat", mode: "swap", members: ["Qwen-27B", "small"] }],
      rules: [{ type: "max_loaded", maxLoaded: 1 }],
    };

    const res = analyzeCoexistence(policy, qwen, llamaSmall);
    expect(res.relation).toBe("evict");
    expect(res.reasons).toEqual([
      "Policy limits max_loaded to 1",
      "Both belong to swap group 'chat'",
    ]);
  });

  it("respects conditional max_loaded: 1 whenRaw expressions when supported", () => {
    const policy: VisualPolicy = {
      ...emptyVisualPolicy(),
      rules: [
        {
          type: "max_loaded",
          maxLoaded: 1,
          whenRaw: "${{ loading.kind == 'service' }}",
        },
      ],
    };

    expect(analyzeCoexistence(policy, comfyui, qwen)).toEqual({
      relation: "evict",
      reasons: ["Policy limits max_loaded to 1"],
    });
    expect(analyzeCoexistence(policy, llamaSmall, qwen).relation).toBe("coexist");
  });
});

describe("uniqueGroupName", () => {
  it("sanitizes invalid characters and avoids collisions with -2, -3 suffixes", () => {
    const existing = [
      { name: "chat-models", mode: "swap" as const, members: [] },
      { name: "chat-models-2", mode: "swap" as const, members: [] },
    ];

    expect(uniqueGroupName(existing, "My New Group!")).toBe("My-New-Group");
    expect(uniqueGroupName(existing, "chat-models")).toBe("chat-models-3");
    expect(uniqueGroupName(existing, "  chat models  ")).toBe("chat-models-3");
    expect(uniqueGroupName([], "---...---")).toBe("group");

    const longBase = "a".repeat(70);
    const longFirst = uniqueGroupName([], longBase);
    expect(longFirst.length).toBe(64);
    expect(isValidGroupName(longFirst)).toBe(true);

    const longSecond = uniqueGroupName([{ name: longFirst, mode: "shared", members: [] }], longBase);
    expect(longSecond.length).toBe(64);
    expect(longSecond.endsWith("-2")).toBe(true);
    expect(isValidGroupName(longSecond)).toBe(true);
  });
});
