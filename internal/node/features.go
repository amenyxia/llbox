package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/features"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/store"
)

// Optional features (DESIGN §16). The setting is replicated: every computer
// of the group shows the same features. Turning one off only hides UI.

// Features are per account (they only decide what that person sees), saved in
// a replicated per-account record. A feature with an effect on the server
// (costs) is on there when any account has it on, or it is in use. New accounts
// start from a replicated default.

const (
	// prefsPrefix is the settings key family of the per-account preferences:
	// prefs.<account id> holds {"features": {...}, "ui": {...}, "last": {...}}
	// (prefs.go).
	prefsPrefix = "prefs."
	// setupHintKey is what `llbox init` chose, kept on this computer only
	// until the owner account exists.
	setupHintKey = "setup.features"
)

func cleanSet(in map[string]bool) map[string]bool {
	out := map[string]bool{}
	for name, on := range in {
		if on && features.Valid(name) {
			out[name] = true
		}
	}
	return out
}

func (n *Node) loadSet(ctx context.Context, key string) (map[string]bool, bool) {
	src, err := n.db.Setting(ctx, key)
	if err != nil || src == "" {
		return map[string]bool{}, false
	}
	return cleanSet(parsePrefs(src).Features), true
}

func validSet(set map[string]bool) error {
	for name := range set {
		if !features.Valid(name) {
			return fmt.Errorf("unknown feature %q", name)
		}
	}
	return nil
}

// SetupHint is what `llbox init` chose for the first owner account.
func (n *Node) SetupHint(ctx context.Context) string {
	v, _ := n.db.Setting(ctx, setupHintKey)
	if v == "basic" || v == "advanced" {
		return v
	}
	return ""
}

// SetSetupHint stores (or with "" clears) it. It is never shared.
func (n *Node) SetSetupHint(ctx context.Context, choice string) error {
	if choice != "" && choice != "basic" && choice != "advanced" {
		return errors.New(`want "basic" or "advanced"`)
	}
	return n.db.SetSetting(ctx, setupHintKey, choice)
}

// AccountFeatures is one account's own switches; an account without a record
// has none on.
func (n *Node) AccountFeatures(ctx context.Context, accountID string) map[string]bool {
	set, _ := n.loadSet(ctx, prefsPrefix+accountID)
	return set
}

// SetAccountFeatures stores one account's switches and shares them.
func (n *Node) SetAccountFeatures(ctx context.Context, accountID string, set map[string]bool) error {
	if err := validSet(set); err != nil {
		return err
	}
	return n.updatePrefs(ctx, accountID, func(p *accountPrefs) error {
		p.Features = cleanSet(set)
		return nil
	})
}

