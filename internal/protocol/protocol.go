// Package protocol holds the gateway's protocol adapters: request inspection,
// native-shaped errors, model listings and a streaming response tap that
// extracts usage and timings. Everything here is pure (no I/O besides the
// streams it is handed) so it can be tested exhaustively.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Protocol names.
const (
	OpenAI    = "openai"
	Anthropic = "anthropic"
)

// CredentialHeaders lists request headers that may carry llbox credentials
// and must be stripped before a request is forwarded upstream. Cookie is
// listed for completeness; the gateway removes only llbox's own cookies.
var CredentialHeaders = []string{"Authorization", "X-Api-Key", "Cookie"}

const anthropicPrefix = "/anthropic"

// Route describes one inference request after inspection.
type Route struct {
	Protocol string // openai | anthropic
	Path     string // upstream path, e.g. "/v1/chat/completions"
	Model    string // routing key from the JSON body
	Stream   bool   // body "stream": true
	Body     []byte // possibly rewritten body to send upstream
}

// Error is a protocol-level client error.
type Error struct {
	Status        int
	Type, Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Status, e.Type, e.Message)
}

func badRequest(msg string) *Error {
	return &Error{Status: http.StatusBadRequest, Type: "invalid_request_error", Message: msg}
}

// Inspect parses a JSON inference request. See InspectRequest for requests
// that may carry a Content-Type such as multipart/form-data.
func Inspect(reqPath string, body []byte) (*Route, error) {
	return InspectRequest(reqPath, "", body)
}

// InspectRequest parses an inference request. reqPath is the gateway path
// (/v1/... for openai, /anthropic/v1/... for anthropic). Why it rewrites at
// all: OpenAI streams only carry token usage when the client asks for it, and
// metering needs it, so for streaming chat/completions we add
// stream_options.include_usage when the client did not say. For OpenAI
// multipart/form-data routes (such as /v1/audio/transcriptions), it parses a
// copy of body to extract "model" and optional "stream" while leaving body
// unchanged. Every other body is passed through byte-for-byte.
func InspectRequest(reqPath, contentType string, body []byte) (*Route, error) {
	r := &Route{Body: body}
	switch {
	case reqPath == anthropicPrefix+"/v1" || strings.HasPrefix(reqPath, anthropicPrefix+"/v1/"):
		r.Protocol = Anthropic
		r.Path = strings.TrimPrefix(reqPath, anthropicPrefix)
	case strings.HasPrefix(reqPath, "/v1/"):
		r.Protocol = OpenAI
		// Route /v1/tokenize and /v1/detokenize to llama-server's native endpoints.
		switch reqPath {
		case "/v1/tokenize":
			r.Path = "/tokenize"
		case "/v1/detokenize":
			r.Path = "/detokenize"
		default:
			r.Path = reqPath
		}
	default:
		return nil, &Error{Status: http.StatusNotFound, Type: "not_found_error", Message: "unknown path " + reqPath}
	}

	if r.Protocol == OpenAI && isMultipartContentType(contentType) {
		if err := inspectMultipart(r, contentType, body); err != nil {
			return nil, err
		}
		return r, nil
	}

	var req struct {
		Model         json.RawMessage `json:"model"`
		Stream        json.RawMessage `json:"stream"`
		StreamOptions json.RawMessage `json:"stream_options"`
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, badRequest("request body is empty")
	}
	if trimmed[0] != '{' {
		return nil, badRequest("request body must be a JSON object")
	}
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return nil, badRequest("invalid JSON body: " + err.Error())
	}
	if len(req.Model) > 0 && string(req.Model) != "null" {
		if err := json.Unmarshal(req.Model, &r.Model); err != nil {
			return nil, badRequest("\"model\" must be a string")
		}
	}
	if r.Model == "" {
		return nil, badRequest("missing required field \"model\"")
	}
	if len(req.Stream) > 0 && string(req.Stream) != "null" {
		if err := json.Unmarshal(req.Stream, &r.Stream); err != nil {
			return nil, badRequest("\"stream\" must be a boolean")
		}
	}

	if r.Protocol == OpenAI && r.Stream &&
		(r.Path == "/v1/chat/completions" || r.Path == "/v1/completions") {
		nb, err := addIncludeUsage(trimmed, req.StreamOptions)
		if err != nil {
			return nil, err
		}
		if nb != nil {
			r.Body = nb
		}
	}
	return r, nil
}

