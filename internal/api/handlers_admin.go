package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

// ---- accounts ---------------------------------------------------------

// Delegation rule: accounts.manage lets you administer accounts and roles
// only up to your own power. You can't assign, create, or act on a role whose
// capabilities you don't all hold yourself — so a delegated account manager
// can't mint an owner or reset an owner's password.

// roleWithin reports whether every capability of role is held by p.
func (a *API) roleWithin(ctx context.Context, p *auth.Principal, role string) error {
	caps, err := a.d.Auth.RoleCaps(ctx, role)
	if errors.Is(err, auth.ErrNotFound) {
		return &auth.ValidationError{Field: "role", Message: "unknown role " + strconv.Quote(role)}
	}
	if err != nil {
		return err
	}
	if !caps.SubsetOf(p.Caps) {
		return fmt.Errorf("%w: role %q has capabilities you don't hold", auth.ErrForbidden, role)
	}
	return nil
}

// accountWithin loads account id and checks its role is within p's power.
func (a *API) accountWithin(ctx context.Context, p *auth.Principal, id string) (*auth.Account, error) {
	acc, err := a.d.Auth.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := a.roleWithin(ctx, p, acc.Role); err != nil {
		return nil, err
	}
	return acc, nil
}

func (a *API) listAccounts(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	accs, err := a.d.Auth.ListAccounts(r.Context())
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	out := make([]accountDTO, 0, len(accs))
	for i := range accs {
		out = append(out, toAccount(&accs[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

func (a *API) createAccount(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == "key" {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "accounts can only be managed by a signed-in user")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
		Features string `json:"features"` // "basic" (default) or "advanced"
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if in.Features != "" && in.Features != "basic" && in.Features != "advanced" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid", `features must be "basic" or "advanced"`)
		return
	}
	if err := a.roleWithin(r.Context(), p, in.Role); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	acc, err := a.d.Auth.CreateAccount(r.Context(), in.Username, in.Password, in.Role)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	a.applyPreset(r.Context(), acc.ID, in.Features)
	httpx.SetOp(r, "accounts.create", acc.ID)
	httpx.SetSummary(r, "created account "+acc.Username+" ("+acc.Role+")")
	if a.d.Events != nil {
		a.d.Events.Publish("account.created", toAccount(acc))
	}
	httpx.WriteJSON(w, http.StatusCreated, toAccount(acc))
}

func (a *API) updateAccount(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == "key" {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "accounts can only be managed by a signed-in user")
		return
	}
	var in struct {
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if _, err := a.accountWithin(r.Context(), p, r.PathValue("id")); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	if in.Role != nil {
		if err := a.roleWithin(r.Context(), p, *in.Role); err != nil {
			a.writeAuthErr(w, err)
			return
		}
	}
	acc, err := a.d.Auth.UpdateAccount(r.Context(), r.PathValue("id"), auth.AccountPatch{Role: in.Role, Disabled: in.Disabled})
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, summarizeAccountPatch(acc.Username, in.Role, in.Disabled))
	if a.d.Events != nil {
		a.d.Events.Publish("account.updated", toAccount(acc))
	}
	httpx.WriteJSON(w, http.StatusOK, toAccount(acc))
}

func summarizeAccountPatch(user string, role *string, disabled *bool) string {
	s := "updated " + user + ":"
	if role != nil {
		s += " role=" + *role
	}
	if disabled != nil {
		if *disabled {
			s += " disabled"
		} else {
			s += " enabled"
		}
	}
	return s
}

func (a *API) deleteAccount(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == "key" {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "accounts can only be managed by a signed-in user")
		return
	}
	id := r.PathValue("id")
	if _, err := a.accountWithin(r.Context(), p, id); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	if err := a.d.Auth.DeleteAccount(r.Context(), id); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "deleted account "+id)
	if a.d.Events != nil {
		a.d.Events.Publish("account.deleted", map[string]string{"id": id})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) setAccountPassword(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == "key" {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "accounts can only be managed by a signed-in user")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if _, err := a.accountWithin(r.Context(), p, r.PathValue("id")); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	if err := a.d.Auth.SetPassword(r.Context(), r.PathValue("id"), in.Password); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "reset password; sessions signed out")
	w.WriteHeader(http.StatusNoContent)
}

// ---- roles & capabilities --------------------------------------------

func (a *API) listRoles(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	roles, err := a.d.Auth.ListRoles(r.Context())
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"roles": roles})
}

