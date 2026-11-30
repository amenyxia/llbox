// Package auth implements accounts, roles, sessions, API keys, and the
// brute-force limiter for a llbox node. It depends only on internal/store.
package auth

import (
	"sort"
)

// Capability is a single permission that a role or API key may hold.
type Capability string

// The capability catalogue. Roles are sets of these; API keys carry a subset.
const (
	SystemRead     Capability = "system.read"
	ModelsRead     Capability = "models.read"
	ModelsLoad     Capability = "models.load"
	ModelsEdit     Capability = "models.edit"
	InstallsRead   Capability = "installs.read"
	InstallsManage Capability = "installs.manage"
	ActionsRun     Capability = "actions.run"
	FilesRead      Capability = "files.read"
	FilesManage    Capability = "files.manage"
	MountsUse      Capability = "mounts.use"
	SharesCreate   Capability = "shares.create"
	KeysManage     Capability = "keys.manage"     // own keys
	KeysAdmin      Capability = "keys.admin"      // everyone's keys
	AccountsManage Capability = "accounts.manage" // accounts + roles
	HistoryRead    Capability = "history.read"
	SettingsManage Capability = "settings.manage"
	MeshManage     Capability = "mesh.manage"
)

// CapabilityInfo describes a capability for UIs.
type CapabilityInfo struct {
	Name        Capability `json:"name"`
	Description string     `json:"description"`
}

var capCatalog = []CapabilityInfo{
	{SystemRead, "View system status and hardware information"},
	{ModelsRead, "List and inspect models"},
	{ModelsLoad, "Load and unload models"},
	{ModelsEdit, "Create, edit and delete model definitions"},
	{InstallsRead, "View installed runtimes and install jobs"},
	{InstallsManage, "Install, update and remove runtimes"},
	{ActionsRun, "Run model actions"},
	{FilesRead, "Browse and read files"},
	{FilesManage, "Create, modify and delete files"},
	{MountsUse, "Use configured mounts"},
	{SharesCreate, "Create share links"},
	{KeysManage, "Manage own API keys"},
	{KeysAdmin, "Manage every account's API keys"},
	{AccountsManage, "Manage accounts and roles"},
	{HistoryRead, "Read request history"},
	{SettingsManage, "Change node settings"},
	{MeshManage, "Manage mesh peers"},
}

var capKnown = func() map[Capability]struct{} {
	m := make(map[Capability]struct{}, len(capCatalog))
	for _, c := range capCatalog {
		m[c.Name] = struct{}{}
	}
	return m
}()

// AllCapabilities returns every known capability in a stable order.
func AllCapabilities() []CapabilityInfo {
	out := make([]CapabilityInfo, len(capCatalog))
	copy(out, capCatalog)
	return out
}

// CapSet is a set of capabilities.
type CapSet map[Capability]struct{}

// ParseCaps converts names to a CapSet, rejecting unknown names so typos in
// role definitions fail loudly rather than silently granting nothing.
func ParseCaps(names []string) (CapSet, error) {
	s := make(CapSet, len(names))
	for _, n := range names {
		c := Capability(n)
		if _, ok := capKnown[c]; !ok {
			return nil, &ValidationError{Field: "capabilities", Message: "unknown capability " + quote(n)}
		}
		s[c] = struct{}{}
	}
	return s, nil
}

func quote(s string) string { return "\"" + s + "\"" }

// NewCapSet builds a CapSet from capabilities.
func NewCapSet(c ...Capability) CapSet {
	s := make(CapSet, len(c))
	for _, x := range c {
		s[x] = struct{}{}
	}
	return s
}

// Has reports whether c is in the set. Safe on a nil set.
func (s CapSet) Has(c Capability) bool {
	_, ok := s[c]
	return ok
}

// Slice returns the capabilities sorted by name.
func (s CapSet) Slice() []Capability {
	out := make([]Capability, 0, len(s))
	for c := range s {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// SubsetOf reports whether every member of s is in o.
func (s CapSet) SubsetOf(o CapSet) bool {
	for c := range s {
		if !o.Has(c) {
			return false
		}
	}
	return true
}

// Intersect returns the capabilities present in both sets.
func (s CapSet) Intersect(o CapSet) CapSet {
	out := CapSet{}
	for c := range s {
		if o.Has(c) {
			out[c] = struct{}{}
		}
	}
	return out
}

type builtinRole struct {
	name, desc string
	caps       []Capability
}

func builtinRoles() []builtinRole {
	all := make([]Capability, len(capCatalog))
	for i, c := range capCatalog {
		all[i] = c.Name
	}
	return []builtinRole{
		{"owner", "Full control of the node", all},
		{"operator", "Run and manage models day to day", []Capability{
			SystemRead, ModelsRead, ModelsLoad, InstallsRead, ActionsRun,
			FilesRead, MountsUse, KeysManage, HistoryRead}},
		{"viewer", "Read-only access", []Capability{
			SystemRead, ModelsRead, InstallsRead, FilesRead, HistoryRead}},
	}
}
