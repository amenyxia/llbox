package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"
)

// ServerOptions tunes NewServer. Zero timeouts mean none, which long-lived
// streams (SSE, websockets, model downloads) require.
type ServerOptions struct{ ReadTimeout, WriteTimeout time.Duration }

// NewServer returns an http.Server with slowloris-resistant defaults.
func NewServer(addr string, h http.Handler, o ServerOptions) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       o.ReadTimeout,
		WriteTimeout:      o.WriteTimeout,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// WriteJSON writes v as a JSON response with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		b = []byte(`{"error":{"code":"internal","message":"encoding response failed"}}`)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(append(b, '\n'))
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError writes {"error":{"code":...,"message":...}}.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, errorBody{errorDetail{Code: code, Message: message}})
}

// DecodeJSON strictly decodes a JSON request body into dst: Content-Type must
// be application/json (415), the body at most maxBytes (413), with no unknown
// fields, no empty body and no trailing data (400). On failure it writes the
// error response itself and returns non-nil; callers just return.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		WriteError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return errors.New("httpx: unsupported media type")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	fail := func(err error) error {
		var mbe *http.MaxBytesError
		switch {
		case errors.As(err, &mbe):
			WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body too large")
		case errors.Is(err, io.EOF):
			WriteError(w, http.StatusBadRequest, "invalid_json", "request body is empty")
		default:
			WriteError(w, http.StatusBadRequest, "invalid_json", "invalid JSON: "+err.Error())
		}
		return err
	}
	if err := dec.Decode(dst); err != nil {
		return fail(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("unexpected data after JSON value")
		}
		var mbe *http.MaxBytesError
		if !errors.As(err, &mbe) {
			// Avoid echoing decoder internals for trailing junk.
			WriteError(w, http.StatusBadRequest, "invalid_json", "unexpected data after JSON value")
			return err
		}
		return fail(err)
	}
	return nil
}
