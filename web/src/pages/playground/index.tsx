import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Check, Copy, Download, Loader2, MessageSquare, Pencil, RotateCcw, Send, SlidersHorizontal, Square } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg, streamPost } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useFeature } from "@/lib/features";
import { useManaged } from "@/lib/managed";
import { isLive, useInstances, useModels } from "@/lib/queries";
import { cn, copyText, formatDuration, formatNumber } from "@/lib/utils";
import { StatusDot } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input, Textarea } from "@/components/ui/input";
import { Select, type Option } from "@/components/ui/select";
import type { PromptResult } from "@/components/prompt-tester";
import { Markdown } from "@/pages/engines/render";
import { LoadButton, runOf } from "@/pages/models/common";
import { isOnline, type MeshStatus } from "@/pages/network/types";

type ModelChoice = {
  key: string;
  modelId: string;
  label: string;
  hint: string;
  endpoint: string;
  loaded: boolean;
  remote: boolean;
};

type TurnStats = {
  ttft_ms?: number;
  gen_per_sec?: number;
  prompt_per_sec?: number;
  tokens_in?: number;
  tokens_out?: number;
  duration_ms?: number;
  load_ms?: number;
};

type ChatTurn = {
  id: string;
  role: "user" | "assistant";
  content: string;
  reasoning?: string;
  model?: string;
  streaming?: boolean;
  phase?: "loading" | "generating";
  error?: string;
  stats?: TurnStats;
};

const STARTER_PROMPTS = [
  {
    label: "Explain neural networks",
    prompt: "Explain how neural networks work in simple terms, using an everyday analogy.",
  },
  {
    label: "Summarize text",
    prompt: "Help me summarize a short article or email into 3 clear bullet points. Ask me to paste it.",
  },
  {
    label: "Brainstorm a weekend project",
    prompt: "Help me brainstorm 5 fun, practical ideas for a weekend project I can finish in a couple of days.",
  },
  {
    label: "Draft a polite follow-up",
    prompt: "Draft a brief, polite follow-up message checking in on an email I sent a week ago.",
  },
] as const;

type ContentSegment =
  | { kind: "prose"; text: string }
  | { kind: "code"; lang: string; code: string };

function splitCodeFences(text: string): ContentSegment[] {
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  const out: ContentSegment[] = [];
  let prose: string[] = [];
  let i = 0;

  const flushProse = () => {
    const joined = prose.join("\n").trim();
    if (joined) out.push({ kind: "prose", text: joined });
    prose = [];
  };

  while (i < lines.length) {
    const trimmed = lines[i].trimStart();
    if (trimmed.startsWith("```")) {
      flushProse();
      const lang = trimmed.slice(3).trim();
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trimStart().startsWith("```")) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      out.push({ kind: "code", lang, code: codeLines.join("\n") });
      continue;
    }
    prose.push(lines[i]);
    i++;
  }
  flushProse();
  return out;
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);
  const handleCopy = async () => {
    if (await copyText(code)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    }
  };
  return (
    <div className="my-2 overflow-hidden rounded-[3px] border border-line bg-raised">
      <div className="flex items-center justify-between border-b border-line bg-surface/60 px-3 py-1">
        <span className="font-mono text-[11px] text-faint">{lang || "code"}</span>
        <button
          type="button"
          onClick={() => void handleCopy()}
          className="inline-flex min-h-8 items-center gap-1 rounded-[2px] px-2 py-1 font-mono text-[11px] text-muted transition-colors hover:bg-raised hover:text-fg sm:min-h-0 sm:px-1.5 sm:py-0.5"
          aria-label="Copy code block"
        >
          {copied ? <Check className="size-3 text-ok" /> : <Copy className="size-3" />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre className="overflow-x-auto p-3 font-mono text-[12px] leading-relaxed text-fg">{code}</pre>
    </div>
  );
}

function AssistantBody({ text }: { text: string }) {
  const segments = useMemo(() => splitCodeFences(text), [text]);
  return (
    <div className="space-y-2">
      {segments.map((segItem, idx) =>
        segItem.kind === "code" ? (
          <CodeBlock key={idx} lang={segItem.lang} code={segItem.code} />
        ) : (
          <Markdown key={idx} text={segItem.text} />
        ),
      )}
    </div>
  );
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  if (!text) return null;
  const onCopy = async () => {
    if (await copyText(text)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    }
  };
  return (
    <button
      type="button"
      onClick={() => void onCopy()}
      aria-label={label}
      className="inline-flex min-h-8 items-center gap-1 rounded-[2px] px-2 py-1 font-mono text-[11px] text-faint transition-colors hover:bg-raised hover:text-fg sm:min-h-0 sm:px-1.5 sm:py-0.5"
    >
      {copied ? <Check className="size-3 text-ok" /> : <Copy className="size-3" />}
      {copied ? "Copied" : "Copy"}
    </button>
  );
}

