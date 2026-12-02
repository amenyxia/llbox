package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/engine"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/loader"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/protocol"
	"github.com/amenyxia/llbox/internal/sched"
	"github.com/amenyxia/llbox/internal/usage"
)

// authKey resolves the caller's API key for a model route.
func (g *Gateway) authKey(w http.ResponseWriter, r *http.Request, proto string) (*auth.Principal, bool) {
	if p := forwarded(r.Context()); p != nil {
		httpx.SetActor(r, p.Kind, p.KeyID+p.AccountID, p.ActorName())
		return p, true
	}
	k := bearer(r)
	if k == "" {
		protocol.WriteError(w, proto, http.StatusUnauthorized, "authentication_error",
			"missing API key: send it as 'Authorization: Bearer <key>' or 'x-api-key: <key>'", 0)
		return nil, false
	}
	p, err := g.d.Auth.ResolveKey(r.Context(), k, clientIP(r))
	if err != nil {
		var le *auth.LockedError
		if errors.As(err, &le) {
			protocol.WriteError(w, proto, http.StatusTooManyRequests, "rate_limit_error", le.Error(), le.RetryAfter)
			return nil, false
		}
		if !errors.Is(err, auth.ErrInvalidCredentials) {
			g.log.Error("resolve key", "err", err)
			protocol.WriteError(w, proto, http.StatusInternalServerError, "api_error", "internal error", 0)
			return nil, false
		}
		protocol.WriteError(w, proto, http.StatusUnauthorized, "authentication_error", "invalid, expired or revoked API key", 0)
		return nil, false
	}
	httpx.SetActor(r, "key", p.KeyID, p.ActorName())
	return p, true
}

// modelAllowed reports whether the key may use model via proto.
func modelAllowed(p *auth.Principal, model, proto string) bool {
	if p.Grants == nil || !p.Grants.AllowsModel(model) {
		return false
	}
	if len(p.Grants.Protocols) == 0 {
		return true
	}
	for _, x := range p.Grants.Protocols {
		if x == proto {
			return true
		}
	}
	return false
}

