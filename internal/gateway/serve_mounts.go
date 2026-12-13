package gateway

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/expr"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/protocol"
	"github.com/amenyxia/llbox/internal/usage"
)

// cookieName is the gateway session cookie for a mount.
func cookieName(mount string) string { return "llbox_gw_" + mount }

func (g *Gateway) keyPrefix(ctx context.Context) string {
	if g.d.Auth == nil {
		return auth.DefaultKeyPrefix
	}
	return g.d.Auth.KeyPrefix(ctx)
}

func hasKeyPrefix(s, pfx string) bool {
	return strings.HasPrefix(s, auth.DefaultKeyPrefix) || (pfx != "" && strings.HasPrefix(s, pfx))
}

// mountAuth resolves the caller of a mount request: an API key (header) or a
// gateway session cookie. ok is false when no credentials were presented.
func (g *Gateway) mountAuth(r *http.Request, mount string) (p *auth.Principal, presented bool, err error) {
	if fp := forwarded(r.Context()); fp != nil {
		return fp, true, nil
	}
	ip := clientIP(r)
	pfx := g.keyPrefix(r.Context())
	if k := bearer(r); hasKeyPrefix(k, pfx) {
		p, err := g.d.Auth.ResolveKey(r.Context(), k, ip)
		return p, true, err
	}
	c, cerr := r.Cookie(cookieName(mount))
	if cerr != nil || c.Value == "" {
		return nil, false, nil
	}
	p, err = g.d.Auth.ResolveGatewaySession(r.Context(), c.Value, mount, ip)
	return p, true, err
}

func mountAllowed(p *auth.Principal, mount string) bool {
	if p.Kind == "key" {
		return p.Grants != nil && p.Grants.AllowsMount(mount)
	}
	return p.Can(auth.MountsUse)
}

