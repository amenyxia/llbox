import { describe, expect, it } from "vitest";
import {
  emptyVisualPolicy,
  matchesPattern,
  parsePolicyYaml,
  serializePolicyYaml,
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