function TelemetryStrip({ stats, streaming }: { stats?: TurnStats; streaming?: boolean }) {
  if (!stats && !streaming) return null;
  const ttft = stats?.ttft_ms != null ? formatDuration(stats.ttft_ms) : "—";
  const tps = stats?.gen_per_sec ? `${formatNumber(stats.gen_per_sec, 1)} tok/s` : "—";
  const out = stats?.tokens_out != null ? formatNumber(stats.tokens_out, 0) : "—";
  const load =
    stats?.load_ms != null
      ? stats.load_ms > 0
        ? formatDuration(stats.load_ms)
        : "warm"
      : "—";

  return (
    <div className="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1 font-mono text-[11.5px] text-muted tabular">
      <span>
        <span className="text-faint">TTFT</span> {ttft}
      </span>
      <span>
        <span className="text-faint">speed</span> {tps}
      </span>
      <span>
        <span className="text-faint">out</span> {out}
      </span>
      <span>
        <span className="text-faint">load</span> {load}
      </span>
    </div>
  );
}

const clamp = (n: number, min: number, max: number) => Math.min(max, Math.max(min, n));

const STORAGE_KEY = "llbox.playground.v1";
const DEFAULT_TEMPERATURE = "0.7";
const DEFAULT_MAX_TOKENS = "2048";

type PersistedPlayground = {
  messages: ChatTurn[];
  system: string;
  model: string;
  temperature: string;
  maxTokens: string;
  topP: string;
  minP: string;
  seed: string;
  stop: string;
};

function sanitizeTurn(raw: unknown): ChatTurn | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  if ((r.role !== "user" && r.role !== "assistant") || typeof r.id !== "string" || typeof r.content !== "string") {
    return null;
  }
  return {
    id: r.id,
    role: r.role,
    content: r.content,
    ...(typeof r.reasoning === "string" && r.reasoning ? { reasoning: r.reasoning } : {}),
    ...(typeof r.model === "string" && r.model ? { model: r.model } : {}),
    ...(typeof r.error === "string" && r.error ? { error: r.error } : {}),
    ...(r.stats && typeof r.stats === "object" ? { stats: r.stats as TurnStats } : {}),
  };
}

function readSavedPlayground(): PersistedPlayground {
  const fallback: PersistedPlayground = {
    messages: [],
    system: "",
    model: "",
    temperature: DEFAULT_TEMPERATURE,
    maxTokens: DEFAULT_MAX_TOKENS,
    topP: "",
    minP: "",
    seed: "",
    stop: "",
  };
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as Partial<PersistedPlayground>;
    if (!parsed || typeof parsed !== "object") return fallback;
    const messages = Array.isArray(parsed.messages)
      ? parsed.messages.map(sanitizeTurn).filter((t): t is ChatTurn => t !== null)
      : [];
    return {
      messages,
      system: typeof parsed.system === "string" ? parsed.system : "",
      model: typeof parsed.model === "string" ? parsed.model : "",
      temperature: typeof parsed.temperature === "string" ? parsed.temperature : DEFAULT_TEMPERATURE,
      maxTokens: typeof parsed.maxTokens === "string" ? parsed.maxTokens : DEFAULT_MAX_TOKENS,
      topP: typeof parsed.topP === "string" ? parsed.topP : "",
      minP: typeof parsed.minP === "string" ? parsed.minP : "",
      seed: typeof parsed.seed === "string" ? parsed.seed : "",
      stop: typeof parsed.stop === "string" ? parsed.stop : "",
    };
  } catch {
    return fallback;
  }
}

function writeSavedPlayground(state: PersistedPlayground) {
  try {
    const compact: PersistedPlayground = {
      ...state,
      messages: state.messages.map((t) => ({
        id: t.id,
        role: t.role,
        content: t.content,
        ...(t.reasoning ? { reasoning: t.reasoning } : {}),
        ...(t.model ? { model: t.model } : {}),
        ...(t.error ? { error: t.error } : {}),
        ...(t.stats ? { stats: t.stats } : {}),
      })),
    };
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(compact));
  } catch {
    // Ignore storage quota / private mode errors.
  }
}

function nextTurnSeed(turns: ChatTurn[]): number {
  let maxId = 0;
  for (const t of turns) {
    const match = /^[ua]-(\d+)$/.exec(t.id);
    if (match) {
      const n = Number(match[1]);
      if (Number.isFinite(n) && n > maxId) maxId = n;
    }
  }
  return maxId + 1;
}

function formatConversationMarkdown(turns: ChatTurn[], systemPrompt: string, modelLabel?: string): string {
  const parts: string[] = [
    `# ${modelLabel ? `Playground — ${modelLabel}` : "Playground Conversation"}`,
  ];
  if (systemPrompt.trim()) {
    parts.push(`## System\n\n${systemPrompt.trim()}`);
  }
  for (const turn of turns) {
    if (turn.role === "user") {
      parts.push(`## User\n\n${turn.content}`);
    } else {
      const heading = turn.model ? `## Assistant (${turn.model})` : "## Assistant";
      const body: string[] = [];
      if (turn.reasoning) {
        body.push(`<details>\n<summary>Thinking</summary>\n\n${turn.reasoning}\n\n</details>`);
      }
      if (turn.content) {
        body.push(turn.content);
      }
      if (turn.error) {
        body.push(`> Error: ${turn.error}`);
      }
      parts.push(`${heading}\n\n${body.join("\n\n") || "(empty reply)"}`);
    }
  }
  return parts.join("\n\n") + "\n";
}

