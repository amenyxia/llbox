package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/protocol"
	"github.com/amenyxia/llbox/internal/usage"
)

// loopbackClient talks directly to local 127.0.0.1 engine servers without
// honoring HTTP_PROXY environment variables.
var loopbackClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	},
}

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

type promptMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func buildPromptMessages(system, prompt string, messages []promptMessage) []promptMessage {
	if len(messages) > 0 {
		out := make([]promptMessage, 0, len(messages)+1)
		if system != "" && !strings.EqualFold(strings.TrimSpace(messages[0].Role), "system") {
			out = append(out, promptMessage{Role: "system", Content: system})
		}
		out = append(out, messages...)
		return out
	}
	out := make([]promptMessage, 0, 2)
	if system != "" {
		out = append(out, promptMessage{Role: "system", Content: system})
	}
	out = append(out, promptMessage{Role: "user", Content: prompt})
	return out
}

type promptSampling struct {
	MaxTokens   int
	Temperature *float64
	TopP        *float64
	MinP        *float64
	Seed        *int64
	Stop        []string
}

func (s promptSampling) applyTo(body map[string]any) {
	if s.Temperature != nil {
		body["temperature"] = *s.Temperature
	}
	if s.TopP != nil {
		body["top_p"] = *s.TopP
	}
	if s.MinP != nil {
		body["min_p"] = *s.MinP
	}
	if s.Seed != nil {
		body["seed"] = *s.Seed
	}
	if len(s.Stop) > 0 {
		body["stop"] = s.Stop
	}
}

