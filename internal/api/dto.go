package api

import (
	"time"

	"github.com/amenyxia/llbox/internal/auth"
)

// The API owns its wire format: auth types are mapped to these DTOs so the
// storage model can change without breaking clients.

type accountDTO struct {
	ID          string     `json:"id"`
	Username    string     `json:"username"`
	Role        string     `json:"role"`
	Disabled    bool       `json:"disabled"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

func toAccount(a *auth.Account) accountDTO {
	return accountDTO{
		ID: a.ID, Username: a.Username, Role: a.Role, Disabled: a.Disabled,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, LastLoginAt: a.LastLoginAt,
	}
}

type sessionDTO struct {
	ID         string    `json:"id"`
	Current    bool      `json:"current"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
}

func toSession(s *auth.Session, currentID string) sessionDTO {
	return sessionDTO{
		ID: s.ID, Current: s.ID == currentID, CreatedAt: s.CreatedAt, LastSeenAt: s.LastSeenAt,
		ExpiresAt: s.ExpiresAt, IP: s.IP, UserAgent: s.UserAgent,
	}
}

type grantsDTO struct {
	Models    []string `json:"models"`
	Protocols []string `json:"protocols"`
	Mounts    []string `json:"mounts"`
	Nodes     []string `json:"nodes"`
	// ChooseComputer: may apps ask for a computer ("d:model")? Absent = yes.
	ChooseComputer *bool    `json:"choose_computer,omitempty"`
	Capabilities   []string `json:"capabilities"`
}

func toGrants(g auth.Grants) grantsDTO {
	caps := make([]string, len(g.Capabilities))
	for i, c := range g.Capabilities {
		caps[i] = string(c)
	}
	return grantsDTO{
		Models: nonNil(g.Models), Protocols: nonNil(g.Protocols), Mounts: nonNil(g.Mounts),
		Nodes: nonNil(g.Nodes), ChooseComputer: g.ChooseComputer, Capabilities: caps,
	}
}

func (g grantsDTO) toAuth() (auth.Grants, error) {
	caps, err := auth.ParseCaps(g.Capabilities)
	if err != nil {
		return auth.Grants{}, err
	}
	return auth.Grants{
		Models: g.Models, Protocols: g.Protocols, Mounts: g.Mounts, Nodes: g.Nodes,
		ChooseComputer: g.ChooseComputer, Capabilities: caps.Slice(),
	}, nil
}

type keyDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	OwnerID    string     `json:"owner_id"`
	Prefix     string     `json:"prefix"`
	Grants     grantsDTO  `json:"grants"`
	AllowCIDRs []string   `json:"allow_cidrs"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	LastUsedIP string     `json:"last_used_ip,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

func toKey(k *auth.APIKey) keyDTO {
	return keyDTO{
		ID: k.ID, Name: k.Name, OwnerID: k.OwnerID, Prefix: k.Prefix, Grants: toGrants(k.Grants),
		AllowCIDRs: nonNil(k.AllowCIDRs), ExpiresAt: k.ExpiresAt, CreatedAt: k.CreatedAt,
		LastUsedAt: k.LastUsedAt, LastUsedIP: k.LastUsedIP, RevokedAt: k.RevokedAt,
	}
}

type meDTO struct {
	Kind         string      `json:"kind"`
	Account      *accountDTO `json:"account,omitempty"`
	Key          *keyRefDTO  `json:"key,omitempty"`
	Capabilities []string    `json:"capabilities"`
	CSRF         string      `json:"csrf,omitempty"`
}

type keyRefDTO struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
}

func capStrings(s auth.CapSet) []string {
	out := []string{}
	for _, c := range s.Slice() {
		out = append(out, string(c))
	}
	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