func (g *Gateway) listModels(w http.ResponseWriter, r *http.Request, proto string, p *auth.Principal) {
	var out []protocol.ModelInfo
	seen := map[string]bool{}
	var list []ModelRoute
	if g.selfAllowed(p) {
		list = g.routes.get(r.Context()).Models
	}
	if g.d.Remote != nil && forwarded(r.Context()) == nil {
		list = append(list, g.d.Remote.Models(r.Context(), p)...)
	}
	for _, m := range list {
		if !seen[m.Model] && m.speaks(proto) && modelAllowed(p, m.Model, proto) {
			seen[m.Model] = true
			out = append(out, protocol.ModelInfo{ID: m.Model, OwnedBy: "llbox", Created: m.Created})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(protocol.ListModels(proto, out))
}

// serveModel handles /v1/… and /anthropic/….
func (g *Gateway) serveModel(w http.ResponseWriter, r *http.Request, proto string) {
	httpx.SetOp(r, "gateway."+proto, "")
	p, ok := g.authKey(w, r, proto)
	if !ok {
		return
	}
	if r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || r.URL.Path == "/anthropic/v1/models") {
		g.listModels(w, r, proto, p)
		return
	}
	if r.Method != http.MethodPost {
		protocol.WriteError(w, proto, http.StatusMethodNotAllowed, "invalid_request_error", "use POST", 0)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInferenceBody))
	if err != nil {
		protocol.WriteError(w, proto, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large", 0)
		return
	}
	route, err := protocol.Inspect(r.URL.Path, body)
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			protocol.WriteError(w, proto, pe.Status, pe.Type, pe.Message, 0)
			return
		}
		protocol.WriteError(w, proto, http.StatusBadRequest, "invalid_request_error", err.Error(), 0)
		return
	}
	ctx := r.Context()
	httpx.SetOp(r, "gateway."+proto, route.Model)
	// Unknown and forbidden models get the same answer, so keys can't probe
	// which models exist.
	mr, ok := g.routes.model(ctx, route.Model)
	ok = ok && g.selfAllowed(p) // a key limited to other nodes can't use this one
	if g.d.Remote != nil && forwarded(ctx) == nil && modelAllowed(p, route.Model, proto) {
		if node := g.d.Remote.PickModel(ctx, p, route.Model, proto, ok && mr.speaks(proto)); node != "" {
			if wr, ok := g.workerNode(node); ok {
				g.forwardModelToWorker(w, r, wr, node, proto, route, body, p)
				return
			}
			g.d.Remote.Forward(w, r, node, r.URL.Path, body, p)
			return
		}
	}
	if !ok || !modelAllowed(p, route.Model, proto) {
		protocol.WriteError(w, proto, http.StatusNotFound, "not_found_error",
			fmt.Sprintf("model %q not found (or this key may not use it)", route.Model), 0)
		return
	}
	if !mr.speaks(proto) {
		protocol.WriteError(w, proto, http.StatusNotFound, "not_found_error",
			fmt.Sprintf("model %q doesn't speak the %s protocol; try %s", route.Model, proto, strings.Join(mr.Protocols, " or ")), 0)
		return
	}

	adm, ok := g.admit(w, r, proto, p.KeyID, route.Model)
	if !ok {
		return
	}
	finishOnce := sync.Once{}
	var release func()
	finish := func(status int, st protocol.Stats) {
		finishOnce.Do(func() {
			units := usage.Units{usage.UnitTokensIn: float64(st.TokensIn), usage.UnitTokensOut: float64(st.TokensOut)}
			adm.Done(units, g.cost(route.Model, units))
			g.metrics.Record(route.Model, status, st)
			if release != nil {
				release()
			}
		})
	}

	x, err := g.d.Runtime.EnsureModel(ctx, mr.Model)
	if err != nil {
		finish(http.StatusServiceUnavailable, protocol.Stats{Error: err.Error()})
		g.writeLoadErr(w, proto, err)
		return
	}
	release = g.flight.begin(x.ID)
	g.d.Runtime.Touch(x.ID)

	start := time.Now()
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "127.0.0.1:" + strconv.Itoa(x.Port)
			pr.Out.URL.Path = route.Path
			pr.Out.URL.RawPath = ""
			pr.Out.Host = pr.Out.URL.Host
			stripCredentials(pr.Out.Header, true)
			pr.Out.Body = io.NopCloser(bytes.NewReader(route.Body))
			pr.Out.ContentLength = int64(len(route.Body))
			pr.Out.Header.Set("Content-Length", strconv.Itoa(len(route.Body)))
			pr.Out.GetBody = nil
		},
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			status := res.StatusCode
			if x.Model != nil {
				if pairs := scrubPairs(x.Model.Path, x.Model.ID); pairs != nil {
					res.Body = newScrubber(res.Body, pairs)
					res.ContentLength = -1
					res.Header.Del("Content-Length")
				}
			}
			res.Body = protocol.Tap(proto, route.Stream, status, res.Body, start, func(st protocol.Stats) {
				finish(status, st)
				g.d.Runtime.Touch(x.ID)
			})
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			finish(http.StatusBadGateway, protocol.Stats{Error: err.Error(), Duration: time.Since(start)})
			if errors.Is(err, context.Canceled) {
				return // the client went away
			}
			g.log.Warn("upstream error", "model", route.Model, "err", err)
			protocol.WriteError(w, proto, http.StatusBadGateway, "api_error", "the model server failed to answer; it may have crashed — check its logs", 0)
		},
		ErrorLog: nil,
	}
	rp.ServeHTTP(w, r)
}

// forwardModelToWorker serves a model request on a worker. The worker has no
// keys, so this node applies the key's limits, forwards, and records the usage
// from the worker's answer the same way it does for a model served here.
func (g *Gateway) forwardModelToWorker(w http.ResponseWriter, r *http.Request, wr WorkerRemote, node, proto string, route *protocol.Route, body []byte, p *auth.Principal) {
	adm, ok := g.admit(w, r, proto, p.KeyID, route.Model)
	if !ok {
		return
	}
	finishOnce := sync.Once{}
	finish := func(status int, st protocol.Stats) {
		finishOnce.Do(func() {
			units := usage.Units{usage.UnitTokensIn: float64(st.TokensIn), usage.UnitTokensOut: float64(st.TokensOut)}
			adm.Done(units, g.cost(route.Model, units))
			g.metrics.Record(route.Model, status, st)
		})
	}
	start := time.Now()
	wr.ForwardWith(w, r, node, r.URL.Path, body, p, func(res *http.Response) error {
		status := res.StatusCode
		res.Body = protocol.Tap(proto, route.Stream, status, res.Body, start, func(st protocol.Stats) { finish(status, st) })
		return nil
	})
	// No answer (the worker was unreachable): release the admission anyway.
	finish(http.StatusBadGateway, protocol.Stats{Error: "worker unreachable", Duration: time.Since(start)})
}

