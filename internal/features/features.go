// Package features lists the optional features (DESIGN §16): things most
// people never need, hidden until turned on in Settings → Features. A feature
// that is off only hides UI; it never changes what the API does.
package features

import "sort"

// Names of the optional features.
const (
	Costs     = "costs"
	Limits    = "limits"
	Macros    = "macros"
	Linking   = "linking"
	Workers   = "workers"
	Customize = "customize"
	RawFlags  = "raw_flags"
	Ops       = "ops"
)

// Feature is one optional feature.
type Feature struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"` // one plain sentence
}

// All lists the features in the order they are shown. The web UI keeps the
// same list in web/src/lib/features.ts.
var All = []Feature{
	{Costs, "Costs & pricing", "Cost estimates, pricing per computer, and cheapest/fastest routing."},
	{Limits, "Limits & spend caps", "Cap how much each API key can use per minute, day or month, in requests, tokens or money."},
	{Macros, "Macros in settings", "Use ${{ }} expressions in model settings so one setting can adapt to the computer it runs on."},
	{Linking, "Linking computers", "Connect your computers into one group so they share models, keys and usage (adds the Network page)."},
	{Workers, "Workers", "Let a computer you don't fully trust do the work without seeing your keys or settings."},
	{Customize, "Actions & panel editing", "Reorder, hide and pin the panels and actions on an engine's page."},
	{RawFlags, "Presets, layers & raw engine settings", "Saved .ini presets, tag layers, profiles, raw engine flags, engine parameter schemas, config files, and recipe authoring."},
	{Ops, "Scheduling, diagnostics & system tools", "Scheduling policies, custom catalogs, live event stream, system logs, hotswap, shared links, and advanced API key rules."},
}

// Valid reports whether name is a feature.
func Valid(name string) bool {
	for _, f := range All {
		if f.Name == name {
			return true
		}
	}
	return false
}

// Names returns the feature names, sorted.
func Names() []string {
	out := make([]string, len(All))
	for i, f := range All {
		out[i] = f.Name
	}
	sort.Strings(out)
	return out
}

// Effective is whether a feature's UI shows: turned on, or in use.
func Effective(set map[string]bool, inUse map[string]string, name string) bool {
	if set[name] {
		return true
	}
	_, used := inUse[name]
	return used
}

// Preset returns a feature set with every feature on ("advanced") or none
// ("basic").
func Preset(advanced bool) map[string]bool {
	out := map[string]bool{}
	if advanced {
		for _, f := range All {
			out[f.Name] = true
		}
	}
	return out
}

// ServerOn is whether a feature has its effect on the server (such as the
// routing suffixes of the costs feature): when any account has it on, or
// something already uses it. users maps a feature to the accounts that have
// it on. This is the one place that decides.
func ServerOn(name string, users map[string][]string, inUse map[string]string) bool {
	if len(users[name]) > 0 {
		return true
	}
	_, used := inUse[name]
	return used
}