// wantsHTML reports a browser navigation (gets the gate page, not a 401).
func wantsHTML(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// serveMountName serves a mount. rest is the path below the mount for
// path mounts ("" for subdomain mounts, which keep the full path).
func (g *Gateway) serveMountName(w http.ResponseWriter, r *http.Request, name, rest string) {
	subdomain := rest == ""
	ctx := r.Context()
	httpx.SetOp(r, "gateway.mount", name)
	m, ok := g.routes.mount(ctx, name)
	remote := g.d.Remote != nil && forwarded(ctx) == nil
	if !ok && (!remote || g.d.Remote.PickMount(ctx, name, false, func(Computer) bool { return true }) == "") {
		httpx.SetOp(r, "gateway.no_route", "")
		httpx.WriteError(w, http.StatusNotFound, "no_route", "no model route or mount matches this request")
		return
	}
	p, presented, err := g.mountAuth(r, name)
	switch {
	case err != nil && !errors.Is(err, auth.ErrInvalidCredentials):
		var le *auth.LockedError
		if errors.As(err, &le) {
			writeProtoOrPlain(w, "", http.StatusTooManyRequests, "rate_limited", le.Error(), le.RetryAfter)
			return
		}
		g.log.Error("mount auth", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	case p == nil:
		if wantsHTML(r) {
			next := r.URL.RequestURI()
			http.Redirect(w, r, g.gateURL(name, next, subdomain, presented), http.StatusSeeOther)
			return
		}
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "send an llbox API key as 'Authorization: Bearer <key>'")
		return
	}
	httpx.SetActor(r, p.Kind, p.KeyID+p.AccountID, p.ActorName())
	if !mountAllowed(p, name) {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "this key or account may not use "+name)
		return
	}
	// Pick again now that the caller is known: keys may be limited to nodes.
	dir := g.directory(ctx)
	ok = ok && g.allowed(p, dir, dir.Self, "", "")
	if remote {
		allow := func(c Computer) bool { return g.allowed(p, dir, c, "", "") }
		if node := g.d.Remote.PickMount(ctx, name, ok, allow); node != "" {
			fwdPath := ForwardMountPath(name, rest, subdomain, r.URL.Path)
			if wr, isWorker := g.workerNode(node); isWorker {
				if !subdomain {
					// A path mount shares this gateway's origin, cookies
					// included, with the owner's other apps; a worker's app
					// only gets an origin of its own.
					g.writeWorkerMountNeedsDomain(w, r)
					return
				}
				// The worker can't count: limits and usage are this node's.
				adm, ok := g.admit(w, r, "", p.KeyID, "mount:"+name)
				if !ok {
					return
				}
				start, status := time.Now(), 0
				wr.ForwardWith(w, r, node, fwdPath, nil, p, func(res *http.Response) error { status = res.StatusCode; return nil })
				adm.Done(usage.Units{}, g.cost(node, "mount:"+name, usage.Units{usage.UnitRequests: 1}))
				g.metrics.RecordOn(node, "mount:"+name, status, protocol.Stats{Duration: time.Since(start)})
				return
			}
			g.d.Remote.Forward(w, r, node, fwdPath, nil, p)
			return
		}
	}
	if !ok {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "this key may not use "+name+" on the computers it's allowed to reach")
		return
	}
	adm, ok := g.admit(w, r, "", p.KeyID, "mount:"+name)
	if !ok {
		return
	}
	x, err := g.d.Runtime.EnsureInstall(ctx, m.Install)
	if err != nil {
		adm.Done(nil, 0)
		g.writeLoadErr(w, "", err)
		return
	}
	upstream, err := expr.Interpolate(m.Upstream, expr.Env{"port": x.Port})
	var target *url.URL
	if err == nil {
		target, err = url.Parse(upstream)
	}
	if err != nil || target.Host == "" {
		adm.Done(nil, 0)
		g.log.Error("bad mount upstream", "mount", name, "upstream", upstream, "err", err)
		httpx.WriteError(w, http.StatusBadGateway, "bad_upstream", "the mount's upstream address is invalid")
		return
	}
	release := g.flight.begin(x.ID)
	g.d.Runtime.Touch(x.ID)
	start := time.Now()
	status := 0
	defer func() {
		release()
		adm.Done(usage.Units{}, g.cost(g.selfID(), "mount:"+name, usage.Units{usage.UnitRequests: 1}))
		g.metrics.Record("mount:"+name, status, protocol.Stats{Duration: time.Since(start)})
		g.d.Runtime.Touch(x.ID)
	}()

	prefix := "/" + name
	rp := &httputil.ReverseProxy{
		Transport: localProxyTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			if !subdomain {
				pr.Out.URL.Path = singleJoin(target.Path, rest)
				pr.Out.URL.RawPath = ""
				pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			}
			pr.SetXForwarded()
			stripCredentials(pr.Out.Header, false, g.keyPrefix(ctx))
		},
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			status = res.StatusCode
			// Keep the app's redirects inside the mount.
			if loc := res.Header.Get("Location"); !subdomain && strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, prefix+"/") {
				res.Header.Set("Location", prefix+loc)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			status = http.StatusBadGateway
			if errors.Is(err, context.Canceled) {
				return
			}
			g.log.Warn("mount upstream error", "mount", name, "err", err)
			httpx.WriteError(w, http.StatusBadGateway, "upstream", name+" didn't answer; it may have crashed — check its logs")
		},
	}
	rp.ServeHTTP(w, r)
}

// WorkerMountNeedsDomain is what a path mount that lives on a worker is told.
const WorkerMountNeedsDomain = "Web apps on workers need their own address. Set a base domain in Settings → Gateway."

func (g *Gateway) writeWorkerMountNeedsDomain(w http.ResponseWriter, r *http.Request) {
	httpx.SetOp(r, "gateway.worker_mount", "")
	if wantsHTML(r) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(WorkerMountNeedsDomain + "\n"))
		return
	}
	httpx.WriteError(w, http.StatusNotFound, "worker_mount_needs_domain", WorkerMountNeedsDomain)
}

func singleJoin(a, b string) string {
	switch {
	case a == "" || a == "/":
		if b == "" {
			return "/"
		}
		return b
	case strings.HasSuffix(a, "/") && strings.HasPrefix(b, "/"):
		return a + b[1:]
	}
	return a + b
}

// ---- gate ------------------------------------------------------------------

