package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"strings"
	"time"
)

// Grants restricts what an API key may touch. Empty Models/Mounts/Protocols
// grant nothing; empty Nodes means every node.
type Grants struct {
	Models    []string `json:"models"` // globs, or "re:" regular expressions; see modelpattern.go
	Protocols []string `json:"protocols"`
	Mounts    []string `json:"mounts"`
	Nodes     []string `json:"nodes"`
	// ChooseComputer: may the key ask for a particular computer
	// ("d:model")? nil (keys from before it existed) means yes.
	ChooseComputer *bool        `json:"choose_computer,omitempty"`
	Capabilities   []Capability `json:"capabilities"`
}

// CanChooseComputer reports whether the key may name a computer in a
// request.
func (g Grants) CanChooseComputer() bool { return g.ChooseComputer == nil || *g.ChooseComputer }

func matchAny(patterns []string, v string) bool {
	for _, p := range patterns {
		if ok, err := path.Match(p, v); err == nil && ok {
			return true
		}
	}
	return false
}

// AllowsModel reports whether id matches one of the model patterns, as a
// plain name (no computer in mind).
func (g Grants) AllowsModel(id string) bool { return g.AllowsModelOn(nil, "", id) }

// AllowsModelOn reports whether the key may use model on the computer whose
// prefix is computer ("" = one without a prefix). known says whether a string
// is the prefix of some computer: it decides whether a pattern such as
// "d:qwen-*" is tied to a computer or is just a name with a colon in it.
func (g Grants) AllowsModelOn(known func(string) bool, computer, model string) bool {
	for _, raw := range g.Models {
		if cachedPattern(raw).matches(known, computer, model) {
			return true
		}
	}
	return false
}

// AllowsMount reports whether name matches one of the mount patterns.
func (g Grants) AllowsMount(name string) bool { return matchAny(g.Mounts, name) }

// AllowsNode reports whether a node known by any of names (its name, its
// id) is permitted; no node patterns means all.
func (g Grants) AllowsNode(names ...string) bool {
	if len(g.Nodes) == 0 {
		return true
	}
	for _, n := range names {
		if n != "" && matchAny(g.Nodes, n) {
			return true
		}
	}
	return false
}

// APIKey is the stored (non-secret) description of a key.
type APIKey struct {
	ID, Name, OwnerID, Prefix string
	Grants                    Grants
	AllowCIDRs                []string
	ExpiresAt                 *time.Time
	CreatedAt                 time.Time
	LastUsedAt                *time.Time
	LastUsedIP                string
	RevokedAt                 *time.Time
}

// NewKey describes a key to create.
type NewKey struct {
	Name       string
	Grants     Grants
	AllowCIDRs []string
	ExpiresAt  *time.Time
}

// KeyPatch selects fields to change; nil fields are left alone.
type KeyPatch struct {
	Name       *string
	Grants     *Grants
	AllowCIDRs *[]string
	ExpiresAt  **time.Time // non-nil pointer to nil = clear expiry
}

const (
	// DefaultKeyPrefix is the default prefix for minted API keys when no
	// custom prefix is configured in settings.
	DefaultKeyPrefix = "llb_"
	keyPrefix        = DefaultKeyPrefix
	keyPrefixSetting = "key_prefix"

	// Bounds on grant lists, so a key can't carry megabytes of patterns.
	maxGrantEntries  = 64
	maxGrantEntryLen = 128
	maxAllowCIDRs    = 64
)

// ValidateKeyPrefix checks that p is a valid API key prefix: 2–16 ASCII
// characters, starting with a letter or digit, containing only letters,
// digits, '-' or '_', and ending with '_' or '-'.
func ValidateKeyPrefix(p string) error {
	if len(p) < 2 || len(p) > 16 {
		return &ValidationError{"prefix", "must be 2-16 characters"}
	}
	last := p[len(p)-1]
	if last != '_' && last != '-' {
		return &ValidationError{"prefix", "must end with '_' or '-'"}
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return &ValidationError{"prefix", "must start with a letter or digit"}
		}
		if !isAlphaNum && c != '_' && c != '-' {
			return &ValidationError{"prefix", "may only contain letters, digits, '_' and '-'"}
		}
	}
	return nil
}

// KeyPrefix returns the configured API key prefix (defaulting to "llb_").
func (s *Service) KeyPrefix(ctx context.Context) string {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, keyPrefixSetting).Scan(&v)
	if err == nil && ValidateKeyPrefix(v) == nil {
		return v
	}
	return DefaultKeyPrefix
}