// runPrompt loads a model and sends one chat request straight to it.
func (a *API) runPrompt(ctx context.Context, modelID string, msgs []promptMessage, sampling promptSampling) (*promptResult, error) {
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
	body := map[string]any{"model": modelID, "messages": msgs, "max_tokens": sampling.MaxTokens, "stream": false}
	sampling.applyTo(body)
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(x.Port)+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := loopbackClient.Do(req)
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

func (a *API) promptModel(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	modelID := r.PathValue("id")
	if p != nil && p.Kind == "key" {
		if p.Grants == nil || !p.Grants.AllowsModel(modelID) {
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "this key may not use that model")
			return
		}
	}
	var in struct {
		Prompt      string          `json:"prompt"`
		System      string          `json:"system"`
		Messages    []promptMessage `json:"messages"`
		MaxTokens   int             `json:"max_tokens"`
		Temperature *float64        `json:"temperature"`
		TopP        *float64        `json:"top_p,omitempty"`
		MinP        *float64        `json:"min_p,omitempty"`
		Seed        *int64          `json:"seed,omitempty"`
		Stop        []string        `json:"stop,omitempty"`
		Benchmark   bool            `json:"benchmark"` // use the fixed benchmark prompt
		Stream      bool            `json:"stream"`    // stream tokens over SSE
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if in.Benchmark {
		in.Prompt, in.System, in.Messages = benchPrompt, "", nil
		in.Stream = false
		if in.MaxTokens == 0 {
			in.MaxTokens = 128
		}
	}
	if len(in.Messages) == 0 && in.Prompt == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", "prompt is required")
		return
	}
	if in.MaxTokens <= 0 {
		in.MaxTokens = 256
	}
	if in.MaxTokens > 32768 {
		in.MaxTokens = 32768
	}
	var adm *usage.Admission
	if p != nil && p.Kind == "key" && a.d.Meter != nil {
		var err error
		adm, err = a.d.Meter.Admit(r.Context(), p.KeyID, modelID)
		if err != nil {
			var le *usage.LimitError
			if errors.As(err, &le) {
				if !le.Reset.IsZero() {
					secs := int(time.Until(le.Reset).Seconds() + 0.999)
					if secs > 0 {
						w.Header().Set("Retry-After", strconv.Itoa(secs))
					}
				}
				httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", le.Message)
				return
			}
			a.log.Error("prompt admit", "err", err)
			httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
			return
		}
	}
	recorded := false
	finishUsage := func(tokensIn, tokensOut int64) {
		if adm == nil || recorded {
			return
		}
		u := usage.Units{
			usage.UnitRequests:  1,
			usage.UnitTokensIn:  float64(tokensIn),
			usage.UnitTokensOut: float64(tokensOut),
		}
		var cost float64
		if a.d.Pricing != nil {
			selfID := ""
			if a.d.Self != nil {
				if ids := a.d.Self(); len(ids) > 1 {
					selfID = ids[1]
				} else if len(ids) == 1 {
					selfID = ids[0]
				}
			}
			cost = a.d.Pricing().Cost(selfID, modelID, u)
		}
		adm.Done(u, cost)
		recorded = true
	}
	defer func() {
		if adm != nil && !recorded {
			adm.Done(usage.Units{usage.UnitRequests: 1}, 0)
		}
	}()
	sampling := promptSampling{
		MaxTokens:   in.MaxTokens,
		Temperature: in.Temperature,
		TopP:        in.TopP,
		MinP:        in.MinP,
		Seed:        in.Seed,
		Stop:        in.Stop,
	}
	msgs := buildPromptMessages(in.System, in.Prompt, in.Messages)
	ctx, cancel := context.WithTimeout(r.Context(), loadTimeout)
	defer cancel()
	if in.Stream {
		a.streamPrompt(ctx, w, modelID, msgs, sampling, finishUsage)
		return
	}
	extendWrite(w, loadTimeout)
	res, err := a.runPrompt(ctx, modelID, msgs, sampling)
	if err != nil {
		a.writePromptErr(w, err)
		return
	}
	finishUsage(res.TokensIn, res.TokensOut)
	if in.Benchmark && a.d.Costs != nil {
		// Remembered per model for this computer: the estimate's fallback
		// when real traffic hasn't measured the speed yet.
		_ = a.d.Costs.SaveBenchmark(r.Context(), res.Model, costs.Benchmark{
			PP: res.PromptPerSec, TG: res.GenPerSec, TokensIn: res.TokensIn, TokensOut: res.TokensOut})
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func writeSSE(w http.ResponseWriter, fl http.Flusher, event string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	if fl != nil {
		fl.Flush()
	}
}

func (a *API) streamPrompt(ctx context.Context, w http.ResponseWriter, modelID string, msgs []promptMessage, sampling promptSampling, finishUsage func(in, out int64)) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)

	writeSSE(w, fl, "status", map[string]any{"phase": "loading"})
	job, err := a.d.Loader.PrepareModel(ctx, modelID, loader.Options{Download: true})
	if err != nil {
		writeSSE(w, fl, "error", map[string]string{"message": err.Error()})
		return
	}
	t0 := time.Now()
	plan, x, err := a.d.Loader.Ensure(ctx, job)
	if err != nil {
		writeSSE(w, fl, "error", map[string]string{"message": err.Error()})
		return
	}
	res := &promptResult{Model: modelID}
	if !plan.Loaded {
		res.LoadMS, res.Plan = time.Since(t0).Milliseconds(), plan.Summary
	}
	writeSSE(w, fl, "status", map[string]any{"phase": "generating", "load_ms": res.LoadMS, "plan": res.Plan})

	body := map[string]any{
		"model":          modelID,
		"messages":       msgs,
		"max_tokens":     sampling.MaxTokens,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	sampling.applyTo(body)
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(x.Port)+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		writeSSE(w, fl, "error", map[string]string{"message": err.Error()})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := loopbackClient.Do(req)
	if err != nil {
		writeSSE(w, fl, "error", map[string]string{"message": "the model server didn't answer: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = resp.Status
		}
		writeSSE(w, fl, "error", map[string]string{"message": "the model server refused the request: " + msg})
		return
	}

	var stats protocol.Stats
	tap := protocol.Tap(protocol.OpenAI, true, resp.StatusCode, resp.Body, start, func(s protocol.Stats) { stats = s })
	defer tap.Close()

	var textBuf, reasonBuf strings.Builder
	sc := bufio.NewScanner(tap)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		var dt, dr string
		for _, c := range chunk.Choices {
			dt += c.Delta.Content
			if c.Delta.ReasoningContent != "" {
				dr += c.Delta.ReasoningContent
			} else if c.Delta.Reasoning != "" {
				dr += c.Delta.Reasoning
			}
		}
		if dt != "" || dr != "" {
			textBuf.WriteString(dt)
			reasonBuf.WriteString(dr)
			writeSSE(w, fl, "delta", map[string]string{"text": dt, "reasoning": dr})
		}
	}
	_ = tap.Close()
	a.d.Loader.Touch(x.ID)
	res.Text, res.Reasoning = textBuf.String(), reasonBuf.String()
	res.TokensIn, res.TokensOut = stats.TokensIn, stats.TokensOut
	res.TTFTMS, res.DurationMS = stats.TTFT.Milliseconds(), stats.Duration.Milliseconds()
	res.PromptPerSec, res.GenPerSec = stats.PromptPerSec, stats.GenPerSec
	finishUsage(res.TokensIn, res.TokensOut)
	writeSSE(w, fl, "done", res)
}

func (a *API) writePromptErr(w http.ResponseWriter, err error) {
	switch {
	case isLoadErr(err):
		a.writeLoadErr(w, err, emptyPlan)
	default:
		a.writeModelsErr(w, err)
	}
}
