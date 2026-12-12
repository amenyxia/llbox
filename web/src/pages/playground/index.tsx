import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Check, Copy, Loader2, MessageSquare, RotateCcw, Send, SlidersHorizontal, Square } from "lucide-react";
import { api, errorMessage, seg, streamPost } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useManaged } from "@/lib/managed";
import { isLive, useInstances, useModels } from "@/lib/queries";
import { cn, copyText, formatDuration, formatNumber } from "@/lib/utils";
import { StatusDot } from "@/components/ui/badge";
import { Button, buttonClass } from "@/components/ui/button";
import { Field, Input, Textarea } from "@/components/ui/input";
import { Select, type Option } from "@/components/ui/select";
import type { PromptResult } from "@/components/prompt-tester";
import { Markdown } from "@/pages/engines/render";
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
    label: "Explain quantization",
    prompt: "Explain GGUF quantization levels (Q4_K_M vs Q8_0) concisely with practical tradeoffs.",
  },
  {
    label: "Write a Go test",
    prompt: "Write a clean table-driven Go unit test for an HTTP health handler using net/http/httptest.",
  },
  {
    label: "Reduce TTFT",
    prompt: "What causes high time-to-first-token (TTFT) in local LLM inference, and how can I lower it?",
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
          className="inline-flex items-center gap-1 rounded-[2px] px-1.5 py-0.5 font-mono text-[11px] text-muted transition-colors hover:bg-raised hover:text-fg"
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
      className="inline-flex items-center gap-1 rounded-[2px] px-1.5 py-0.5 font-mono text-[11px] text-faint transition-colors hover:bg-raised hover:text-fg"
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

export function PlaygroundPage() {
  const canRead = useCan("models.read");
  const canLoad = useCan("models.load");
  const canSystem = useCan("system.read");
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

  const [selectedKey, setSelectedKey] = useState("");
  const selected = useMemo(
    () => choices.find((c) => c.key === selectedKey) ?? null,
    [choices, selectedKey],
  );

  useEffect(() => {
    if (!choices.length) {
      if (selectedKey) setSelectedKey("");
      return;
    }
    if (!choices.some((c) => c.key === selectedKey)) {
      const preferred = choices.find((c) => c.loaded) ?? choices[0];
      setSelectedKey(preferred.key);
    }
  }, [choices, selectedKey]);

  const [turns, setTurns] = useState<ChatTurn[]>([]);
  const [input, setInput] = useState("");
  const [systemPrompt, setSystemPrompt] = useState("");
  const [temperature, setTemperature] = useState("0.7");
  const [maxTokens, setMaxTokens] = useState("1024");
  const [showParams, setShowParams] = useState(true);

  const [streaming, setStreaming] = useState(false);
  const [phase, setPhase] = useState<"" | "loading" | "generating">("");
  const [liveLoadMs, setLiveLoadMs] = useState<number | undefined>(undefined);

  const abortRef = useRef<AbortController | null>(null);
  const bottomRef = useRef<HTMLDivElement | null>(null);
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const nextIdRef = useRef(1);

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
    setPhase("");
    setLiveLoadMs(undefined);
    composerRef.current?.focus();
  };

  const sendMessage = async (overrideText?: string) => {
    const raw = overrideText ?? input;
    const text = raw.trim();
    if (!text || !selected || streaming || !canLoad) return;

    abortRef.current?.abort();
    const ac = new AbortController();
    abortRef.current = ac;

    const userId = `u-${nextIdRef.current++}`;
    const assistantId = `a-${nextIdRef.current++}`;
    const userTurn: ChatTurn = { id: userId, role: "user", content: text };
    const assistantTurn: ChatTurn = {
      id: assistantId,
      role: "assistant",
      content: "",
      model: selected.label,
      streaming: true,
      phase: "loading",
    };

    const historyMessages = [...turns, userTurn]
      .filter((t) => t.content.trim() !== "")
      .map((t) => ({ role: t.role, content: t.content }));

    if (overrideText === undefined) setInput("");
    setTurns((prev) => [...prev, userTurn, assistantTurn]);
    setStreaming(true);
    setPhase("loading");
    setLiveLoadMs(undefined);

    const parsedTemp = Number(temperature);
    const clampedTemp = Number.isFinite(parsedTemp) ? clamp(parsedTemp, 0, 2) : 0.7;
    const parsedMax = Number(maxTokens);
    const clampedMax = Number.isFinite(parsedMax) ? Math.round(clamp(parsedMax, 64, 4096)) : 1024;

    const reqStart = performance.now();
    let genStart = reqStart;
    let recordedTTFT = false;

    try {
      await streamPost(
        selected.endpoint,
        {
          messages: historyMessages,
          system: systemPrompt.trim(),
          temperature: clampedTemp,
          max_tokens: clampedMax,
          stream: true,
        },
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

  if (!canRead) {
    return (
      <div className="py-12 text-center">
        <p className="text-[14px] font-medium text-fg">Playground unavailable</p>
        <p className="mt-1 text-[13px] text-muted">Your account needs the models.read permission to list and prompt models.</p>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6 lg:h-[calc(100dvh-7rem)] lg:min-h-[480px] lg:flex-row">
      {/* Main conversation area */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {/* Top bar */}
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-line pb-3">
          <div className="flex min-w-0 flex-wrap items-center gap-3">
            <div className="w-60 sm:w-72">
              <Select
                aria-label="Model"
                value={selected?.key}
                onChange={setSelectedKey}
                options={selectOptions}
                disabled={streaming || choices.length === 0}
                placeholder={models.isPending ? "Loading models…" : "No models available"}
              />
            </div>
            {streaming ? (
              <span className="inline-flex items-center gap-1.5 font-mono text-[12px] text-muted tabular">
                <Loader2 className="size-3.5 animate-spin text-accent" />
                {phase === "generating" ? "Generating" : "Loading model"}
                {liveLoadMs ? ` · loaded in ${formatDuration(liveLoadMs)}` : ""}
              </span>
            ) : selected ? (
              <span className="inline-flex items-center gap-1.5 text-[12px] text-muted">
                <StatusDot tone={selected.loaded ? "ok" : "neutral"} />
                {selected.loaded ? "Ready" : "Loads on send"}
              </span>
            ) : null}
          </div>

          <div className="flex items-center gap-1.5">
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
              onClick={() => setShowParams((v) => !v)}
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
                  Chat Playground
                </div>
                <h1 className="text-[20px] font-semibold tracking-[-0.02em] text-fg">
                  {selected ? selected.label : "No model selected"}
                </h1>
                {!models.isPending && choices.length === 0 ? (
                  <p className="text-[13px] leading-relaxed text-muted">
                    No models are configured yet.{" "}
                    <Link to="/models" className="text-accent hover:underline">
                      Add a model
                    </Link>{" "}
                    or link another computer in{" "}
                    <Link to="/network" className="text-accent hover:underline">
                      Network
                    </Link>{" "}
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
              {turns.map((turn) => (
                <article key={turn.id} className="py-4 first:pt-0 last:pb-2">
                  {turn.role === "user" ? (
                    <div>
                      <div className="mb-1.5 flex items-center justify-between gap-2">
                        <span className="font-mono text-[11px] font-medium uppercase tracking-wider text-faint">
                          User
                        </span>
                        <CopyButton text={turn.content} label="Copy user message" />
                      </div>
                      <p className="text-[13.5px] leading-relaxed whitespace-pre-wrap text-fg">{turn.content}</p>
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
                        <CopyButton text={turn.content} label="Copy assistant response" />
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
              ))}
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
              className="min-h-16 resize-y text-[13.5px]"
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
            <span>Enter to send · Shift+Enter for newline</span>
            {turns.length > 0 ? (
              <span className="font-mono tabular">
                {Math.ceil(turns.length / 2)} {Math.ceil(turns.length / 2) === 1 ? "turn" : "turns"}
              </span>
            ) : null}
          </div>
        </div>
      </div>

      {/* Collapsible Parameters rail */}
      {showParams ? (
        <aside
          aria-label="Parameters"
          className={cn(
            "flex shrink-0 flex-col gap-4 border-line",
            "border-t pt-4 lg:w-64 lg:border-t-0 lg:border-l lg:pt-0 lg:pl-5",
          )}
        >
          <div className="font-mono text-[11px] font-medium uppercase tracking-wider text-faint">
            Parameters
          </div>

          <Field label="System prompt" htmlFor="pg-system">
            <Textarea
              id="pg-system"
              rows={4}
              value={systemPrompt}
              onChange={(e) => setSystemPrompt(e.target.value)}
              placeholder="Optional instructions for the model…"
              className="text-[13px]"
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
                setTemperature(Number.isFinite(n) ? clamp(n, 0, 2).toString() : "0.7");
              }}
              className="font-mono text-[13px] tabular"
            />
          </Field>

          <Field
            label="Max tokens"
            htmlFor="pg-max-tokens"
            aside={<span className="font-mono text-[11.5px] text-muted tabular">64 – 4096</span>}
          >
            <Input
              id="pg-max-tokens"
              type="number"
              min={64}
              max={4096}
              step={64}
              value={maxTokens}
              onChange={(e) => setMaxTokens(e.target.value)}
              onBlur={() => {
                const n = Number(maxTokens);
                setMaxTokens(Number.isFinite(n) ? String(Math.round(clamp(n, 64, 4096))) : "1024");
              }}
              className="font-mono text-[13px] tabular"
            />
          </Field>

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
        </aside>
      ) : null}
    </div>
  );
}