// SetKeyPrefix sets the prefix used when minting new API keys. Passing ""
// resets it to DefaultKeyPrefix. Existing keys with the default prefix keep
// working.
func (s *Service) SetKeyPrefix(ctx context.Context, prefix string) error {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = DefaultKeyPrefix
	}
	if err := ValidateKeyPrefix(prefix); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		keyPrefixSetting, prefix)
	return err
}

func normGrants(g Grants) Grants {
	if g.ChooseComputer == nil {
		t := true
		g.ChooseComputer = &t
	}
	if g.Models == nil {
		g.Models = []string{}
	}
	if g.Protocols == nil {
		g.Protocols = []string{}
	}
	if g.Mounts == nil {
		g.Mounts = []string{}
	}
	if g.Nodes == nil {
		g.Nodes = []string{}
	}
	if g.Capabilities == nil {
		g.Capabilities = []Capability{}
	}
	return g
}

// validateGrants checks patterns and that capabilities are known and a
// subset of what the acting principal holds (no privilege escalation).
func validateGrants(g Grants, actor *Principal) error {
	for field, pats := range map[string][]string{"models": g.Models, "mounts": g.Mounts, "nodes": g.Nodes, "protocols": g.Protocols} {
		if len(pats) > maxGrantEntries {
			return &ValidationError{"grants." + field, fmt.Sprintf("at most %d entries", maxGrantEntries)}
		}
		for _, p := range pats {
			if p == "" || len(p) > maxGrantEntryLen {
				return &ValidationError{"grants." + field, fmt.Sprintf("entries must be 1..%d characters", maxGrantEntryLen)}
			}
			if field == "models" {
				if err := validateModelPattern(p); err != nil {
					return err
				}
			} else if _, err := path.Match(p, ""); err != nil {
				return &ValidationError{"grants." + field, "invalid pattern " + quote(p)}
			}
		}
	}
	names := make([]string, len(g.Capabilities))
	for i, c := range g.Capabilities {
		names[i] = string(c)
	}
	set, err := ParseCaps(names)
	if err != nil {
		return err
	}
	if actor == nil || !set.SubsetOf(actor.Caps) {
		return ErrForbidden
	}
	// When an API key creates or edits a key, it cannot widen any grant
	// dimension beyond its own grants (models, mounts, protocols, nodes,
	// or choose_computer).
	if actor.Kind == "key" {
		if actor.Grants == nil {
			return ErrForbidden
		}
		if !patternsSubset(g.Models, actor.Grants.Models, false) ||
			!patternsSubset(g.Mounts, actor.Grants.Mounts, false) ||
			!patternsSubset(g.Protocols, actor.Grants.Protocols, false) ||
			!patternsSubset(g.Nodes, actor.Grants.Nodes, true) {
			return ErrForbidden
		}
		if g.CanChooseComputer() && !actor.Grants.CanChooseComputer() {
			return ErrForbidden
		}
	}
	return nil
}

// patternsSubset reports whether child patterns are no broader than parent
// patterns. When emptyMeansAll is true (as for Grants.Nodes), an empty parent
// allows any child list, while a non-empty parent forbids an empty child list.
func patternsSubset(child, parent []string, emptyMeansAll bool) bool {
	if emptyMeansAll && len(parent) == 0 {
		return true
	}
	if emptyMeansAll && len(child) == 0 {
		return false
	}
	if len(child) == 0 {
		return true
	}
	have := make(map[string]bool, len(parent))
	for _, p := range parent {
		if p == "*" {
			return true
		}
		have[p] = true
	}
	for _, c := range child {
		if !have[c] {
			return false
		}
	}
	return true
}

