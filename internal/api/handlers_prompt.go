package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/protocol"
)

// benchPrompt is a fixed prompt long enough to measure prompt processing.
const benchPrompt = `Summarize the following in one sentence.

The history of computing is a story of abstraction layered on abstraction. ` +
	`Early machines were programmed by rewiring panels; then came stored programs, ` +
	`assemblers, compilers, operating systems, networks, and the web. Each layer hid ` +
	`the details beneath it so people could think about bigger problems. Today large ` +
	`language models add another layer: describing what you want in plain language. ` +
	`Like every layer before it, it trades some control and efficiency for reach, and ` +
	`its users still benefit from understanding what happens underneath.`

// promptResult is what the prompt tester shows.
type promptResult struct {
	Model        string  `json:"model"`
	Text         string  `json:"text"`
	Reasoning    string  `json:"reasoning,omitempty"`
	TokensIn     int64   `json:"tokens_in"`
	TokensOut    int64   `json:"tokens_out"`
	TTFTMS       int64   `json:"ttft_ms"`
	DurationMS   int64   `json:"duration_ms"`
	PromptPerSec float64 `json:"prompt_per_sec,omitempty"`
	GenPerSec    float64 `json:"gen_per_sec,omitempty"`
	LoadMS       int64   `json:"load_ms,omitempty"` // time spent loading first
	Plan         string  `json:"plan,omitempty"`
}

// runPrompt loads a model and sends one chat request straight to it.
func (a *API) runPrompt(ctx context.Context, modelID, system, prompt string, maxTokens int, temperature *float64) (*promptResult, error) {
	job, err := a.d.Loader.PrepareModel(ctx, modelID, loader.Options{Download: true})
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	plan, x, err := a.d.Loader.Ensure(ctx, job)
	if err != nil {
		return nil, err
	}
	res := &promptResult{Model: modelID}
	if !plan.Loaded {
		res.LoadMS, res.Plan = time.Since(t0).Milliseconds(), plan.Summary
	}
	msgs := []map[string]string{}
	if system != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": system})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": prompt})
	body := map[string]any{"model": modelID, "messages": msgs, "max_tokens": maxTokens, "stream": false}
	if temperature != nil {
		body["temperature"] = *temperature
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(x.Port)+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the model server didn't answer: %w", err)
	}
	var stats protocol.Stats
	tap := protocol.Tap(protocol.OpenAI, false, resp.StatusCode, resp.Body, start, func(s protocol.Stats) { stats = s })
	raw, err := io.ReadAll(io.LimitReader(tap, 8<<20))
	tap.Close()
	if err != nil {
		return nil, err
	}
	a.d.Loader.Touch(x.ID)
	if resp.StatusCode >= 300 {
		msg := stats.Error
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("the model server refused the request: %s", msg)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(raw, &out)
	if len(out.Choices) > 0 {
		res.Text, res.Reasoning = out.Choices[0].Message.Content, out.Choices[0].Message.ReasoningContent
	}
	res.TokensIn, res.TokensOut = stats.TokensIn, stats.TokensOut
	res.TTFTMS, res.DurationMS = stats.TTFT.Milliseconds(), stats.Duration.Milliseconds()
	res.PromptPerSec, res.GenPerSec = stats.PromptPerSec, stats.GenPerSec
	return res, nil
}

func (a *API) promptModel(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Prompt      string   `json:"prompt"`
		System      string   `json:"system"`
		MaxTokens   int      `json:"max_tokens"`
		Temperature *float64 `json:"temperature"`
		Benchmark   bool     `json:"benchmark"` // use the fixed benchmark prompt
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if in.Benchmark {
		in.Prompt, in.System = benchPrompt, ""
		if in.MaxTokens == 0 {
			in.MaxTokens = 128
		}
	}
	if in.Prompt == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "prompt is required")
		return
	}
	if in.MaxTokens <= 0 {
		in.MaxTokens = 256
	}
	if in.MaxTokens > 4096 {
		in.MaxTokens = 4096
	}
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	extendWrite(w, loadTimeout)
	res, err := a.runPrompt(ctx, r.PathValue("id"), in.System, in.Prompt, in.MaxTokens, in.Temperature)
	if err != nil {
		a.writePromptErr(w, err)
		return
	}
	if in.Benchmark && a.d.Costs != nil {
		// Remembered per model for this computer: the estimate's fallback
		// when real traffic hasn't measured the speed yet.
		_ = a.d.Costs.SaveBenchmark(r.Context(), res.Model, costs.Benchmark{
			PP: res.PromptPerSec, TG: res.GenPerSec, TokensIn: res.TokensIn, TokensOut: res.TokensOut})
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (a *API) writePromptErr(w http.ResponseWriter, err error) {
	switch {
	case isLoadErr(err):
		a.writeLoadErr(w, err, emptyPlan)
	default:
		a.writeModelsErr(w, err)
	}
}
