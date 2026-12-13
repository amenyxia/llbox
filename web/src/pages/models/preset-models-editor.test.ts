import { describe, expect, it } from "vitest";
import {
  countIgnoredRawLines,
  parseIniDocument,
  parseSectionEntries,
  serializeIniDocument,
  serializeSectionEntries,
  validateSectionName,
  type IniDocument,
} from "./preset-models-editor";

describe("parseIniDocument", () => {
  it("parses preamble, global [*], tag layers, and model sections", () => {
    const raw = [
      "# Shared coding preset",
      "; Version 2",
      "",
      "[*]",
      "ctx-size = 8192",
      "flash-attn = true",
      "",
      "[DEFAULT]",
      "threads = 8",
      "",
      "[tag.qwen]",
      "jinja = true",
      "",
      "[tag.vision]",
      "# comment inside section",
      "; another comment",
      "mmproj = /models/mmproj.gguf",
      "",
      "[Qwen-27B]",
      "model = /models/qwen/Qwen3.5-27B-Q4_K_M.gguf",
      "n-gpu-layers = 99",
    ].join("\n");

    const doc = parseIniDocument(raw);
    expect(doc.preamble).toEqual(["# Shared coding preset", "; Version 2"]);
    expect(doc.sections).toEqual([
      {
        name: "*",
        kind: "global",
        entries: [
          { key: "ctx-size", value: "8192" },
          { key: "flash-attn", value: "true" },
        ],
      },
      {
        name: "DEFAULT",
        kind: "global",
        entries: [{ key: "threads", value: "8" }],
      },
      {
        name: "tag.qwen",
        kind: "layer",
        entries: [{ key: "jinja", value: "true" }],
      },
      {
        name: "tag.vision",
        kind: "layer",
        entries: [{ key: "mmproj", value: "/models/mmproj.gguf" }],
      },
      {
        name: "Qwen-27B",
        kind: "model",
        entries: [
          { key: "model", value: "/models/qwen/Qwen3.5-27B-Q4_K_M.gguf" },
          { key: "n-gpu-layers", value: "99" },
        ],
      },
    ]);
  });

  it("splits only on the first '=' so values containing '=' stay intact", () => {
    const raw = [
      "[Qwen-27B]",
      "override-tensor = blk\\.0\\.ffn=CPU,blk\\.1\\.ffn=CPU",
      'chat-template-kwargs = {"expr": "a=b=c"}',
      "empty-val =",
    ].join("\n");

    const doc = parseIniDocument(raw);
    expect(doc.sections).toEqual([
      {
        name: "Qwen-27B",
        kind: "model",
        entries: [
          { key: "override-tensor", value: "blk\\.0\\.ffn=CPU,blk\\.1\\.ffn=CPU" },
          { key: "chat-template-kwargs", value: '{"expr": "a=b=c"}' },
          { key: "empty-val", value: "" },
        ],
      },
    ]);
  });

  it("handles empty input and CRLF line endings", () => {
    expect(parseIniDocument("")).toEqual({ preamble: [], sections: [] });
    expect(parseIniDocument("\n\n")).toEqual({ preamble: [], sections: [] });

    const crlf = "[*]\r\nctx-size = 4096\r\n\r\n[ModelA]\r\nmodel = /a.gguf\r\n";
    expect(parseIniDocument(crlf)).toEqual({
      preamble: [],
      sections: [
        { name: "*", kind: "global", entries: [{ key: "ctx-size", value: "4096" }] },
        { name: "ModelA", kind: "model", entries: [{ key: "model", value: "/a.gguf" }] },
      ],
    });
  });

  it("treats case-insensitive DEFAULT as global", () => {
    const doc = parseIniDocument("[default]\nthreads = 4\n");
    expect(doc.sections[0]?.kind).toBe("global");
  });
});

describe("serializeIniDocument", () => {
  it("formats preamble and sections separated by blank lines", () => {
    const doc: IniDocument = {
      preamble: ["# Header comment", ""],
      sections: [
        { name: "*", kind: "global", entries: [{ key: "ctx-size", value: "8192" }] },
        { name: "tag.qwen", kind: "layer", entries: [{ key: "jinja", value: "true" }] },
        {
          name: "Qwen-27B",
          kind: "model",
          entries: [
            { key: "model", value: "/models/qwen.gguf" },
            { key: "override-tensor", value: "blk\\.0=CPU" },
          ],
        },
      ],
    };

    expect(serializeIniDocument(doc)).toBe(
      [
        "# Header comment",
        "",
        "[*]",
        "ctx-size = 8192",
        "",
        "[tag.qwen]",
        "jinja = true",
        "",
        "[Qwen-27B]",
        "model = /models/qwen.gguf",
        "override-tensor = blk\\.0=CPU",
        "",
      ].join("\n"),
    );
  });

  it("skips entries with blank keys and returns empty string for empty docs", () => {
    expect(serializeIniDocument({ preamble: [], sections: [] })).toBe("");
    expect(
      serializeIniDocument({
        preamble: [],
        sections: [
          {
            name: "ModelA",
            kind: "model",
            entries: [
              { key: "   ", value: "ignored" },
              { key: "model", value: "/a.gguf" },
            ],
          },
        ],
      }),
    ).toBe("[ModelA]\nmodel = /a.gguf\n");
  });

  it("is round-trip stable", () => {
    const canonical = [
      "# Generated preset",
      "",
      "[*]",
      "ctx-size = 16384",
      "flash-attn = true",
      "",
      "[tag.qwen]",
      "rope-scaling = yarn",
      "",
      "[tag.coding]",
      "temp = 0.2",
      "",
      "[Llama-3-8B]",
      "model = /models/llama3-8b.gguf",
      "override-tensor = a=b,c=d",
      "",
    ].join("\n");

    const parsed = parseIniDocument(canonical);
    const reserialized = serializeIniDocument(parsed);
    expect(reserialized).toBe(canonical);
    expect(parseIniDocument(reserialized)).toEqual(parsed);
  });
});