// cidrsSubset reports whether every CIDR in child is contained within at least
// one CIDR in parent. Empty parent means unrestricted.
func cidrsSubset(child, parent []string) bool {
	if len(parent) == 0 {
		return true
	}
	if len(child) == 0 {
		return false
	}
	pNets := make([]netip.Prefix, 0, len(parent))
	for _, p := range parent {
		pfx, err := netip.ParsePrefix(p)
		if err != nil {
			return false
		}
		pNets = append(pNets, pfx.Masked())
	}
	for _, c := range child {
		cfx, err := netip.ParsePrefix(c)
		if err != nil {
			return false
		}
		cfx = cfx.Masked()
		ok := false
		for _, pfx := range pNets {
			if pfx.Bits() <= cfx.Bits() && pfx.Contains(cfx.Addr()) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// validateKeyActorLimits ensures a key-authenticated actor cannot create or
// update a key with looser CIDR or expiration limits than its own key.
func (s *Service) validateKeyActorLimits(ctx context.Context, actor *Principal, cidrs []string, exp *time.Time) error {
	if actor == nil || actor.Kind != "key" {
		return nil
	}
	ak, err := s.GetKey(ctx, actor.KeyID)
	if err != nil {
		return ErrForbidden
	}
	if !cidrsSubset(cidrs, ak.AllowCIDRs) {
		return ErrForbidden
	}
	if ak.ExpiresAt != nil {
		if exp == nil || exp.After(*ak.ExpiresAt) {
			return ErrForbidden
		}
	}
	return nil
}

func validateCIDRs(cidrs []string) error {
	if len(cidrs) > maxAllowCIDRs {
		return &ValidationError{"allow_cidrs", fmt.Sprintf("at most %d entries", maxAllowCIDRs)}
	}
	for _, c := range cidrs {
		if _, err := netip.ParsePrefix(c); err != nil {
			return &ValidationError{"allow_cidrs", "invalid CIDR " + quote(c)}
		}
	}
	return nil
}

func validateKeyName(n string) error {
	if l := len(strings.TrimSpace(n)); l < 1 || len(n) > 64 {
		return &ValidationError{"name", "must be 1-64 characters"}
	}
	return nil
}

const keyCols = `id, name, owner_id, grants, allow_cidrs, expires_at, created_at, last_used_at, last_used_ip, revoked_at, secret_hint`

func scanKey(r rowScanner, prefix string) (*APIKey, error) {
	var (
		k            APIKey
		g, c, hint   string
		exp, lu, rev *int64
		created      int64
	)
	if err := r.Scan(&k.ID, &k.Name, &k.OwnerID, &g, &c, &exp, &created, &lu, &k.LastUsedIP, &rev, &hint); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(g), &k.Grants); err != nil {
		return nil, err
	}
	k.Grants = normGrants(k.Grants)
	if err := json.Unmarshal([]byte(c), &k.AllowCIDRs); err != nil {
		return nil, err
	}
	if k.AllowCIDRs == nil {
		k.AllowCIDRs = []string{}
	}
	if prefix == "" {
		prefix = DefaultKeyPrefix
	}
	k.Prefix = prefix + k.ID + "_" + hint + "…"
	k.ExpiresAt, k.CreatedAt, k.LastUsedAt, k.RevokedAt = msPtr(exp), msToTime(created), msPtr(lu), msPtr(rev)
	return &k, nil
}

// CreateKey mints a key owned by creator. The presented secret is returned
// once; only its hash is stored.
func (s *Service) CreateKey(ctx context.Context, creator *Principal, k NewKey) (string, *APIKey, error) {
	if creator == nil {
		return "", nil, ErrForbidden
	}
	if err := validateKeyName(k.Name); err != nil {
		return "", nil, err
	}
	g := normGrants(k.Grants)
	if err := validateGrants(g, creator); err != nil {
		return "", nil, err
	}
	if err := validateCIDRs(k.AllowCIDRs); err != nil {
		return "", nil, err
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(s.now()) {
		return "", nil, &ValidationError{"expires_at", "must be in the future"}
	}
	if err := s.validateKeyActorLimits(ctx, creator, k.AllowCIDRs, k.ExpiresAt); err != nil {
		return "", nil, err
	}
	cidrs := k.AllowCIDRs
	if cidrs == nil {
		cidrs = []string{}
	}
	id := randID("", 12)
	secret := randToken()
	gj, _ := json.Marshal(g)
	cj, _ := json.Marshal(cidrs)
	var exp *int64
	if k.ExpiresAt != nil {
		v := k.ExpiresAt.UnixMilli()
		exp = &v
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO api_keys(id, name, secret_hash, secret_hint, owner_id, grants, allow_cidrs, expires_at, created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, id, k.Name, sha256Hex(secret), secret[:4], creator.AccountID, string(gj), string(cj), exp, s.nowMs())
	if err != nil {
		return "", nil, err
	}
	s.changed("key", id)
	pfx := s.KeyPrefix(ctx)
	key, err := s.GetKey(ctx, id)
	if err != nil {
		return "", nil, err
	}
	return pfx + id + "_" + secret, key, nil
}

// ListKeys lists keys of ownerID, or all keys when ownerID is "".
func (s *Service) ListKeys(ctx context.Context, ownerID string) ([]APIKey, error) {
	pfx := s.KeyPrefix(ctx)
	q, args := `SELECT `+keyCols+` FROM api_keys`, []any{}
	if ownerID != "" {
		q += ` WHERE owner_id = ?`
		args = append(args, ownerID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanKey(rows, pfx)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

// GetKey returns one key or ErrNotFound.
func (s *Service) GetKey(ctx context.Context, id string) (*APIKey, error) {
	pfx := s.KeyPrefix(ctx)
	k, err := scanKey(s.db.QueryRowContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE id = ?`, id), pfx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return k, err
}

// UpdateKey applies a patch with the same validation as CreateKey.
func (s *Service) UpdateKey(ctx context.Context, editor *Principal, id string, p KeyPatch) (*APIKey, error) {
	if editor == nil {
		return nil, ErrForbidden
	}
	cur, err := s.GetKey(ctx, id)
	if err != nil {
		return nil, err
	}
	if cur.RevokedAt != nil {
		return nil, ErrNotFound
	}
	// Editing a key requires holding every capability it currently grants,
	// so a delegated keys.admin cannot tamper with higher-privileged keys.
	if !NewCapSet(cur.Grants.Capabilities...).SubsetOf(editor.Caps) {
		return nil, ErrForbidden
	}
	if p.Name != nil {
		if err := validateKeyName(*p.Name); err != nil {
			return nil, err
		}
		cur.Name = *p.Name
	}
	if p.Grants != nil {
		g := normGrants(*p.Grants)
		if err := validateGrants(g, editor); err != nil {
			return nil, err
		}
		cur.Grants = g
	}
	if p.AllowCIDRs != nil {
		if err := validateCIDRs(*p.AllowCIDRs); err != nil {
			return nil, err
		}
		cur.AllowCIDRs = *p.AllowCIDRs
		if cur.AllowCIDRs == nil {
			cur.AllowCIDRs = []string{}
		}
	}
	if p.ExpiresAt != nil {
		if e := *p.ExpiresAt; e != nil && !e.After(s.now()) {
			return nil, &ValidationError{"expires_at", "must be in the future"}
		}
		cur.ExpiresAt = *p.ExpiresAt
	}
	if err := s.validateKeyActorLimits(ctx, editor, cur.AllowCIDRs, cur.ExpiresAt); err != nil {
		return nil, err
	}
	gj, _ := json.Marshal(cur.Grants)
	cj, _ := json.Marshal(cur.AllowCIDRs)
	var exp *int64
	if cur.ExpiresAt != nil {
		v := cur.ExpiresAt.UnixMilli()
		exp = &v
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE api_keys SET name=?, grants=?, allow_cidrs=?, expires_at=? WHERE id=?`,
		cur.Name, string(gj), string(cj), exp, id); err != nil {
		return nil, err
	}
	s.changed("key", id)
	return s.GetKey(ctx, id)
}

// RevokeKey marks a key revoked (idempotent for an existing key).
func (s *Service) RevokeKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, s.nowMs(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.changed("key", id)
	return nil
}

func ipAllowed(cidrs []string, ip string) bool {
	if len(cidrs) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		ap, err2 := netip.ParseAddrPort(ip)
		if err2 != nil {
			return false
		}
		addr = ap.Addr()
	}
	addr = addr.Unmap()
	for _, c := range cidrs {
		if pfx, err := netip.ParsePrefix(c); err == nil && pfx.Masked().Contains(addr) {
			return true
		}
	}
	return false
}

// ResolveKey authenticates a presented API key.
func (s *Service) ResolveKey(ctx context.Context, presented, ip string) (*Principal, error) {
	limKey := "keyip:" + limiterIP(ip)
	if wait, ok := s.lim.Check(limKey); !ok {
		return nil, &LockedError{RetryAfter: wait}
	}
	fail := func() (*Principal, error) {
		s.lim.Fail(limKey)
		return nil, ErrInvalidCredentials
	}
	pfx := s.KeyPrefix(ctx)
	rest, ok := strings.CutPrefix(presented, pfx)
	if !ok && pfx != DefaultKeyPrefix {
		rest, ok = strings.CutPrefix(presented, DefaultKeyPrefix)
	}
	if !ok {
		return fail()
	}
	id, secret, ok := strings.Cut(rest, "_")
	if !ok || id == "" || secret == "" {
		return fail()
	}
	var storedHash, ownerName, ownerRole string
	var ownerDis int
	var revoked, expires, lastUsed *int64
	var lastIP string
	_ = lastIP
	err := s.db.QueryRowContext(ctx, `SELECT k.secret_hash, k.revoked_at, k.expires_at, k.last_used_at, k.last_used_ip,
		a.username, a.role, a.disabled FROM api_keys k JOIN accounts a ON a.id = k.owner_id WHERE k.id = ?`, id).
		Scan(&storedHash, &revoked, &expires, &lastUsed, &lastIP, &ownerName, &ownerRole, &ownerDis)
	if errors.Is(err, sql.ErrNoRows) {
		// Compare against a dummy so unknown ids take the same path.
		hexEqual(sha256Hex(secret), sha256Hex("llbox-dummy"))
		return fail()
	} else if err != nil {
		return nil, err
	}
	if !hexEqual(sha256Hex(secret), storedHash) {
		return fail()
	}
	now := s.now()
	if revoked != nil || ownerDis != 0 || (expires != nil && now.UnixMilli() >= *expires) {
		return fail()
	}
	p, err := s.keyPrincipal(ctx, id, ownerName, ownerRole, ip)
	if errors.Is(err, ErrInvalidCredentials) {
		return fail()
	} else if err != nil {
		return nil, err
	}
	s.lim.Success(limKey)
	if lastUsed == nil || now.Sub(msToTime(*lastUsed)) >= touchInterval {
		if _, err := s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at=?, last_used_ip=? WHERE id=?`,
			now.UnixMilli(), ip, id); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// keyPrincipal builds the principal for a valid key id (ip must pass the
// key's allowlist).
func (s *Service) keyPrincipal(ctx context.Context, id, ownerName, ownerRole, ip string) (*Principal, error) {
	key, err := s.GetKey(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ipAllowed(key.AllowCIDRs, ip) {
		return nil, ErrInvalidCredentials
	}
	roleCaps, err := s.RoleCaps(ctx, ownerRole)
	if err != nil {
		return nil, err
	}
	gcaps := NewCapSet(key.Grants.Capabilities...)
	g := key.Grants
	return &Principal{
		Kind: "key", AccountID: key.OwnerID, Username: ownerName, Role: ownerRole,
		KeyID: key.ID, KeyName: key.Name, Caps: gcaps.Intersect(roleCaps), Grants: &g,
	}, nil
}

// PrincipalFor rebuilds the identity a mesh peer forwarded a request for
// ("account:<id>" or "key:<id>"). The forwarding node authenticated the
// credential (and checked the key's IP allowlist against the real client);
// this node re-checks that the account or key still exists, is enabled,
// unexpired and unrevoked, and recomputes capabilities from its own copy of
// the replicated rows.
func (s *Service) PrincipalFor(ctx context.Context, onBehalf string) (*Principal, error) {
	kind, id, ok := strings.Cut(onBehalf, ":")
	if !ok || id == "" {
		return nil, ErrInvalidCredentials
	}
	switch kind {
	case "account":
		a, err := s.GetAccount(ctx, id)
		if err != nil || a.Disabled {
			return nil, ErrInvalidCredentials
		}
		caps, err := s.RoleCaps(ctx, a.Role)
		if err != nil {
			return nil, err
		}
		return &Principal{Kind: "account", AccountID: a.ID, Username: a.Username, Role: a.Role, Caps: caps}, nil
	case "key":
		var ownerName, ownerRole string
		var ownerDis int
		var revoked, expires *int64
		err := s.db.QueryRowContext(ctx, `SELECT k.revoked_at, k.expires_at, a.username, a.role, a.disabled
			FROM api_keys k JOIN accounts a ON a.id = k.owner_id WHERE k.id = ?`, id).
			Scan(&revoked, &expires, &ownerName, &ownerRole, &ownerDis)
		if err != nil {
			return nil, ErrInvalidCredentials
		}
		if revoked != nil || ownerDis != 0 || (expires != nil && s.nowMs() >= *expires) {
			return nil, ErrInvalidCredentials
		}
		key, err := s.GetKey(ctx, id)
		if err != nil {
			return nil, ErrInvalidCredentials
		}
		roleCaps, err := s.RoleCaps(ctx, ownerRole)
		if err != nil {
			return nil, err
		}
		g := key.Grants
		return &Principal{
			Kind: "key", AccountID: key.OwnerID, Username: ownerName, Role: ownerRole,
			KeyID: key.ID, KeyName: key.Name, Caps: NewCapSet(key.Grants.Capabilities...).Intersect(roleCaps), Grants: &g,
		}, nil
	}
	return nil, ErrInvalidCredentials
}

// OnBehalf is the mesh identity string for p (see PrincipalFor).
func (p *Principal) OnBehalf() string {
	if p == nil {
		return ""
	}
	if p.Kind == "key" {
		return "key:" + p.KeyID
	}
	return "account:" + p.AccountID
}