// admit applies the key's limits; on refusal it writes a protocol-shaped 429.
func (g *Gateway) admit(w http.ResponseWriter, r *http.Request, proto, keyID, target string) (*usage.Admission, bool) {
	if g.asWorker(r.Context()) {
		return nil, true // the member counted and limited this request; (*Admission).Done on nil is a no-op
	}
	if g.d.Meter == nil {
		return &usage.Admission{}, true
	}
	adm, err := g.d.Meter.Admit(r.Context(), keyID, target)
	if err != nil {
		var le *usage.LimitError
		if errors.As(err, &le) {
			var wait time.Duration
			if !le.Reset.IsZero() {
				wait = time.Until(le.Reset)
			}
			writeProtoOrPlain(w, proto, http.StatusTooManyRequests, "rate_limit_error", le.Message, wait)
			return nil, false
		}
		g.log.Error("admit", "err", err)
		writeProtoOrPlain(w, proto, http.StatusInternalServerError, "api_error", "internal error", 0)
		return nil, false
	}
	for _, warn := range adm.Warnings {
		w.Header().Add("X-Llbox-Warning", warn)
	}
	return adm, true
}

func (g *Gateway) cost(target string, u usage.Units) float64 {
	if g.d.Pricing == nil {
		return 0
	}
	return g.d.Pricing().Cost(target, u)
}

func writeProtoOrPlain(w http.ResponseWriter, proto string, status int, typ, msg string, retry time.Duration) {
	if proto == "" {
		if retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds()+0.999)))
		}
		httpx.WriteError(w, status, typ, msg)
		return
	}
	protocol.WriteError(w, proto, status, typ, msg, retry)
}

func (g *Gateway) writeLoadErr(w http.ResponseWriter, proto string, err error) {
	var ve *models.ValidationError
	switch {
	case errors.Is(err, sched.ErrWontFit):
		writeProtoOrPlain(w, proto, http.StatusServiceUnavailable, "overloaded_error", "this node doesn't have enough free memory to load it right now", 30*time.Second)
	case errors.Is(err, sched.ErrFailed):
		writeProtoOrPlain(w, proto, http.StatusServiceUnavailable, "overloaded_error", "it failed to start: "+err.Error(), 0)
	case errors.Is(err, engine.ErrNotReady):
		writeProtoOrPlain(w, proto, http.StatusServiceUnavailable, "overloaded_error", "its engine isn't installed and ready", 0)
	case errors.Is(err, context.Canceled):
	case errors.Is(err, context.DeadlineExceeded):
		writeProtoOrPlain(w, proto, http.StatusGatewayTimeout, "overloaded_error", "timed out while loading", 0)
	case errors.Is(err, loader.ErrNotDownloaded):
		writeProtoOrPlain(w, proto, http.StatusServiceUnavailable, "overloaded_error", "this model's files aren't downloaded on this computer yet; download it from its page in llbox", 0)
	case errors.As(err, &ve):
		writeProtoOrPlain(w, proto, http.StatusInternalServerError, "api_error", "it is misconfigured: "+err.Error(), 0)
	default:
		g.log.Error("load for request", "err", err)
		writeProtoOrPlain(w, proto, http.StatusInternalServerError, "api_error", "internal error while loading", 0)
	}
}

// stripCredentials removes llbox's credentials before forwarding: auth
// headers carrying llbox keys (all of them for model routes) and llbox's
// cookies.
func stripCredentials(h http.Header, all bool) {
	if all {
		h.Del("Authorization")
		h.Del("X-Api-Key")
	} else {
		if v := h.Get("Authorization"); strings.Contains(v, "llb_") {
			h.Del("Authorization")
		}
		if v := h.Get("X-Api-Key"); strings.HasPrefix(v, "llb_") {
			h.Del("X-Api-Key")
		}
	}
	cookies := h.Values("Cookie")
	if len(cookies) == 0 {
		return
	}
	h.Del("Cookie")
	var keep []string
	for _, line := range cookies {
		for _, c := range strings.Split(line, ";") {
			c = strings.TrimSpace(c)
			name, _, _ := strings.Cut(c, "=")
			if c == "" || strings.HasPrefix(name, "llbox_") {
				continue
			}
			keep = append(keep, c)
		}
	}
	if len(keep) > 0 && !all {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
}