func (a *API) putRole(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == "key" {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "roles can only be managed by a signed-in user")
		return
	}
	var in struct {
		Description  string   `json:"description"`
		Capabilities []string `json:"capabilities"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	caps, err := auth.ParseCaps(in.Capabilities)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	if !caps.SubsetOf(p.Caps) {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "a role can't grant capabilities you don't hold")
		return
	}
	// Editing an existing role also requires holding everything it has now.
	if _, err := a.d.Auth.GetRole(r.Context(), r.PathValue("name")); err == nil {
		if err := a.roleWithin(r.Context(), p, r.PathValue("name")); err != nil {
			a.writeAuthErr(w, err)
			return
		}
	}
	role, err := a.d.Auth.PutRole(r.Context(), auth.Role{
		Name: r.PathValue("name"), Description: in.Description, Capabilities: caps.Slice(),
	})
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "saved role "+role.Name)
	httpx.WriteJSON(w, http.StatusOK, role)
}

func (a *API) deleteRole(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == "key" {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "roles can only be managed by a signed-in user")
		return
	}
	caps, err := a.d.Auth.RoleCaps(r.Context(), r.PathValue("name"))
	if err != nil {
		a.writeAuthErr(w, err) // missing role → 404
		return
	}
	if !caps.SubsetOf(p.Caps) {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "role has capabilities you don't hold")
		return
	}
	if err := a.d.Auth.DeleteRole(r.Context(), r.PathValue("name")); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listCapabilities(w http.ResponseWriter, _ *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": auth.AllCapabilities()})
}

// ---- API keys -----------------------------------------------------------

// canManageKey reports whether p may see/modify key k: its own keys with
// keys.manage, or another user's key with keys.admin provided p holds every
// capability k currently grants.
func canManageKey(p *auth.Principal, k *auth.APIKey) bool {
	if p.Can(auth.KeysManage) && k.OwnerID == p.AccountID {
		return auth.NewCapSet(k.Grants.Capabilities...).SubsetOf(p.Caps)
	}
	return p.Can(auth.KeysAdmin) && auth.NewCapSet(k.Grants.Capabilities...).SubsetOf(p.Caps)
}

func (a *API) listKeys(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	owner := p.AccountID
	if r.URL.Query().Get("all") == "1" {
		if !p.Can(auth.KeysAdmin) {
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "missing capability keys.admin")
			return
		}
		owner = ""
	}
	keys, err := a.d.Auth.ListKeys(r.Context(), owner)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	out := make([]keyDTO, 0, len(keys))
	for i := range keys {
		out = append(out, toKey(&keys[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"keys": out})
}

type keyInput struct {
	Name       *string    `json:"name"`
	Grants     *grantsDTO `json:"grants"`
	AllowCIDRs *[]string  `json:"allow_cidrs"`
	// ExpiresAt: RFC3339; JSON null on PATCH clears the expiry.
	ExpiresAt optionalTime `json:"expires_at"`
}

// optionalTime distinguishes "absent" from "null" from a value.
type optionalTime struct {
	Set   bool
	Value *time.Time
}

func (o *optionalTime) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var t time.Time
	if err := t.UnmarshalJSON(b); err != nil {
		return err
	}
	o.Value = &t
	return nil
}

func (a *API) createKey(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if p.Kind == consoleKind {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "API keys belong to an account: sign in to the web interface to create one")
		return
	}
	var in keyInput
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	nk := auth.NewKey{ExpiresAt: in.ExpiresAt.Value}
	if in.Name != nil {
		nk.Name = *in.Name
	}
	if in.AllowCIDRs != nil {
		nk.AllowCIDRs = *in.AllowCIDRs
	}
	if in.Grants != nil {
		g, err := in.Grants.toAuth()
		if err != nil {
			a.writeAuthErr(w, err)
			return
		}
		nk.Grants = g
	}
	secret, key, err := a.d.Auth.CreateKey(r.Context(), p, nk)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetOp(r, "keys.create", key.ID)
	httpx.SetSummary(r, "created key "+key.Name)
	// The secret is returned exactly once and never stored in plaintext.
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"key": toKey(key), "secret": secret})
}

func (a *API) loadManageableKey(w http.ResponseWriter, r *http.Request, p *auth.Principal) (*auth.APIKey, bool) {
	k, err := a.d.Auth.GetKey(r.Context(), r.PathValue("id"))
	if err != nil {
		a.writeAuthErr(w, err)
		return nil, false
	}
	if !canManageKey(p, k) {
		// Same answer as a missing key: don't reveal other users' key ids.
		httpx.WriteError(w, http.StatusNotFound, "not_found", "not found")
		return nil, false
	}
	return k, true
}

func (a *API) updateKey(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if _, ok := a.loadManageableKey(w, r, p); !ok {
		return
	}
	var in keyInput
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	patch := auth.KeyPatch{Name: in.Name, AllowCIDRs: in.AllowCIDRs}
	if in.Grants != nil {
		g, err := in.Grants.toAuth()
		if err != nil {
			a.writeAuthErr(w, err)
			return
		}
		patch.Grants = &g
	}
	if in.ExpiresAt.Set {
		patch.ExpiresAt = &in.ExpiresAt.Value
	}
	k, err := a.d.Auth.UpdateKey(r.Context(), p, r.PathValue("id"), patch)
	if err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "updated key "+k.Name)
	httpx.WriteJSON(w, http.StatusOK, toKey(k))
}

func (a *API) revokeKey(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	k, ok := a.loadManageableKey(w, r, p)
	if !ok {
		return
	}
	if err := a.d.Auth.RevokeKey(r.Context(), k.ID); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	httpx.SetSummary(r, "revoked key "+k.Name)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) getKeyPrefix(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"prefix":  a.d.Auth.KeyPrefix(r.Context()),
		"default": auth.DefaultKeyPrefix,
	})
}

func (a *API) setKeyPrefix(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		Prefix string `json:"prefix"`
	}
	if httpx.DecodeJSON(w, r, &in, maxBody) != nil {
		return
	}
	if err := a.d.Auth.SetKeyPrefix(r.Context(), in.Prefix); err != nil {
		a.writeAuthErr(w, err)
		return
	}
	pfx := a.d.Auth.KeyPrefix(r.Context())
	httpx.SetSummary(r, "set API key prefix to "+pfx)
	if a.d.Events != nil {
		a.d.Events.Publish("settings.key_prefix", map[string]string{"prefix": pfx})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"prefix":  pfx,
		"default": auth.DefaultKeyPrefix,
	})
}