// dropPrefs removes the record of an account that is gone.
func (n *Node) dropPrefs(ctx context.Context, accountID string) {
	var exists int
	n.db.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE id = ?`, accountID).Scan(&exists)
	key := prefsPrefix + accountID
	if exists == 0 {
		if v, _ := n.db.Setting(ctx, key); v != "" {
			n.db.SetSetting(ctx, key, "")
			n.mesh.Records.Capture(ctx, "setting", key)
		}
	}
}

// FeatureUsers lists, per feature, the usernames of the enabled accounts that
// have it on.
func (n *Node) FeatureUsers(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	rows, err := n.db.QueryContext(ctx, `SELECT id, username FROM accounts WHERE disabled = 0 ORDER BY username`)
	if err != nil {
		return out
	}
	type acct struct{ id, name string }
	var accts []acct
	for rows.Next() {
		var a acct
		if rows.Scan(&a.id, &a.name) == nil {
			accts = append(accts, a)
		}
	}
	rows.Close()
	for _, a := range accts {
		for name := range n.AccountFeatures(ctx, a.id) {
			out[name] = append(out[name], a.name)
		}
	}
	return out
}

// FeatureServerOn is whether a feature has its server-side effect: any
// account has it on, or it is in use.
func (n *Node) FeatureServerOn(ctx context.Context, name string) bool {
	return features.ServerOn(name, n.FeatureUsers(ctx), n.FeaturesInUse(ctx))
}

// AccountIDByName finds an account by username.
func (n *Node) AccountIDByName(ctx context.Context, name string) (string, bool) {
	var id string
	err := n.db.QueryRowContext(ctx, `SELECT id FROM accounts WHERE username = ? COLLATE NOCASE`, name).Scan(&id)
	return id, err == nil
}

// FeaturesInUse says which features something already depends on, with a
// short reason. Such a feature shows as on whatever the switch says.
func (n *Node) FeaturesInUse(ctx context.Context) map[string]string {
	out := map[string]string{}
	count := func(q string, args ...any) int {
		var c int
		if err := n.db.QueryRowContext(ctx, q, args...).Scan(&c); err != nil {
			return 0
		}
		return c
	}
	plural := func(c int, one, many string) string {
		if c == 1 {
			return fmt.Sprintf("1 %s", one)
		}
		return fmt.Sprintf("%d %s", c, many)
	}

	// costs: prices or an hourly cost somebody entered.
	if p := n.pricing(); !p.Empty() {
		out[features.Costs] = "prices or hourly costs are set"
	}

	// limits: keys with limits.
	if c := count(`SELECT count(*) FROM key_limits`); c > 0 {
		out[features.Limits] = plural(c, "key has limits", "keys have limits")
	}

	// macros: a model setting (or a shared layer) that uses ${{ }}.
	if c := count(`SELECT (SELECT count(*) FROM models WHERE params LIKE '%${{%') + (SELECT count(*) FROM param_layers WHERE params LIKE '%${{%')`); c > 0 {
		out[features.Macros] = "a model setting uses ${{ }}"
	}

	// linking and workers: other computers.
	var linked, workers int
	if peers, err := n.mesh.Peers(ctx); err == nil {
		for _, p := range peers {
			if p.RevokedAt != nil {
				continue
			}
			linked++
			if p.Role == mesh.RoleWorker {
				workers++
			}
		}
	}
	if linked > 0 {
		out[features.Linking] = "linked to " + plural(linked, "computer", "computers")
	}
	if n.mesh.IsWorker() {
		out[features.Linking] = "this computer is a worker of another"
		out[features.Workers] = "this computer is a worker of another"
	} else if workers > 0 {
		out[features.Workers] = plural(workers, "worker is linked", "workers are linked")
	}

	// customize: panels somebody reordered, hid or pinned.
	if c := count(`SELECT count(*) FROM panel_overlays`); c > 0 {
		out[features.Customize] = plural(c, "engine has customized panels", "engines have customized panels")
	}

	// raw_flags: a model that sets something the simple list doesn't offer,
	// a saved .ini preset, or a non-empty parameter layer.
	if why := n.rawFlagsInUse(ctx); why != "" {
		out[features.RawFlags] = why
	} else if c := count(`SELECT count(*) FROM library_ini`); c > 0 {
		out[features.RawFlags] = plural(c, "saved .ini preset", "saved .ini presets")
	} else if c := count(`SELECT count(*) FROM param_layers WHERE trim(params) != '' AND trim(params) != '{}'`); c > 0 {
		out[features.RawFlags] = plural(c, "parameter layer is configured", "parameter layers are configured")
	}

	// ops: scheduling policy, custom catalogs, active share links, or active
	// API keys with management capabilities or CIDR rules.
	if v, _ := n.db.Setting(ctx, schedPolicyKey); strings.TrimSpace(v) != "" {
		out[features.Ops] = "a scheduling policy is configured"
	} else if n.hasCustomCatalogs(ctx) {
		out[features.Ops] = "a custom catalog is configured"
	} else if c := count(`SELECT count(*) FROM shares WHERE (revoked_at IS NULL OR revoked_at = 0) AND expires_at > ? AND (max_downloads = 0 OR downloads < max_downloads)`, time.Now().UnixMilli()); c > 0 {
		out[features.Ops] = plural(c, "active share link", "active share links")
	} else if n.hasAdvancedAPIKeys(ctx) {
		out[features.Ops] = "an API key uses capabilities or CIDR rules"
	}
	return out
}

// hasCustomCatalogs reports whether the catalogs.urls setting contains any URL
// outside DefaultCatalogURLs.
func (n *Node) hasCustomCatalogs(ctx context.Context) bool {
	v, err := n.db.Setting(ctx, catalog.SettingKey)
	if err != nil || strings.TrimSpace(v) == "" {
		return false
	}
	var urls []string
	if json.Unmarshal([]byte(v), &urls) != nil || len(urls) == 0 {
		return false
	}
	def := make(map[string]bool, len(catalog.DefaultCatalogURLs))
	for _, u := range catalog.DefaultCatalogURLs {
		def[u] = true
	}
	for _, u := range urls {
		if strings.TrimSpace(u) != "" && !def[u] {
			return true
		}
	}
	return false
}

// hasAdvancedAPIKeys reports whether any active API key has management
// capabilities or allow_cidrs rules configured.
func (n *Node) hasAdvancedAPIKeys(ctx context.Context) bool {
	rows, err := n.db.QueryContext(ctx, `SELECT grants, allow_cidrs FROM api_keys WHERE revoked_at IS NULL OR revoked_at = 0`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var rawGrants, rawCIDRs string
		if rows.Scan(&rawGrants, &rawCIDRs) != nil {
			continue
		}
		var g struct {
			Capabilities []string `json:"capabilities"`
		}
		if json.Unmarshal([]byte(rawGrants), &g) == nil && len(g.Capabilities) > 0 {
			return true
		}
		var cidrs []string
		if json.Unmarshal([]byte(rawCIDRs), &cidrs) == nil && len(cidrs) > 0 {
			return true
		}
	}
	return false
}

// rawFlagsInUse looks for model settings that only the advanced list or the
// raw box can reach.
func (n *Node) rawFlagsInUse(ctx context.Context) string {
	ms, err := n.models.List(ctx, "")
	if err != nil {
		return ""
	}
	cats := map[string]*params.Catalog{}
	return rawFlagsIn(ms, func(install string) *params.Catalog {
		cat, ok := cats[install]
		if !ok {
			cat, _ = n.paramsCatalog(ctx, install)
			cats[install] = cat
		}
		return cat
	})
}

// rawFlagsIn reports the first model setting that is not in its engine's
// simple list: a key the engine's parameter list doesn't know, or a setting
// not marked basic. Engines without a list have no simple view to leave.
func rawFlagsIn(ms []models.Model, catalog func(install string) *params.Catalog) string {
	for _, m := range ms {
		cat := catalog(m.InstallID)
		if cat == nil {
			continue
		}
		keys := make([]string, 0, len(m.Params))
		for k := range m.Params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, key := range keys {
			p, ok := cat.Lookup(key)
			if !ok {
				return "a model sets " + key + ", which isn't in the simple list"
			}
			if !p.Basic {
				return "a model sets " + key + ", an advanced setting"
			}
		}
	}
	return ""
}

// featuresAPI adapts the node to the API.
type featuresAPI struct{ n *Node }

func (f featuresAPI) Account(ctx context.Context, id string) map[string]bool {
	return f.n.AccountFeatures(ctx, id)
}
func (f featuresAPI) SetAccount(ctx context.Context, id string, set map[string]bool) error {
	return f.n.SetAccountFeatures(ctx, id, set)
}
func (f featuresAPI) SetupHint(ctx context.Context) string { return f.n.SetupHint(ctx) }
func (f featuresAPI) SetSetupHint(ctx context.Context, c string) error {
	return f.n.SetSetupHint(ctx, c)
}
func (f featuresAPI) InUse(ctx context.Context) map[string]string   { return f.n.FeaturesInUse(ctx) }
func (f featuresAPI) Users(ctx context.Context) map[string][]string { return f.n.FeatureUsers(ctx) }
func (f featuresAPI) AccountID(ctx context.Context, name string) (string, bool) {
	return f.n.AccountIDByName(ctx, name)
}

var _ api.Features = featuresAPI{}

// StoreFeaturesOffline records `llbox init`'s Basic/Advanced answer in the
// data directory of a node that isn't running. With no owner account yet it is
// kept as the choice the setup page pre-selects; with one, it sets that
// account's switches (the node publishes them when it starts).
func StoreFeaturesOffline(ctx context.Context, dbPath string, advanced bool) error {
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	var owner string
	err = db.QueryRowContext(ctx, `SELECT id FROM accounts WHERE role = 'owner' ORDER BY created_at LIMIT 1`).Scan(&owner)
	if err == nil {
		src, _ := db.Setting(ctx, prefsPrefix+owner)
		p := parsePrefs(src)
		p.Features = features.Preset(advanced)
		raw, _ := json.Marshal(p)
		return db.SetSetting(ctx, prefsPrefix+owner, string(raw))
	}
	choice := "basic"
	if advanced {
		choice = "advanced"
	}
	return db.SetSetting(ctx, setupHintKey, choice)
}
