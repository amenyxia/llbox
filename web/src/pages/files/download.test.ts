import { describe, expect, it } from "vitest";
import {
  buildFileTree,
  buildModelInitial,
  detectRepoFormats,
  isModelWeightOrConfig,
  parseHfInput,
  suggestRepoModelId,
} from "./download";

describe("parseHfInput", () => {
  it("parses plain owner/repo and owner/repo@rev", () => {
    expect(parseHfInput("Qwen/Qwen3-8B")).toEqual({ repo: "Qwen/Qwen3-8B" });
    expect(parseHfInput("  unsloth/Qwen3-8B-GGUF/  ")).toEqual({ repo: "unsloth/Qwen3-8B-GGUF" });
    expect(parseHfInput("Qwen/Qwen3-8B@fp8")).toEqual({ repo: "Qwen/Qwen3-8B", revision: "fp8" });
  });

  it("parses huggingface.co and hf.co repo URLs", () => {
    expect(parseHfInput("https://huggingface.co/Qwen/Qwen3-8B")).toEqual({ repo: "Qwen/Qwen3-8B" });
    expect(parseHfInput("https://huggingface.co/Qwen/Qwen3-8B/?tab=files#readme")).toEqual({ repo: "Qwen/Qwen3-8B" });
    expect(parseHfInput("huggingface.co/mlx-community/Qwen3-8B-4bit")).toEqual({ repo: "mlx-community/Qwen3-8B-4bit" });
    expect(parseHfInput("https://hf.co/Qwen/Qwen3-8B")).toEqual({ repo: "Qwen/Qwen3-8B" });
  });

  it("parses /tree/branch-name URLs and auto-fills revision", () => {
    expect(parseHfInput("https://huggingface.co/Qwen/Qwen3-8B/tree/fp8")).toEqual({
      repo: "Qwen/Qwen3-8B",
      revision: "fp8",
    });
    expect(parseHfInput("https://huggingface.co/owner/repo/tree/refs/pr/12")).toEqual({
      repo: "owner/repo",
      revision: "refs/pr/12",
    });
  });

  it("parses /blob/ and /resolve/ URLs with revision and file path", () => {
    expect(parseHfInput("https://huggingface.co/Qwen/Qwen3-8B/blob/main/config.json")).toEqual({
      repo: "Qwen/Qwen3-8B",
      revision: "main",
      file: "config.json",
    });
    expect(parseHfInput("https://huggingface.co/unsloth/Qwen3-8B-GGUF/blob/v1.0/sub/model-Q4_K_M.gguf?download=true")).toEqual({
      repo: "unsloth/Qwen3-8B-GGUF",
      revision: "v1.0",
      file: "sub/model-Q4_K_M.gguf",
    });
    expect(parseHfInput("https://huggingface.co/org/repo/resolve/main/weights/model.safetensors")).toEqual({
      repo: "org/repo",
      revision: "main",
      file: "weights/model.safetensors",
    });
  });

  it("parses hf:// URIs with optional revision and file path", () => {
    expect(parseHfInput("hf://owner/repo")).toEqual({ repo: "owner/repo" });
    expect(parseHfInput("hf://owner/repo/file.gguf")).toEqual({ repo: "owner/repo", file: "file.gguf" });
    expect(parseHfInput("hf://owner/repo/nested/model.safetensors")).toEqual({
      repo: "owner/repo",
      file: "nested/model.safetensors",
    });
    expect(parseHfInput("hf://owner/repo@v2/file.gguf")).toEqual({
      repo: "owner/repo",
      revision: "v2",
      file: "file.gguf",
    });
  });

  it("returns null for search queries and non-model HF paths", () => {
    expect(parseHfInput("")).toBeNull();
    expect(parseHfInput("qwen3 gguf")).toBeNull();
    expect(parseHfInput("https://huggingface.co/models")).toBeNull();
    expect(parseHfInput("https://huggingface.co/datasets/owner/data")).toBeNull();
    expect(parseHfInput("https://huggingface.co/spaces/owner/app")).toBeNull();
  });
});

describe("detectRepoFormats", () => {
  it("detects GGUF, MLX, and safetensors from tags and id", () => {
    expect(detectRepoFormats({ id: "unsloth/Qwen3-8B-GGUF", tags: ["transformers", "gguf"] })).toEqual(["GGUF"]);
    expect(detectRepoFormats({ id: "mlx-community/Qwen3-8B-4bit", tags: ["safetensors", "mlx"] })).toEqual([
      "MLX",
      "safetensors",
    ]);
    expect(detectRepoFormats({ id: "Qwen/Qwen3-8B", tags: ["safetensors", "text-generation"] })).toEqual(["safetensors"]);
    expect(detectRepoFormats({ id: "some/custom-repo", tags: [] })).toEqual([]);
  });
});

describe("isModelWeightOrConfig", () => {
  it("selects weights and runtime configs while excluding git metadata and docs", () => {
    expect(isModelWeightOrConfig("model.safetensors")).toBe(true);
    expect(isModelWeightOrConfig("weights/model-00001-of-00004.safetensors")).toBe(true);
    expect(isModelWeightOrConfig("pytorch_model.bin")).toBe(true);
    expect(isModelWeightOrConfig("adapter_model.pt")).toBe(true);
    expect(isModelWeightOrConfig("sdxl.ckpt")).toBe(true);
    expect(isModelWeightOrConfig("model.onnx")).toBe(true);
    expect(isModelWeightOrConfig("config.json")).toBe(true);
    expect(isModelWeightOrConfig("merges.txt")).toBe(true);
    expect(isModelWeightOrConfig("tokenizer.model")).toBe(true);
    expect(isModelWeightOrConfig("qwen.tiktoken")).toBe(true);
    expect(isModelWeightOrConfig("chat_template.jinja")).toBe(true);

    expect(isModelWeightOrConfig(".gitattributes")).toBe(false);
    expect(isModelWeightOrConfig(".gitignore")).toBe(false);
    expect(isModelWeightOrConfig("README.md")).toBe(false);
    expect(isModelWeightOrConfig("LICENSE.txt")).toBe(false);
    expect(isModelWeightOrConfig("docs/usage.txt")).toBe(false);
    expect(isModelWeightOrConfig("preview.png")).toBe(false);
  });
});