func isMultipartContentType(ct string) bool {
	ct = strings.TrimSpace(ct)
	const prefix = "multipart/form-data"
	if len(ct) < len(prefix) || !strings.EqualFold(ct[:len(prefix)], prefix) {
		return false
	}
	if len(ct) == len(prefix) {
		return true
	}
	next := ct[len(prefix)]
	return next == ';' || next == ' ' || next == '\t'
}

func inspectMultipart(r *Route, contentType string, body []byte) error {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" {
		return badRequest("invalid multipart Content-Type")
	}
	boundary := params["boundary"]
	if boundary == "" {
		return badRequest("missing multipart boundary")
	}
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return badRequest("invalid multipart body: " + err.Error())
		}
		name := part.FormName()
		if name != "model" && name != "stream" {
			_ = part.Close()
			continue
		}
		valBytes, err := io.ReadAll(io.LimitReader(part, 1<<16))
		_ = part.Close()
		if err != nil {
			return badRequest("invalid multipart field " + name)
		}
		val := strings.TrimSpace(string(valBytes))
		switch name {
		case "model":
			r.Model = val
		case "stream":
			if val != "" {
				b, err := strconv.ParseBool(val)
				if err != nil {
					return badRequest("\"stream\" must be a boolean")
				}
				r.Stream = b
			}
		}
	}
	if r.Model == "" {
		return badRequest("missing required field \"model\"")
	}
	return nil
}

// SetModelFor rewrites the request's model field for JSON or multipart/form-data
// bodies. For JSON, it delegates to SetModel.
func SetModelFor(contentType string, body []byte, model string) (out []byte, ok bool) {
	if isMultipartContentType(contentType) {
		return setMultipartModel(contentType, body, model)
	}
	return SetModel(body, model)
}

func setMultipartModel(contentType string, body []byte, model string) ([]byte, bool) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return body, false
	}
	boundary := params["boundary"]
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	var out bytes.Buffer
	mw := multipart.NewWriter(&out)
	if err := mw.SetBoundary(boundary); err != nil {
		return body, false
	}
	found := false
	for {
		part, err := mr.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return body, false
		}
		if part.FormName() == "model" {
			delete(part.Header, "Content-Transfer-Encoding")
		}
		pw, err := mw.CreatePart(part.Header)
		if err != nil {
			_ = part.Close()
			return body, false
		}
		if part.FormName() == "model" {
			_, err = pw.Write([]byte(model))
			found = true
		} else {
			_, err = io.Copy(pw, part)
		}
		_ = part.Close()
		if err != nil {
			return body, false
		}
	}
	if !found {
		return body, false
	}
	if err := mw.Close(); err != nil {
		return body, false
	}
	return out.Bytes(), true
}

// SetModel returns body with its top-level "model" set to model. ok is false
// when body isn't a JSON object.
func SetModel(body []byte, model string) (out []byte, ok bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil || top == nil {
		return body, false
	}
	top["model"], _ = json.Marshal(model)
	out, err := json.Marshal(top)
	if err != nil {
		return body, false
	}
	return out, true
}

