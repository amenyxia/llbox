import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Gauge, Send, Timer } from "lucide-react";
import { api, errorMessage, seg } from "@/lib/api";
import { formatDuration, formatNumber } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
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
 * Send a short prompt to a model (loading it if needed) and show the reply
 * with speed figures. Pass one model, or several to choose from.
 */
export function PromptTester({ models, defaultModel, compact }: { models: string[]; defaultModel?: string; compact?: boolean }) {
  const [model, setModel] = useState(defaultModel ?? models[0] ?? "");
  const [prompt, setPrompt] = useState("Write a haiku about a small server humming at night.");
  const qc = useQueryClient();
  const run = useMutation({
    mutationFn: (benchmark: boolean) =>
      api.post<PromptResult>(`/models/${seg(model)}/prompt`, benchmark ? { benchmark: true } : { prompt, max_tokens: 2048 }),
    // A benchmark is remembered per computer; cost estimates use it.
    onSuccess: (_, benchmark) => benchmark && qc.invalidateQueries({ queryKey: ["costs"] }),
  });
  const r = run.data;
  return (
    <div className="space-y-3">
      {models.length > 1 ? (
        <Select value={model} onChange={setModel} options={models.map((m) => ({ value: m, label: m }))} />
      ) : null}
      <Textarea
        value={prompt}
        onChange={(e) => setPrompt(e.target.value)}
        rows={compact ? 2 : 3}
        placeholder="Ask something…"
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && model) run.mutate(false);
        }}
      />
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="primary" size="sm" disabled={!model || !prompt.trim()} loading={run.isPending && run.variables === false} onClick={() => run.mutate(false)}>
          <Send /> Send
        </Button>
        <Button variant="outline" size="sm" disabled={!model} loading={run.isPending && run.variables === true} onClick={() => run.mutate(true)}>
          <Gauge /> Benchmark
        </Button>
        {run.isPending ? <span className="text-xs text-muted">Loading the model if needed…</span> : null}
      </div>
      {run.isError ? <p className="rounded-lg bg-bad-soft px-3 py-2 text-[13px] text-bad">{errorMessage(run.error)}</p> : null}
      {r ? (
        <div className="space-y-2.5 rounded-xl border border-line bg-raised/60 p-3 animate-in">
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
          {r.reasoning ? (
            <details className="text-[13px] text-muted">
              <summary className="cursor-pointer select-none">Thinking</summary>
              <p className="mt-1 whitespace-pre-wrap">{r.reasoning}</p>
            </details>
          ) : null}
          <p className="text-[13.5px] leading-relaxed whitespace-pre-wrap">
            {r.text ||
              (run.variables ? (
                <span className="text-muted">A speed test stops after a short answer, so there may be no visible reply.</span>
              ) : r.reasoning ? (
                <span className="text-muted">The model used up its answer length while still thinking. Open “Thinking” to see how far it got.</span>
              ) : (
                <span className="text-muted">(empty reply)</span>
              ))}
          </p>
          {run.variables && r.model ? <ModelCostLine model={r.model} /> : null}
        </div>
      ) : null}
    </div>
  );
}