describe("buildModelInitial", () => {
  it("maps sharded GGUF + mmproj + extra files accurately", () => {
    const out = buildModelInitial({
      taskId: "t1",
      repo: "org/big-GGUF",
      dest: "org/big-GGUF",
      include: [
        "Q4_K_M/big-00001-of-00002.gguf",
        "Q4_K_M/big-00002-of-00002.gguf",
        "mmproj-F16.gguf",
        "config.json",
      ],
    });
    expect(out.id).toBeUndefined();
    expect(out.files).toEqual([
      { path: "hf://org/big-GGUF/Q4_K_M/big-00001-of-00002.gguf", role: "model" },
      { path: "hf://org/big-GGUF/Q4_K_M/big-00002-of-00002.gguf", role: "other" },
      { path: "hf://org/big-GGUF/mmproj-F16.gguf", role: "mmproj" },
      { path: "hf://org/big-GGUF/config.json", role: "other" },
    ]);
  });

  it("picks primary safetensors weight and suggests repo id for non-GGUF downloads", () => {
    const out = buildModelInitial({
      taskId: "t2",
      repo: "Qwen/Qwen3-8B",
      revision: "main",
      dest: "Qwen/Qwen3-8B",
      include: [
        "config.json",
        "model-00001-of-00002.safetensors",
        "model-00002-of-00002.safetensors",
        "tokenizer.json",
      ],
    });
    expect(out.id).toBe("Qwen3-8B");
    expect(out.files).toEqual([
      { path: "hf://Qwen/Qwen3-8B/config.json", role: "other" },
      { path: "hf://Qwen/Qwen3-8B/model-00001-of-00002.safetensors", role: "model" },
      { path: "hf://Qwen/Qwen3-8B/model-00002-of-00002.safetensors", role: "other" },
      { path: "hf://Qwen/Qwen3-8B/tokenizer.json", role: "other" },
    ]);
  });

  it("uses dest-relative paths when downloaded into a custom folder", () => {
    const out = buildModelInitial({
      taskId: "t3",
      repo: "Qwen/Qwen3-8B",
      dest: "custom/qwen3",
      include: ["model.safetensors", "config.json"],
    });
    expect(out.files).toEqual([
      { path: "custom/qwen3/model.safetensors", role: "model" },
      { path: "custom/qwen3/config.json", role: "other" },
    ]);
  });

  it("sanitizes repo names into valid model IDs", () => {
    expect(suggestRepoModelId("org/My Model (v1)")).toBe("My-Model--v1-");
  });
});

describe("buildFileTree", () => {
  it("returns an empty array for empty input", () => {
    expect(buildFileTree([])).toEqual([]);
  });

  it("groups nested folders, computes recursive sizes/counts, and sorts folders before files alphabetically", () => {
    const tree = buildFileTree([
      { path: "tokenizer.json", size: 300 },
      { path: "config.json", size: 100 },
      { path: "weights/fp8/shard-00002.safetensors", size: 2000 },
      { path: "weights/fp8/shard-00001.safetensors", size: 1500 },
      { path: "weights/index.json", size: 50 },
      { path: "Q4_K_M/model.gguf", size: 4000 },
    ]);

    expect(tree).toEqual([
      {
        type: "dir",
        name: "Q4_K_M",
        path: "Q4_K_M",
        size: 4000,
        fileCount: 1,
        children: [
          {
            type: "file",
            name: "model.gguf",
            path: "Q4_K_M/model.gguf",
            size: 4000,
          },
        ],
      },
      {
        type: "dir",
        name: "weights",
        path: "weights",
        size: 3550,
        fileCount: 3,
        children: [
          {
            type: "dir",
            name: "fp8",
            path: "weights/fp8",
            size: 3500,
            fileCount: 2,
            children: [
              {
                type: "file",
                name: "shard-00001.safetensors",
                path: "weights/fp8/shard-00001.safetensors",
                size: 1500,
              },
              {
                type: "file",
                name: "shard-00002.safetensors",
                path: "weights/fp8/shard-00002.safetensors",
                size: 2000,
              },
            ],
          },
          {
            type: "file",
            name: "index.json",
            path: "weights/index.json",
            size: 50,
          },
        ],
      },
      {
        type: "file",
        name: "config.json",
        path: "config.json",
        size: 100,
      },
      {
        type: "file",
        name: "tokenizer.json",
        path: "tokenizer.json",
        size: 300,
      },
    ]);
  });

  it("deduplicates files by path without double-counting folder sizes", () => {
    const tree = buildFileTree([
      { path: "Q8_0/model.gguf", size: 5000 },
      { path: "Q8_0/model.gguf", size: 5000 },
      { path: "config.json", size: 120 },
      { path: "/config.json", size: 120 },
    ]);

    expect(tree).toEqual([
      {
        type: "dir",
        name: "Q8_0",
        path: "Q8_0",
        size: 5000,
        fileCount: 1,
        children: [
          {
            type: "file",
            name: "model.gguf",
            path: "Q8_0/model.gguf",
            size: 5000,
          },
        ],
      },
      {
        type: "file",
        name: "config.json",
        path: "config.json",
        size: 120,
      },
    ]);
  });
});
