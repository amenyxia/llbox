import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Gauge, Send, Square, Timer } from "lucide-react";
import { api, errorMessage, seg, streamPost } from "@/lib/api";
import { formatDuration, formatNumber } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Badge, StatusDot } from "@/components/ui/badge";
import { ModelCostLine } from "./estimate-line";

export type PromptResult = {
  model: string;
  text: string;
  reasoning?: string;
  tokens_in: number;
  tokens_out: number;
  ttft_ms: number;
  duration_ms: number;
  prompt_per_sec?: number;
  gen_per_sec?: number;
  load_ms?: number;
  plan?: string;
};

/**
 * Send a prompt to a model (loading it if needed) and stream the reply live
 * with speed figures, or run a fixed benchmark prompt.
 */
export function PromptTester({ models, defaultModel, compact }: { models: string[]; defaultModel?: string; compact?: boolean }) {
  const [model, setModel] = useState(defaultModel ?? models[0] ?? "");
  const prevDefaultModelRef = useRef(defaultModel);
  useEffect(() => {
    const defaultChanged = prevDefaultModelRef.current !== defaultModel;
    prevDefaultModelRef.current = defaultModel;
    if (defaultChanged && defaultModel) {
      setModel(defaultModel);
      return;
    }
    setModel((curr) => {
      if (models.includes(curr)) return curr;
      return defaultModel ?? models[0] ?? "";
    });
  }, [defaultModel, models]);

  const [prompt, setPrompt] = useState("Write a haiku about a small server humming at night.");
  const [streaming, setStreaming] = useState(false);
  const [phase, setPhase] = useState<"" | "loading" | "generating">("");
  const [liveText, setLiveText] = useState("");
  const [liveReasoning, setLiveReasoning] = useState("");
  const [streamErr, setStreamErr] = useState("");
  const [streamResult, setStreamResult] = useState<PromptResult | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const qc = useQueryClient();

  useEffect(() => () => abortRef.current?.abort(), []);

  const bench = useMutation({
    mutationFn: () => api.post<PromptResult>(`/models/${seg(model)}/prompt`, { benchmark: true }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["costs"] }),
  });

  const startStream = async () => {
    if (!model || !prompt.trim() || streaming || bench.isPending) return;
    abortRef.current?.abort();
    const ac = new AbortController();
    abortRef.current = ac;
    setStreaming(true);
    setPhase("loading");
    setLiveText("");
    setLiveReasoning("");
    setStreamErr("");
    setStreamResult(null);
    bench.reset();

    try {
      await streamPost(
        `/models/${seg(model)}/prompt`,
        { prompt, max_tokens: 2048, stream: true },
        (ev, data) => {
          if (ev === "status" && data && typeof data === "object") {
            const p = (data as { phase?: string }).phase;
            if (p === "loading" || p === "generating") setPhase(p);
          } else if (ev === "delta" && data && typeof data === "object") {
            const d = data as { text?: string; reasoning?: string };
            if (d.text) setLiveText((t) => t + d.text);
            if (d.reasoning) setLiveReasoning((r) => r + d.reasoning);
          } else if (ev === "done" && data && typeof data === "object") {
            setStreamResult(data as PromptResult);
          } else if (ev === "error" && data && typeof data === "object") {
            setStreamErr((data as { message?: string }).message || "Prompt failed");
          }
        },
        ac.signal,
      );
    } catch (e) {
      if ((e as { name?: string })?.name !== "AbortError") {
        setStreamErr(errorMessage(e));
      }
    } finally {
      setStreaming(false);
      setPhase("");
      abortRef.current = null;
    }
  };

  const stopStream = () => {
    abortRef.current?.abort();
  };

  const isBench = bench.isSuccess || bench.isPending;
  const r = bench.data ?? streamResult;
  const shownText = r ? r.text : liveText;
  const shownReasoning = r ? r.reasoning ?? "" : liveReasoning;
  const errMsg = streamErr || (bench.isError ? errorMessage(bench.error) : "");
  const busy = streaming || bench.isPending;

  return (
    <div className="space-y-3">
      {models.length > 1 ? (
        <Select aria-label="Model" value={model} onChange={setModel} options={models.map((m) => ({ value: m, label: m }))} />
      ) : null}
      <Textarea
        aria-label="Test prompt"
        value={prompt}
        onChange={(e) => setPrompt(e.target.value)}
        rows={compact ? 2 : 3}
        placeholder="Ask something…"
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && model && prompt.trim() && !busy) {
            e.preventDefault();
            void startStream();
          }
        }}
      />
      <div className="flex flex-wrap items-center gap-2">
        {streaming ? (
          <Button variant="outline" size="sm" onClick={stopStream}>
            <Square /> Stop
          </Button>
        ) : (
          <Button variant="primary" size="sm" disabled={!model || !prompt.trim() || bench.isPending} onClick={() => void startStream()}>
            <Send /> Send
          </Button>
        )}
        <Button
          variant="outline"
          size="sm"
          disabled={!model || streaming}
          loading={bench.isPending}
          onClick={() => {
            setStreamErr("");
            setStreamResult(null);
            setLiveText("");
            setLiveReasoning("");
            bench.mutate();
          }}
        >
          <Gauge /> Benchmark
        </Button>
        {streaming ? (
          <span className="inline-flex items-center gap-1.5 text-xs text-muted">
            <StatusDot tone="accent" />
            {phase === "generating" ? "Streaming…" : "Loading the model if needed…"}
          </span>
        ) : bench.isPending ? (
          <span className="text-xs text-muted">Running speed benchmark…</span>
        ) : (
          <span className="hidden text-xs text-faint sm:inline">⌘/Ctrl + Enter to send</span>
        )}
      </div>
      {errMsg ? <p className="rounded-[3px] bg-bad-soft px-3 py-2 text-[13px] text-bad">{errMsg}</p> : null}
      {r || shownText || shownReasoning ? (
        <div className="space-y-2.5 rounded-[3px] border border-line bg-raised/50 p-3.5 animate-in">
          {r ? (
            <div className="flex flex-wrap gap-1.5">
              {r.gen_per_sec ? <Badge tone="accent">{formatNumber(r.gen_per_sec, 1)} tok/s generation</Badge> : null}
              {r.prompt_per_sec ? <Badge>{formatNumber(r.prompt_per_sec, 0)} tok/s prompt</Badge> : null}
              <Badge>
                <Timer /> first token {formatDuration(r.ttft_ms)}
              </Badge>
              <Badge>
                {r.tokens_in} in · {r.tokens_out} out
              </Badge>
              {r.load_ms ? <Badge tone="warn">loaded in {formatDuration(r.load_ms)}</Badge> : null}
            </div>
          ) : null}
          {shownReasoning ? (
            <details open={streaming && !shownText} className="text-[13px] text-muted">
              <summary className="cursor-pointer select-none font-medium">Thinking</summary>
              <p className="mt-1 whitespace-pre-wrap">{shownReasoning}</p>
            </details>
          ) : null}
          <p className="text-[13.5px] leading-relaxed whitespace-pre-wrap">
            {shownText ||
              (streaming ? (
                <span className="text-muted">…</span>
              ) : isBench ? (
                <span className="text-muted">A speed test stops after a short answer, so there may be no visible reply.</span>
              ) : shownReasoning ? (
                <span className="text-muted">The model used up its answer length while still thinking. Open “Thinking” to see how far it got.</span>
              ) : (
                <span className="text-muted">(empty reply)</span>
              ))}
          </p>
          {isBench && r?.model ? <ModelCostLine model={r.model} /> : null}
        </div>
      ) : null}
    </div>
  );
}
