package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

func (a *API) getSetup(w http.ResponseWriter, r *http.Request) {
	needed, err := a.d.Auth.SetupNeeded(r.Context())
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	out := map[string]any{"needed": needed}
	if needed && a.d.Features != nil {
		out["features"] = a.d.Features.SetupHint(r.Context()) // what llbox init chose: pre-selects Basic or Advanced
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

type credentials struct {
	Code     string `json:"code,omitempty"`
	Username string `json:"username"`
	Password string `json:"password"`
	// Features is the new account's choice at setup: "basic" (all optional
	// features off) or "advanced" (all on). Empty uses what init chose, else basic.
	Features string `json:"features,omitempty"`
}

func (a *API) postSetup(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	acc, err := a.d.Auth.CompleteSetup(r.Context(), in.Code, in.Username, in.Password)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	if a.d.Features != nil {
		preset := in.Features
		if preset == "" {
			preset = a.d.Features.SetupHint(r.Context())
		}
		a.applyPreset(r.Context(), acc.ID, preset)
		_ = a.d.Features.SetSetupHint(r.Context(), "")
	}
	httpx.SetActor(r, "account", acc.ID, acc.Username)
	httpx.SetSummary(r, "created owner account "+acc.Username)
	a.startSession(w, r, acc)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ip := httpx.Info(r).ClientIP.String()
	acc, err := a.d.Auth.Authenticate(r.Context(), in.Username, in.Password, ip)
	if err != nil {
		name := in.Username
		if len(name) > 32 {
			name = name[:32] + "…" // never a valid username; don't store it whole
		}
		httpx.SetActor(r, "anonymous", "", name)
		httpx.SetSummary(r, "failed sign-in")
		if errors.Is(err, auth.ErrInvalidCredentials) {
			httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "Wrong username or password.")
			return
		}
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetActor(r, "account", acc.ID, acc.Username)
	a.startSession(w, r, acc)
}

// startSession creates a session for acc, sets the cookie, and replies with
// the same body as GET /auth/me.
func (a *API) startSession(w http.ResponseWriter, r *http.Request, acc *auth.Account) {
	ctx := r.Context()
	token, sess, err := a.d.Auth.CreateSession(ctx, acc.ID, httpx.Info(r).ClientIP.String(), r.UserAgent())
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	p, _, err := a.d.Auth.ResolveSession(ctx, token)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	a.setSessionCookie(w, r, token)
	httpx.WriteJSON(w, http.StatusOK, a.meBody(ctx, p, sess))
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if c, err := r.Cookie(SessionCookie); err == nil && p.Kind == "account" {
		_ = a.d.Auth.RevokeSessionToken(r.Context(), c.Value)
	}
	clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) me(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, a.meBody(r.Context(), p, currentSession(r)))
}

func (a *API) meBody(ctx context.Context, p *auth.Principal, sess *auth.Session) meDTO {
	out := meDTO{Kind: p.Kind, Capabilities: capStrings(p.Caps)}
	if p.Kind == "key" {
		// A key learns only about itself, not its owner's account record.
		out.Key = &keyRefDTO{ID: p.KeyID, Name: p.KeyName, Owner: p.Username}
	} else if acc, err := a.d.Auth.GetAccount(ctx, p.AccountID); err == nil {
		d := toAccount(acc)
		out.Account = &d
	}
	if sess != nil {
		out.CSRF = sess.CSRF
	}
	return out
}

func (a *API) changeOwnPassword(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	ctx := r.Context()
	if _, err := a.d.Auth.Authenticate(ctx, p.Username, in.Current, httpx.Info(r).ClientIP.String()); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	// SetPassword revokes every session, including this one; issue a fresh
	// session so the caller stays signed in on this device only.
	if err := a.d.Auth.SetPassword(ctx, p.AccountID, in.New); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	acc, err := a.d.Auth.GetAccount(ctx, p.AccountID)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "changed own password; other sessions signed out")
	a.startSession(w, r, acc)
}

func (a *API) listSessions(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	ss, err := a.d.Auth.ListSessions(r.Context(), p.AccountID)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	cur := ""
	if s := currentSession(r); s != nil {
		cur = s.ID
	}
	out := make([]sessionDTO, 0, len(ss))
	for i := range ss {
		out = append(out, toSession(&ss[i], cur))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (a *API) revokeSession(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if err := a.d.Auth.RevokeSession(r.Context(), p.AccountID, r.PathValue("id")); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) revokeOtherSessions(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	keep := ""
	if s := currentSession(r); s != nil {
		keep = s.ID
	}
	if err := a.d.Auth.RevokeAllSessions(r.Context(), p.AccountID, keep); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "signed out all other sessions")
	w.WriteHeader(http.StatusNoContent)
}