describe("parseSectionEntries", () => {
  it("parses key = value lines, ignoring blank lines and #/; comments", () => {
    const raw = [
      "",
      "# Section comment",
      "; Semicolon comment",
      "  ctx-size = 8192  ",
      "flash-attn = true",
      "invalid-line-without-equals",
      "= missing-key",
      "",
    ].join("\n");

    expect(parseSectionEntries(raw)).toEqual([
      { key: "ctx-size", value: "8192" },
      { key: "flash-attn", value: "true" },
    ]);
  });

  it("splits only on the first '=' so values containing '=' stay intact", () => {
    const raw = [
      "override-tensor = blk\\.0\\.ffn=CPU,blk\\.1\\.ffn=CPU",
      'chat-template-kwargs = {"expr": "a=b=c"}',
      "empty-val =",
    ].join("\n");

    expect(parseSectionEntries(raw)).toEqual([
      { key: "override-tensor", value: "blk\\.0\\.ffn=CPU,blk\\.1\\.ffn=CPU" },
      { key: "chat-template-kwargs", value: '{"expr": "a=b=c"}' },
      { key: "empty-val", value: "" },
    ]);
  });

  it("ignores an optional leading [section] header line if pasted", () => {
    const raw = [
      "# Pasted section",
      "[Qwen-27B]",
      "model = /models/qwen.gguf",
      "n-gpu-layers = 99",
    ].join("\n");

    expect(parseSectionEntries(raw)).toEqual([
      { key: "model", value: "/models/qwen.gguf" },
      { key: "n-gpu-layers", value: "99" },
    ]);
  });

  it("handles empty input and CRLF line endings", () => {
    expect(parseSectionEntries("")).toEqual([]);
    expect(parseSectionEntries("\n\n[OnlyHeader]\n")).toEqual([]);
    expect(parseSectionEntries("a = 1\r\nb = 2\r\n")).toEqual([
      { key: "a", value: "1" },
      { key: "b", value: "2" },
    ]);
  });
});

describe("serializeSectionEntries", () => {
  it("formats non-empty-key entries as key = value joined by newline", () => {
    expect(
      serializeSectionEntries([
        { key: "  ", value: "ignored" },
        { key: " ctx-size ", value: " 8192 " },
        { key: "override-tensor", value: "a=b,c=d" },
      ]),
    ).toBe("ctx-size = 8192\noverride-tensor = a=b,c=d");
    expect(serializeSectionEntries([])).toBe("");
  });

  it("round-trips with parseSectionEntries", () => {
    const canonical = [
      "model = /models/qwen.gguf",
      "ctx-size = 16384",
      'chat-template-kwargs = {"a": "x=y"}',
    ].join("\n");

    const parsed = parseSectionEntries(canonical);
    const reserialized = serializeSectionEntries(parsed);
    expect(reserialized).toBe(canonical);
    expect(parseSectionEntries(reserialized)).toEqual(parsed);
  });
});

describe("validateSectionName", () => {
  it("rejects global and tag.* names when sectionFilter is models", () => {
    expect(validateSectionName("*", "models", [])).toBeDefined();
    expect(validateSectionName("DEFAULT", "models", [])).toBeDefined();
    expect(validateSectionName("default", "models", [])).toBeDefined();
    expect(validateSectionName("tag.vision", "models", [])).toBeDefined();
    expect(validateSectionName("Qwen-27B", "models", [])).toBeUndefined();
  });

  it("requires *, DEFAULT, or tag.<name> when sectionFilter is layers", () => {
    expect(validateSectionName("*", "layers", [])).toBeUndefined();
    expect(validateSectionName("DEFAULT", "layers", [])).toBeUndefined();
    expect(validateSectionName("tag.vision", "layers", [])).toBeUndefined();
    expect(validateSectionName("tag.", "layers", [])).toBeDefined();
    expect(validateSectionName("Qwen-27B", "layers", [])).toBeDefined();
  });

  it("rejects brackets and duplicates across all filters", () => {
    expect(validateSectionName("[Qwen]", "all", [])).toBeDefined();
    expect(validateSectionName("Qwen-27B", "models", ["Qwen-27B"])).toBeDefined();
  });
});

describe("countIgnoredRawLines", () => {
  it("counts non-empty, non-comment, non-header lines without valid key = value", () => {
    const raw = [
      "",
      "# comment",
      "; comment",
      "[Qwen-27B]",
      "ctx-size = 8192",
      "stray-line-without-equals",
      "= missing-key",
    ].join("\n");
    expect(countIgnoredRawLines(raw)).toBe(2);
    expect(countIgnoredRawLines("ctx-size = 8192\n# ok\n")).toBe(0);
  });
});