// addIncludeUsage returns the rewritten body, or nil when nothing must change
// (the client already set include_usage, either value).
func addIncludeUsage(body, opts []byte) ([]byte, error) {
	o := bytes.TrimSpace(opts)
	if len(o) == 0 {
		// Splice before the final brace so the rest stays byte-identical.
		end := bytes.LastIndexByte(body, '}')
		if end < 0 {
			return nil, badRequest("invalid JSON body")
		}
		sep := ","
		if len(bytes.TrimSpace(body[1:end])) == 0 {
			sep = ""
		}
		out := make([]byte, 0, len(body)+48)
		out = append(out, body[:end]...)
		out = append(out, sep+`"stream_options":{"include_usage":true}`...)
		out = append(out, body[end:]...)
		return out, nil
	}
	if string(o) == "null" {
		// Replace the existing null key instead of appending a duplicate key.
		var top map[string]json.RawMessage
		if err := json.Unmarshal(body, &top); err != nil {
			return nil, badRequest("invalid JSON body")
		}
		top["stream_options"] = json.RawMessage(`{"include_usage":true}`)
		return json.Marshal(top)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(o, &m); err != nil {
		return nil, badRequest("\"stream_options\" must be an object")
	}
	if _, ok := m["include_usage"]; ok {
		return nil, nil
	}
	m["include_usage"] = json.RawMessage("true")
	newOpts, err := json.Marshal(m)
	if err != nil {
		return nil, badRequest("invalid stream_options")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, badRequest("invalid JSON body: " + err.Error())
	}
	top["stream_options"] = newOpts
	out, err := json.Marshal(top)
	if err != nil {
		return nil, badRequest("invalid JSON body")
	}
	return out, nil
}

// WriteError writes an error in the protocol's native shape so SDK clients
// parse it. For 429 it sets Retry-After (whole seconds, rounded up) when
// retryAfter > 0. An empty typ is derived from the status.
func WriteError(w http.ResponseWriter, protocol string, status int, typ, message string, retryAfter time.Duration) {
	if typ == "" {
		typ = typeForStatus(status)
	}
	var v any
	if protocol == Anthropic {
		v = map[string]any{
			"type":  "error",
			"error": map[string]any{"type": typ, "message": message},
		}
	} else {
		var code any
		switch status {
		case http.StatusTooManyRequests:
			code = "rate_limit_exceeded"
		case http.StatusUnauthorized:
			code = "invalid_api_key"
		}
		v = map[string]any{"error": map[string]any{"message": message, "type": typ, "code": code}}
	}
	b, _ := json.Marshal(v)
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if status == http.StatusTooManyRequests && retryAfter > 0 {
		secs := int64((retryAfter + time.Second - 1) / time.Second)
		h.Set("Retry-After", strconv.FormatInt(secs, 10))
	}
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func typeForStatus(status int) string {
	switch status {
	case 400, 413, 422:
		return "invalid_request_error"
	case 401:
		return "authentication_error"
	case 403:
		return "permission_error"
	case 404:
		return "not_found_error"
	case 429:
		return "rate_limit_error"
	case 503, 529:
		return "overloaded_error"
	}
	return "api_error"
}

// ModelInfo is one entry for model listings.
type ModelInfo struct {
	ID, OwnedBy string
	Created     time.Time
}

// ListModels renders GET /v1/models (openai) or GET /anthropic/v1/models
// (anthropic). An empty list renders "data":[] rather than null.
func ListModels(protocol string, models []ModelInfo) []byte {
	if protocol == Anthropic {
		data := make([]map[string]any, 0, len(models))
		for _, m := range models {
			data = append(data, map[string]any{
				"type": "model", "id": m.ID, "display_name": m.ID,
				"created_at": m.Created.UTC().Format(time.RFC3339),
			})
		}
		var first, last any
		if len(models) > 0 {
			first, last = models[0].ID, models[len(models)-1].ID
		}
		b, _ := json.Marshal(map[string]any{"data": data, "has_more": false, "first_id": first, "last_id": last})
		return b
	}
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		owner := m.OwnedBy
		if owner == "" {
			owner = "llbox"
		}
		var created int64
		if !m.Created.IsZero() {
			created = m.Created.Unix()
		}
		data = append(data, map[string]any{"id": m.ID, "object": "model", "created": created, "owned_by": owner})
	}
	b, _ := json.Marshal(map[string]any{"object": "list", "data": data})
	return b
}