export function PlaygroundPage() {
  const canRead = useCan("models.read");
  const canLoad = useCan("models.load");
  const canSystem = useCan("system.read");
  const rawOn = useFeature("raw_flags");
  const linking = useFeature("linking");
  const managed = useManaged();

  const models = useModels(undefined, canRead);
  const instances = useInstances(canRead);
  const mesh = useQuery({
    enabled: canSystem,
    queryKey: ["mesh"],
    queryFn: () => api.get<MeshStatus>("/mesh"),
    refetchInterval: 5000,
  });

  const choices = useMemo<ModelChoice[]>(() => {
    const liveIds = new Set(
      (instances.data ?? [])
        .filter((inst) => isLive(inst) && !inst.freed && inst.model?.id)
        .map((inst) => inst.model!.id),
    );
    const localList: ModelChoice[] = (models.data ?? []).map((m) => {
      const loaded = liveIds.has(m.id);
      const parts = [m.install_id];
      if (loaded) parts.push("loaded");
      if (m.needs_download) parts.push("downloads on use");
      return {
        key: `local:${m.id}`,
        modelId: m.id,
        label: m.name || m.id,
        hint: parts.join(" · "),
        endpoint: `/models/${seg(m.id)}/prompt`,
        loaded,
        remote: false,
      };
    });

    if (managed.remote || !mesh.data?.peers?.length) return localList;

    const remoteList: ModelChoice[] = [];
    for (const peer of mesh.data.peers) {
      if (peer.revoked_at || !isOnline(peer)) continue;
      for (const mm of peer.descriptor?.models ?? []) {
        const display = peer.prefix ? `${peer.prefix}:${mm.model}` : `${peer.name} / ${mm.model}`;
        remoteList.push({
          key: `peer:${peer.id}:${mm.model}`,
          modelId: mm.model,
          label: display,
          hint: `${peer.name} · ${mm.install}${mm.loaded ? " · loaded" : ""}`,
          endpoint: `/nodes/${seg(peer.id)}/models/${seg(mm.model)}/prompt`,
          loaded: mm.loaded,
          remote: true,
        });
      }
    }
    return [...localList, ...remoteList];
  }, [models.data, instances.data, mesh.data, managed.remote]);

  const selectOptions = useMemo<Option[]>(
    () => choices.map((c) => ({ value: c.key, label: c.label, hint: c.hint })),
    [choices],
  );

  const [initialSaved] = useState<PersistedPlayground>(() => readSavedPlayground());

  const [selectedKey, setSelectedKey] = useState(initialSaved.model);
  const selected = useMemo(
    () => choices.find((c) => c.key === selectedKey) ?? null,
    [choices, selectedKey],
  );
  const localRun = useMemo(
    () => (selected && !selected.remote ? runOf(instances.data, selected.modelId) : null),
    [selected, instances.data],
  );

  useEffect(() => {
    if (models.isPending) return;
    if (selectedKey.startsWith("peer:") && canSystem && !managed.remote && mesh.isPending) return;
    if (!choices.length) {
      if (selectedKey) setSelectedKey("");
      return;
    }
    if (!choices.some((c) => c.key === selectedKey)) {
      const preferred = choices.find((c) => c.loaded) ?? choices[0];
      setSelectedKey(preferred.key);
    }
  }, [choices, selectedKey, models.isPending, mesh.isPending, canSystem, managed.remote]);

  const [turns, setTurns] = useState<ChatTurn[]>(initialSaved.messages);
  const [input, setInput] = useState("");
  const [systemPrompt, setSystemPrompt] = useState(initialSaved.system);
  const [temperature, setTemperature] = useState(initialSaved.temperature);
  const [maxTokens, setMaxTokens] = useState(initialSaved.maxTokens);
  const [topP, setTopP] = useState(initialSaved.topP);
  const [minP, setMinP] = useState(initialSaved.minP);
  const [seed, setSeed] = useState(initialSaved.seed);
  const [stop, setStop] = useState(initialSaved.stop);
  const [isDesktop, setIsDesktop] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1024 : true,
  );
  useEffect(() => {
    if (typeof window === "undefined") return;
    const mq = window.matchMedia("(min-width: 1024px)");
    const update = () => setIsDesktop(mq.matches);
    update();
    mq.addEventListener("change", update);
    return () => mq.removeEventListener("change", update);
  }, []);

  const [showParams, setShowParams] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1024 && rawOn : false,
  );
  const paramsTouchedRef = useRef(false);
  useEffect(() => {
    if (!paramsTouchedRef.current) {
      setShowParams(typeof window !== "undefined" ? window.innerWidth >= 1024 && rawOn : false);
    }
  }, [rawOn]);

  const [editingTurnId, setEditingTurnId] = useState<string | null>(null);
  const [editingText, setEditingText] = useState("");

  const [streaming, setStreaming] = useState(false);
  const [phase, setPhase] = useState<"" | "loading" | "generating">("");
  const [liveLoadMs, setLiveLoadMs] = useState<number | undefined>(undefined);

  const abortRef = useRef<AbortController | null>(null);
  const bottomRef = useRef<HTMLDivElement | null>(null);
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const nextIdRef = useRef(nextTurnSeed(initialSaved.messages));

  const persistedSnapshot = useMemo<PersistedPlayground>(
    () => ({
      messages: turns,
      system: systemPrompt,
      model: selectedKey,
      temperature,
      maxTokens,
      topP,
      minP,
      seed,
      stop,
    }),
    [turns, systemPrompt, selectedKey, temperature, maxTokens, topP, minP, seed, stop],
  );
  const latestSnapshotRef = useRef(persistedSnapshot);
  latestSnapshotRef.current = persistedSnapshot;

  useEffect(() => {
    const timer = window.setTimeout(() => {
      writeSavedPlayground(persistedSnapshot);
    }, 150);
    return () => window.clearTimeout(timer);
  }, [persistedSnapshot]);

  useEffect(() => {
    const flush = () => writeSavedPlayground(latestSnapshotRef.current);
    window.addEventListener("pagehide", flush);
    return () => {
      window.removeEventListener("pagehide", flush);
      flush();
    };
  }, []);

  useEffect(() => () => abortRef.current?.abort(), []);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ block: "end" });
  }, [turns.length, streaming]);

  const patchAssistantTurn = (id: string, updater: (t: ChatTurn) => ChatTurn) => {
    setTurns((prev) => prev.map((t) => (t.id === id ? updater(t) : t)));
  };

  const stopGeneration = () => {
    abortRef.current?.abort();
  };

  const clearConversation = () => {
    abortRef.current?.abort();
    setTurns([]);
    setEditingTurnId(null);
    setEditingText("");
    setPhase("");
    setLiveLoadMs(undefined);
    composerRef.current?.focus();
  };

  const exportMarkdown = () => {
    if (turns.length === 0) return;
    const md = formatConversationMarkdown(turns, systemPrompt, selected?.label);
    const stamp = new Date().toISOString().slice(0, 10);
    const url = URL.createObjectURL(new Blob([md], { type: "text/markdown;charset=utf-8" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `llbox-playground-${stamp}.md`;
    a.click();
    URL.revokeObjectURL(url);
    toast.success("Exported conversation as Markdown");
  };

  const runCompletion = async (prefixTurns: ChatTurn[]) => {
    if (!selected || streaming || !canLoad) return;

    abortRef.current?.abort();
    const ac = new AbortController();
    abortRef.current = ac;

    const assistantId = `a-${nextIdRef.current++}`;
    const assistantTurn: ChatTurn = {
      id: assistantId,
      role: "assistant",
      content: "",
      model: selected.label,
      streaming: true,
      phase: "loading",
    };

    const historyMessages = prefixTurns
      .filter((t) => t.content.trim() !== "")
      .map((t) => ({ role: t.role, content: t.content }));

    setEditingTurnId(null);
    setEditingText("");
    setTurns([...prefixTurns, assistantTurn]);
    setStreaming(true);
    setPhase("loading");
    setLiveLoadMs(undefined);

    const parsedTemp = Number(temperature);
    const clampedTemp = Number.isFinite(parsedTemp) ? clamp(parsedTemp, 0, 2) : 0.7;
    const parsedMax = Number(maxTokens);
    const clampedMax = Number.isFinite(parsedMax) ? Math.round(clamp(parsedMax, 64, 32768)) : 2048;

    const payload: Record<string, unknown> = {
      messages: historyMessages,
      system: systemPrompt.trim(),
      temperature: clampedTemp,
      max_tokens: clampedMax,
      stream: true,
    };
    if (topP.trim() !== "") {
      const n = Number(topP);
      if (Number.isFinite(n)) payload.top_p = clamp(n, 0, 1);
    }
    if (minP.trim() !== "") {
      const n = Number(minP);
      if (Number.isFinite(n)) payload.min_p = clamp(n, 0, 1);
    }
    if (seed.trim() !== "") {
      const n = Number(seed);
      if (Number.isFinite(n)) payload.seed = Math.trunc(n);
    }
    const stopList = stop
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (stopList.length > 0) {
      payload.stop = stopList;
    }

    const reqStart = performance.now();
    let genStart = reqStart;
    let recordedTTFT = false;

    try {
      await streamPost(
        selected.endpoint,
        payload,
        (ev, data) => {
          if (ev === "status" && data && typeof data === "object") {
            const st = data as { phase?: string; load_ms?: number };
            if (st.phase === "loading" || st.phase === "generating") {
              setPhase(st.phase);
              if (st.phase === "generating") {
                genStart = performance.now();
                if (typeof st.load_ms === "number") {
                  setLiveLoadMs(st.load_ms);
                }
              }
              patchAssistantTurn(assistantId, (t) => ({
                ...t,
                phase: st.phase === "loading" ? "loading" : "generating",
                stats:
                  typeof st.load_ms === "number"
                    ? { ...t.stats, load_ms: st.load_ms }
                    : t.stats,
              }));
            }
          } else if (ev === "delta" && data && typeof data === "object") {
            const d = data as { text?: string; reasoning?: string };
            if (!recordedTTFT && (d.text || d.reasoning)) {
              recordedTTFT = true;
              const liveTtft = Math.max(0, Math.round(performance.now() - genStart));
              patchAssistantTurn(assistantId, (t) => ({
                ...t,
                content: t.content + (d.text ?? ""),
                reasoning: (t.reasoning ?? "") + (d.reasoning ?? ""),
                stats: { ...t.stats, ttft_ms: t.stats?.ttft_ms ?? liveTtft },
              }));
              return;
            }
            if (d.text || d.reasoning) {
              patchAssistantTurn(assistantId, (t) => ({
                ...t,
                content: t.content + (d.text ?? ""),
                reasoning: (t.reasoning ?? "") + (d.reasoning ?? ""),
              }));
            }
          } else if (ev === "done" && data && typeof data === "object") {
            const res = data as PromptResult;
            patchAssistantTurn(assistantId, (t) => ({
              ...t,
              content: res.text || t.content,
              reasoning: res.reasoning || t.reasoning,
              streaming: false,
              phase: undefined,
              stats: {
                ttft_ms: res.ttft_ms,
                gen_per_sec: res.gen_per_sec,
                prompt_per_sec: res.prompt_per_sec,
                tokens_in: res.tokens_in,
                tokens_out: res.tokens_out,
                duration_ms: res.duration_ms,
                load_ms: res.load_ms ?? t.stats?.load_ms ?? 0,
              },
            }));
          } else if (ev === "error" && data && typeof data === "object") {
            const msg = (data as { message?: string }).message || "Prompt failed";
            patchAssistantTurn(assistantId, (t) => ({
              ...t,
              streaming: false,
              phase: undefined,
              error: msg,
            }));
          }
        },
        ac.signal,
      );
      patchAssistantTurn(assistantId, (t) => (t.streaming ? { ...t, streaming: false, phase: undefined } : t));
    } catch (e) {
      if ((e as { name?: string })?.name === "AbortError") {
        patchAssistantTurn(assistantId, (t) => ({ ...t, streaming: false, phase: undefined }));
      } else {
        patchAssistantTurn(assistantId, (t) => ({
          ...t,
          streaming: false,
          phase: undefined,
          error: errorMessage(e),
        }));
      }
    } finally {
      setStreaming(false);
      setPhase("");
      abortRef.current = null;
    }
  };

  const sendMessage = async (overrideText?: string) => {
    const raw = overrideText ?? input;
    const text = raw.trim();
    if (!text || !selected || streaming || !canLoad) return;

    const userId = `u-${nextIdRef.current++}`;
    const userTurn: ChatTurn = { id: userId, role: "user", content: text };
    if (overrideText === undefined) setInput("");
    await runCompletion([...turns, userTurn]);
  };

  const saveEditedTurn = async (turnId: string) => {
    const trimmed = editingText.trim();
    if (!trimmed || !selected || streaming || !canLoad) return;
    const idx = turns.findIndex((t) => t.id === turnId && t.role === "user");
    if (idx === -1) return;
    const prefix = turns.slice(0, idx).concat({ ...turns[idx], content: trimmed });
    await runCompletion(prefix);
  };

  const regenerateTurn = async (turnIndex: number) => {
    if (!selected || streaming || !canLoad) return;
    let userIdx = -1;
    for (let i = turnIndex - 1; i >= 0; i--) {
      if (turns[i].role === "user") {
        userIdx = i;
        break;
      }
    }
    if (userIdx === -1) return;
    await runCompletion(turns.slice(0, userIdx + 1));
  };

  if (!canRead) {
    return (
      <div className="py-12 text-center">
        <p className="text-[14px] font-medium text-fg">Playground unavailable</p>
        <p className="mt-1 text-[13px] text-muted">Your account needs the models.read permission to list and prompt models.</p>
      </div>
    );
  }

  const paramsFields = (
    <div className="flex flex-col gap-4">
      <Field label="System prompt" htmlFor="pg-system">
        <Textarea
          id="pg-system"
          rows={4}
          value={systemPrompt}
          onChange={(e) => setSystemPrompt(e.target.value)}
          placeholder="Optional instructions for the model…"
          className="text-base sm:text-[13px]"
        />
      </Field>

      <Field
        label="Temperature"
        htmlFor="pg-temperature"
        aside={<span className="font-mono text-[11.5px] text-muted tabular">0.0 – 2.0</span>}
      >
        <Input
          id="pg-temperature"
          type="number"
          min={0}
          max={2}
          step={0.1}
          value={temperature}
          onChange={(e) => setTemperature(e.target.value)}
          onBlur={() => {
            const n = Number(temperature);
            setTemperature(Number.isFinite(n) ? clamp(n, 0, 2).toString() : DEFAULT_TEMPERATURE);
          }}
          className="font-mono text-base tabular sm:text-[13px]"
        />
      </Field>

      <Field
        label="Max tokens"
        htmlFor="pg-max-tokens"
        aside={<span className="font-mono text-[11.5px] text-muted tabular">64 – 32768</span>}
      >
        <Input
          id="pg-max-tokens"
          type="number"
          min={64}
          max={32768}
          step={64}
          value={maxTokens}
          onChange={(e) => setMaxTokens(e.target.value)}
          onBlur={() => {
            const n = Number(maxTokens);
            setMaxTokens(Number.isFinite(n) ? String(Math.round(clamp(n, 64, 32768))) : DEFAULT_MAX_TOKENS);
          }}
          className="font-mono text-base tabular sm:text-[13px]"
        />
      </Field>

      {rawOn ? (
        <>
          <Field
            label="Top P"
            htmlFor="pg-top-p"
            aside={<span className="font-mono text-[11.5px] text-muted tabular">0.0 – 1.0</span>}
          >
            <Input
              id="pg-top-p"
              type="number"
              min={0}
              max={1}
              step={0.05}
              value={topP}
              onChange={(e) => setTopP(e.target.value)}
              onBlur={() => {
                if (topP.trim() === "") {
                  setTopP("");
                  return;
                }
                const n = Number(topP);
                setTopP(Number.isFinite(n) ? clamp(n, 0, 1).toString() : "");
              }}
              placeholder="Default"
              className="font-mono text-base tabular sm:text-[13px]"
            />
          </Field>

          <Field
            label="Min P"
            htmlFor="pg-min-p"
            aside={<span className="font-mono text-[11.5px] text-muted tabular">0.0 – 1.0</span>}
          >
            <Input
              id="pg-min-p"
              type="number"
              min={0}
              max={1}
              step={0.05}
              value={minP}
              onChange={(e) => setMinP(e.target.value)}
              onBlur={() => {
                if (minP.trim() === "") {
                  setMinP("");
                  return;
                }
                const n = Number(minP);
                setMinP(Number.isFinite(n) ? clamp(n, 0, 1).toString() : "");
              }}
              placeholder="Default"
              className="font-mono text-base tabular sm:text-[13px]"
            />
          </Field>

          <Field
            label="Seed"
            htmlFor="pg-seed"
            aside={<span className="font-mono text-[11.5px] text-muted">blank = random</span>}
          >
            <Input
              id="pg-seed"
              type="number"
              step={1}
              value={seed}
              onChange={(e) => setSeed(e.target.value)}
              onBlur={() => {
                if (seed.trim() === "") {
                  setSeed("");
                  return;
                }
                const n = Number(seed);
                setSeed(Number.isFinite(n) ? String(Math.trunc(n)) : "");
              }}
              placeholder="Random"
              className="font-mono text-base tabular sm:text-[13px]"
            />
          </Field>

          <Field
            label="Stop sequences"
            htmlFor="pg-stop"
            aside={<span className="font-mono text-[11.5px] text-muted">comma-separated</span>}
          >
            <Input
              id="pg-stop"
              type="text"
              value={stop}
              onChange={(e) => setStop(e.target.value)}
              placeholder="e.g. END, ###"
              className="font-mono text-base sm:text-[13px]"
            />
          </Field>
        </>
      ) : null}

      {turns.length === 0 ? (
        <div className="space-y-2 border-t border-line pt-4">
          <div className="font-mono text-[11px] font-medium uppercase tracking-wider text-faint">
            Quick prompts
          </div>
          <div className="flex flex-col gap-1.5">
            {STARTER_PROMPTS.map((preset) => (
              <button
                key={preset.label}
                type="button"
                disabled={!selected || streaming}
                onClick={() => {
                  setInput(preset.prompt);
                  if (!isDesktop) setShowParams(false);
                  composerRef.current?.focus();
                }}
                className={cn(
                  buttonClass("outline", "sm"),
                  "h-auto justify-start px-2.5 py-1.5 text-left text-[12px] font-normal whitespace-normal text-muted hover:text-fg",
                )}
              >
                {preset.label}
              </button>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );

  return (
    <div className="flex h-[calc(100dvh-6.25rem)] min-h-[420px] flex-col gap-6 lg:h-[calc(100dvh-7rem)] lg:min-h-[480px] lg:flex-row">
      {/* Main conversation area */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {/* Top bar */}
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-line pb-3">
          <div className="flex w-full min-w-0 flex-wrap items-center gap-3 sm:w-auto">
            <div className="w-full sm:w-72">
              <Select
                aria-label="Model"
                value={selected?.key}
                onChange={setSelectedKey}
                options={selectOptions}
                disabled={streaming || choices.length === 0}
                placeholder={models.isPending ? "Loading models…" : models.isError ? "Couldn't load models" : "No models available"}
              />
            </div>
            {streaming ? (
              <span className="inline-flex items-center gap-1.5 font-mono text-[12px] text-muted tabular">
                <Loader2 className="size-3.5 animate-spin text-accent" />
                {phase === "generating" ? "Generating" : "Loading model"}
                {liveLoadMs ? ` · loaded in ${formatDuration(liveLoadMs)}` : ""}
              </span>
            ) : selected ? (
              <div className="flex items-center gap-2">
                <span className="inline-flex items-center gap-1.5 text-[12px] text-muted">
                  <StatusDot
                    tone={
                      localRun
                        ? localRun.state === "loaded"
                          ? "ok"
                          : localRun.state === "loading"
                            ? "accent"
                            : localRun.state === "idle"
                              ? "warn"
                              : localRun.state === "failed"
                                ? "bad"
                                : "neutral"
                        : selected.loaded
                          ? "ok"
                          : "neutral"
                    }
                  />
                  {localRun
                    ? localRun.state === "loaded"
                      ? "Ready"
                      : localRun.state === "loading"
                        ? "Loading…"
                        : localRun.state === "idle"
                          ? "Idle"
                          : localRun.state === "failed"
                            ? "Failed"
                            : "Loads on send"
                    : selected.loaded
                      ? "Ready"
                      : "Loads on send"}
                </span>
                {!selected.remote && canLoad ? <LoadButton modelId={selected.modelId} size="sm" /> : null}
              </div>
            ) : null}
          </div>

          <div className="flex items-center gap-1.5">
            {turns.length > 0 ? (
              <Button
                variant="ghost"
                size="sm"
                onClick={exportMarkdown}
                aria-label="Export Markdown"
                title="Export conversation as Markdown"
              >
                <Download />
                <span className="hidden sm:inline">Export</span>
              </Button>
            ) : null}
            <Button
              variant="ghost"
              size="sm"
              onClick={clearConversation}
              disabled={turns.length === 0 && !streaming}
              aria-label="Clear conversation"
            >
              <RotateCcw />
              Clear
            </Button>
            <Button
              variant={showParams ? "secondary" : "ghost"}
              size="sm"
              onClick={() => {
                paramsTouchedRef.current = true;
                setShowParams((v) => !v);
              }}
              aria-expanded={showParams}
              aria-label="Toggle parameters"
            >
              <SlidersHorizontal />
              <span className="hidden sm:inline">Parameters</span>
            </Button>
          </div>
        </div>

        {/* Open message list */}
        <div className="min-h-0 flex-1 overflow-y-auto py-4 pr-1">
          {turns.length === 0 ? (
            <div className="flex h-full min-h-60 flex-col justify-center py-8">
              <div className="max-w-lg space-y-2">
                <div className="inline-flex items-center gap-2 font-mono text-[11px] font-medium uppercase tracking-wider text-faint">
                  <MessageSquare className="size-3.5 text-accent" />
                  Playground
                </div>
                <h1 className="text-[20px] font-semibold tracking-[-0.02em] text-fg">
                  {selected ? selected.label : "No model selected"}
                </h1>
                {models.isError ? (
                  <p className="text-[13px] leading-relaxed text-bad">
                    Couldn&rsquo;t load models: {errorMessage(models.error)}
                  </p>
                ) : !models.isPending && choices.length === 0 ? (
                  <p className="text-[13px] leading-relaxed text-muted">
                    No models are configured yet.{" "}
                    <Link to="/models" className="text-accent hover:underline">
                      Add a model
                    </Link>
                    {linking ? (
                      <>
                        {" "}
                        or link another computer in{" "}
                        <Link to="/network" className="text-accent hover:underline">
                          Network
                        </Link>
                      </>
                    ) : null}{" "}
                    to start chatting.
                  </p>
                ) : (
                  <p className="text-[13px] leading-relaxed text-muted">
                    Send a message below for multi-turn streaming chat with per-turn TTFT, generation speed, and model load telemetry.
                  </p>
                )}
              </div>
            </div>
          ) : (
            <div className="divide-y divide-line">
              {turns.map((turn, idx) => {
                const isEditing = editingTurnId === turn.id;
                const hasPrecedingUser =
                  turn.role === "assistant" && turns.slice(0, idx).some((t) => t.role === "user");
                return (
                  <article key={turn.id} className="py-4 first:pt-0 last:pb-2">
                    {turn.role === "user" ? (
                      <div>
                        <div className="mb-1.5 flex items-center justify-between gap-2">
                          <span className="font-mono text-[11px] font-medium uppercase tracking-wider text-faint">
                            User
                          </span>
                          <div className="flex shrink-0 items-center gap-1">
                            {!isEditing && canLoad ? (
                              <button
                                type="button"
                                disabled={streaming}
                                onClick={() => {
                                  setEditingTurnId(turn.id);
                                  setEditingText(turn.content);
                                }}
                                aria-label="Edit user message"
                                className="inline-flex min-h-8 items-center gap-1 rounded-[2px] px-2 py-1 font-mono text-[11px] text-faint transition-colors hover:bg-raised hover:text-fg disabled:pointer-events-none disabled:opacity-50 sm:min-h-0 sm:px-1.5 sm:py-0.5"
                              >
                                <Pencil className="size-3" />
                                Edit
                              </button>
                            ) : null}
                            <CopyButton text={turn.content} label="Copy user message" />
                          </div>
                        </div>
                        {isEditing ? (
                          <div className="space-y-2">
                            <Textarea
                              aria-label="Edit user message"
                              rows={3}
                              value={editingText}
                              onChange={(e) => setEditingText(e.target.value)}
                              autoFocus
                              className="resize-y text-base sm:text-[13.5px]"
                              onKeyDown={(e) => {
                                if (e.key === "Escape") {
                                  e.preventDefault();
                                  setEditingTurnId(null);
                                  setEditingText("");
                                } else if (
                                  e.key === "Enter" &&
                                  (e.metaKey || e.ctrlKey) &&
                                  !e.nativeEvent.isComposing
                                ) {
                                  e.preventDefault();
                                  void saveEditedTurn(turn.id);
                                }
                              }}
                            />
                            <div className="flex items-center gap-1.5">
                              <Button
                                size="sm"
                                variant="primary"
                                disabled={!editingText.trim() || !selected || streaming || !canLoad}
                                onClick={() => void saveEditedTurn(turn.id)}
                              >
                                Save & resend
                              </Button>
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() => {
                                  setEditingTurnId(null);
                                  setEditingText("");
                                }}
                              >
                                Cancel
                              </Button>
                            </div>
                          </div>
                        ) : (
                          <p className="text-[13.5px] leading-relaxed whitespace-pre-wrap text-fg">{turn.content}</p>
                        )}
                      </div>
                    ) : (
                      <div>
                        <div className="mb-1.5 flex items-center justify-between gap-2">
                          <div className="flex min-w-0 items-center gap-2">
                            <span className="font-mono text-[11px] font-medium uppercase tracking-wider text-accent">
                              Assistant
                            </span>
                            {turn.model ? (
                              <span className="truncate font-mono text-[11px] text-faint">{turn.model}</span>
                            ) : null}
                          </div>
                          <div className="flex shrink-0 items-center gap-1">
                            {!turn.streaming && hasPrecedingUser && canLoad ? (
                              <button
                                type="button"
                                disabled={streaming || !selected}
                                onClick={() => void regenerateTurn(idx)}
                                aria-label="Regenerate response"
                                className="inline-flex min-h-8 items-center gap-1 rounded-[2px] px-2 py-1 font-mono text-[11px] text-faint transition-colors hover:bg-raised hover:text-fg disabled:pointer-events-none disabled:opacity-50 sm:min-h-0 sm:px-1.5 sm:py-0.5"
                              >
                                <RotateCcw className="size-3" />
                                Regenerate
                              </button>
                            ) : null}
                            <CopyButton text={turn.content} label="Copy assistant response" />
                          </div>
                        </div>

                        {turn.reasoning ? (
                          <details
                            open={turn.streaming && !turn.content}
                            className="mb-2.5 border-l-2 border-line pl-3 text-[12.5px] text-muted"
                          >
                            <summary className="cursor-pointer select-none font-mono text-[11.5px] font-medium text-muted hover:text-fg">
                              Thinking
                            </summary>
                            <p className="mt-1.5 whitespace-pre-wrap leading-relaxed">{turn.reasoning}</p>
                          </details>
                        ) : null}

                        {turn.content ? (
                          <AssistantBody text={turn.content} />
                        ) : turn.streaming ? (
                          <p className="text-[13px] text-muted">
                            {turn.phase === "loading"
                              ? "Loading model…"
                              : turn.reasoning
                                ? "Thinking…"
                                : "Generating…"}
                          </p>
                        ) : !turn.error ? (
                          <p className="text-[13px] text-muted">
                            {turn.reasoning
                              ? "Ran out of max tokens while thinking. Open “Thinking” above to inspect."
                              : "(empty reply)"}
                          </p>
                        ) : null}

                        {turn.error ? (
                          <div className="mt-2 rounded-[2px] border border-bad/30 bg-bad-soft px-3 py-2 text-[13px] text-bad">
                            {turn.error}
                          </div>
                        ) : null}

                        <TelemetryStrip stats={turn.stats} streaming={turn.streaming} />
                      </div>
                    )}
                  </article>
                );
              })}
              <div ref={bottomRef} />
            </div>
          )}
        </div>

        {/* Bottom composer */}
        <div className="shrink-0 border-t border-line pt-3">
          {!canLoad ? (
            <p className="mb-2 text-[12px] text-muted">
              Read-only access: <span className="font-mono">models.load</span> is required to send prompts.
            </p>
          ) : null}
          <div className="flex items-end gap-2">
            <Textarea
              ref={composerRef}
              aria-label="Message"
              rows={2}
              value={input}
              onChange={(e) => setInput(e.target.value)}
              disabled={!canLoad || choices.length === 0}
              placeholder={selected ? `Message ${selected.label}…` : "Select a model to start…"}
              className="min-h-16 resize-y text-base sm:text-[13.5px]"
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  void sendMessage();
                }
              }}
            />
            <div className="flex shrink-0 flex-col gap-1.5">
              {streaming ? (
                <Button variant="outline" onClick={stopGeneration} aria-label="Stop generation">
                  <Square />
                  Stop
                </Button>
              ) : (
                <Button
                  variant="primary"
                  disabled={!selected || !input.trim() || !canLoad}
                  onClick={() => void sendMessage()}
                >
                  <Send />
                  Send
                </Button>
              )}
            </div>
          </div>
          <div className="mt-1.5 flex items-center justify-between text-[11.5px] text-faint">
            <span className="hidden sm:inline">Enter to send · Shift+Enter for newline</span>
            {turns.length > 0 ? (
              <span className="ml-auto font-mono tabular sm:ml-0">
                {Math.ceil(turns.length / 2)} {Math.ceil(turns.length / 2) === 1 ? "turn" : "turns"}
              </span>
            ) : null}
          </div>
        </div>
      </div>

      {/* Collapsible Parameters rail (desktop) */}
      {showParams && isDesktop ? (
        <aside
          aria-label="Parameters"
          className="hidden shrink-0 flex-col gap-4 border-line lg:flex lg:w-64 lg:overflow-y-auto lg:border-l lg:pr-1 lg:pl-5"
        >
          <div className="font-mono text-[11px] font-medium uppercase tracking-wider text-faint">
            Parameters
          </div>
          {paramsFields}
        </aside>
      ) : null}

      {/* Parameters dialog (mobile / < lg) */}
      <Dialog
        open={!isDesktop && showParams}
        onOpenChange={(open) => {
          paramsTouchedRef.current = true;
          setShowParams(open);
        }}
      >
        <DialogContent title="Parameters">{paramsFields}</DialogContent>
      </Dialog>
    </div>
  );
}