func (g *Gateway) gateURL(mount, next string, subdomain, failed bool) string {
	q := url.Values{"mount": {mount}, "next": {next}}
	if failed {
		q.Set("expired", "1")
	}
	return "/_llbox/gate?" + q.Encode()
}

// safeNext keeps the post-login redirect inside the mount (no open redirects).
func safeNext(mount, next string, subdomain bool) string {
	def := "/" + mount + "/"
	if subdomain {
		def = "/"
	}
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) {
		return def
	}
	for i := 0; i < len(next); i++ {
		if next[i] < 0x20 || next[i] == 0x7f {
			return def
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return def
	}
	if !subdomain && !strings.HasPrefix(next, def) {
		return def
	}
	return next
}

var gateTmpl = template.Must(template.New("gate").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sign in · {{.Mount}}</title>
<style>
:root{--bg:#f6f7f9;--card:#fff;--fg:#1b1f24;--mut:#5b6573;--line:#d9dee5;--acc:#2f6feb;--err:#c62828}
@media (prefers-color-scheme:dark){:root{--bg:#0f1216;--card:#171b21;--fg:#e6e9ee;--mut:#9aa4b2;--line:#2a313b;--acc:#5b8cff;--err:#ff6b6b}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--fg);font:15px/1.45 system-ui,-apple-system,Segoe UI,Roboto,sans-serif;padding:16px}
.card{width:100%;max-width:380px;background:var(--card);border:1px solid var(--line);border-radius:14px;padding:28px}
h1{font-size:20px;margin:0 0 4px}p{color:var(--mut);margin:0 0 20px}
label{display:block;font-size:13px;color:var(--mut);margin:14px 0 6px}
input{width:100%;padding:10px 12px;border:1px solid var(--line);border-radius:8px;background:transparent;color:var(--fg);font:inherit}
input:focus{outline:2px solid var(--acc);outline-offset:-1px}
button{width:100%;margin-top:18px;padding:11px;border:0;border-radius:8px;background:var(--acc);color:#fff;font:inherit;font-weight:600;cursor:pointer}
.or{display:flex;align-items:center;gap:10px;color:var(--mut);font-size:12px;margin:18px 0 4px}.or:before,.or:after{content:"";flex:1;height:1px;background:var(--line)}
.err{color:var(--err);margin:0 0 12px}
</style></head><body><main class="card">
<h1>{{.Mount}}</h1><p>Sign in to continue.</p>
{{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
<form method="post" action="/_llbox/gate">
<input type="hidden" name="mount" value="{{.Mount}}"><input type="hidden" name="next" value="{{.Next}}">
<label for="key">API key</label><input id="key" name="key" type="password" autocomplete="off" placeholder="llb_…">
<div class="or">or your llbox account</div>
<label for="u">Username</label><input id="u" name="username" autocomplete="username">
<label for="p">Password</label><input id="p" name="password" type="password" autocomplete="current-password">
<button type="submit">Continue</button>
</form></main></body></html>`))

func (g *Gateway) renderGate(w http.ResponseWriter, status int, mount, next, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = gateTmpl.Execute(w, map[string]string{"Mount": mount, "Next": next, "Error": msg})
}

// gate shows (GET) and processes (POST) the sign-in page for a mount.
func (g *Gateway) gate(w http.ResponseWriter, r *http.Request) {
	httpx.SetOp(r, "gateway.gate", "")
	sub, isSub := g.subdomain(r)
	var mount, next string
	switch r.Method {
	case http.MethodGet:
		mount, next = r.URL.Query().Get("mount"), r.URL.Query().Get("next")
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "bad form")
			return
		}
		mount, next = r.PostForm.Get("mount"), r.PostForm.Get("next")
	default:
		w.Header().Set("Allow", "GET, POST")
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or POST")
		return
	}
	if isSub {
		mount = sub
	}
	if !g.mountExists(r.Context(), mount) {
		httpx.WriteError(w, http.StatusNotFound, "no_route", "no such mount")
		return
	}
	next = safeNext(mount, next, isSub)
	if r.Method == http.MethodGet {
		msg := ""
		if r.URL.Query().Get("expired") != "" {
			msg = "Your sign-in expired or isn't valid. Please sign in again."
		}
		g.renderGate(w, http.StatusOK, mount, next, msg)
		return
	}
	// Form posts must come from this origin (login CSRF); reject Origin: null
	// (sandboxed iframes) and mismatches against the effective request host.
	if err := checkGateOrigin(r); err != nil {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	ctx := r.Context()
	ip := clientIP(r)
	var p *auth.Principal
	var err error
	if key := strings.TrimSpace(r.PostForm.Get("key")); key != "" {
		p, err = g.d.Auth.ResolveKey(ctx, key, ip)
	} else {
		var acc *auth.Account
		acc, err = g.d.Auth.Authenticate(ctx, r.PostForm.Get("username"), r.PostForm.Get("password"), ip)
		if err == nil {
			var caps auth.CapSet
			if caps, err = g.d.Auth.RoleCaps(ctx, acc.Role); err == nil {
				p = &auth.Principal{Kind: "account", AccountID: acc.ID, Username: acc.Username, Role: acc.Role, Caps: caps}
			}
		}
	}
	if err != nil {
		var le *auth.LockedError
		switch {
		case errors.As(err, &le):
			g.renderGate(w, http.StatusTooManyRequests, mount, next, "Too many attempts. Try again in "+le.RetryAfter.Round(time.Second).String()+".")
		case errors.Is(err, auth.ErrInvalidCredentials):
			g.renderGate(w, http.StatusUnauthorized, mount, next, "That key or username and password isn't right.")
		default:
			g.log.Error("gate sign-in", "err", err)
			g.renderGate(w, http.StatusInternalServerError, mount, next, "Something went wrong. Try again.")
		}
		return
	}
	httpx.SetActor(r, p.Kind, p.KeyID+p.AccountID, p.ActorName())
	if !mountAllowed(p, mount) {
		g.renderGate(w, http.StatusForbidden, mount, next, "This key or account isn't allowed to use "+mount+".")
		return
	}
	token, exp, err := g.d.Auth.CreateGatewaySession(ctx, p, mount)
	if err != nil {
		g.log.Error("gateway session", "err", err)
		g.renderGate(w, http.StatusInternalServerError, mount, next, "Something went wrong. Try again.")
		return
	}
	path := "/" + mount + "/"
	if isSub {
		path = "/"
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName(mount), Value: token, Path: path, Expires: exp,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: httpx.Info(r).Scheme == "https",
	})
	httpx.SetSummary(r, "signed in to "+mount)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// gateLogout ends the mount's gateway session (POST-only to prevent logout CSRF).
func (g *Gateway) gateLogout(w http.ResponseWriter, r *http.Request) {
	httpx.SetOp(r, "gateway.gate_logout", "")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
		return
	}
	if err := checkGateOrigin(r); err != nil {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	mount := r.URL.Query().Get("mount")
	if mount == "" {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		}
		if err := r.ParseForm(); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				httpx.WriteError(w, http.StatusRequestEntityTooLarge, "invalid", "request body too large")
				return
			}
			httpx.WriteError(w, http.StatusBadRequest, "invalid", "bad form")
			return
		}
		mount = r.PostForm.Get("mount")
	}
	sub, isSub := g.subdomain(r)
	if isSub {
		mount = sub
	}
	path := "/" + mount + "/"
	if isSub {
		path = "/"
	}
	if c, err := r.Cookie(cookieName(mount)); err == nil {
		_ = g.d.Auth.RevokeGatewaySession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName(mount), Value: "", Path: path, MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: httpx.Info(r).Scheme == "https",
	})
	http.Redirect(w, r, "/_llbox/gate?"+url.Values{"mount": {mount}}.Encode(), http.StatusSeeOther)
}

func checkGateOrigin(r *http.Request) error {
	o := r.Header.Get("Origin")
	if o == "" {
		return nil
	}
	if o == "null" {
		return errors.New("cross-site sign-in refused")
	}
	host := httpx.Info(r).Host
	if host == "" {
		host = r.Host
	}
	u, err := url.Parse(o)
	if err != nil || !strings.EqualFold(u.Host, host) {
		return errors.New("cross-site sign-in refused")
	}
	return nil
}
