package node

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/catalog"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/library"
	"github.com/amenyxia/llbox/internal/share"
	"github.com/amenyxia/llbox/internal/store"
)

// Mesh-replicated record kinds (DESIGN §15): custom roles, accounts, API
// keys (hashes only), key limits. Each maps one table: Snapshot builds the
// record with SQLite's json_object (node-local columns such as last-used
// times are left out), Apply upserts it with json_extract. Apply writes
// rows directly, so it never fires the capture hooks.
//
// Registration order matters: roles before accounts before keys before
// limits, so foreign keys hold when a node adopts a full set.

type sqlKind struct {
	name  string
	db    *store.DB
	list  string // SELECT id ...
	snap  string // SELECT json_object(...) ... WHERE <id> = ?
	apply func(ctx context.Context, tx *sql.Tx, id string, data json.RawMessage, deleted bool) error
	after func(ctx context.Context, id string)
}

func (k *sqlKind) Name() string { return k.name }

func (k *sqlKind) List(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, err := k.db.QueryContext(ctx, k.list)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(ids))
	for _, id := range ids {
		d, ok, err := k.Snapshot(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok {
			out[id] = d
		}
	}
	return out, nil
}

func (k *sqlKind) Snapshot(ctx context.Context, id string) (json.RawMessage, bool, error) {
	var s string
	err := k.db.QueryRowContext(ctx, k.snap, id).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(s), true, nil
}

func (k *sqlKind) Apply(ctx context.Context, id string, data json.RawMessage, deleted bool) error {
	tx, err := k.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := k.apply(ctx, tx, id, data, deleted); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if k.after != nil {
		k.after(ctx, id)
	}
	return nil
}

func (n *Node) meshKinds() []*sqlKind {
	db := n.db
	return []*sqlKind{
		{
			name: "role", db: db,
			list: `SELECT name FROM roles WHERE builtin = 0`,
			snap: `SELECT json_object('description', description, 'capabilities', json(capabilities))
				FROM roles WHERE name = ? AND builtin = 0`,
			apply: func(ctx context.Context, tx *sql.Tx, id string, d json.RawMessage, deleted bool) error {
				if deleted {
					_, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE name = ? AND builtin = 0`, id)
					return err
				}
				// Built-in roles are defined by the binary, never by a peer.
				_, err := tx.ExecContext(ctx, `INSERT INTO roles (name, description, capabilities, builtin, updated_at)
					VALUES (?, COALESCE(json_extract(?, '$.description'), ''), json(json_extract(?, '$.capabilities')), 0, ?)
					ON CONFLICT(name) DO UPDATE SET description = excluded.description,
					capabilities = excluded.capabilities, updated_at = excluded.updated_at WHERE roles.builtin = 0`,
					id, string(d), string(d), store.Now())
				return err
			},
		},
		{
			name: "account", db: db,
			list: `SELECT id FROM accounts`,
			snap: `SELECT json_object('username', username, 'password_hash', password_hash, 'role', role,
				'disabled', disabled, 'created_at', created_at) FROM accounts WHERE id = ?`,
			apply: func(ctx context.Context, tx *sql.Tx, id string, d json.RawMessage, deleted bool) error {
				if deleted {
					return deleteAccountAndDependents(ctx, tx, id)
				}
				var a struct {
					Username     string `json:"username"`
					PasswordHash string `json:"password_hash"`
					Role         string `json:"role"`
					Disabled     int    `json:"disabled"`
					CreatedAt    int64  `json:"created_at"`
				}
				if err := json.Unmarshal(d, &a); err != nil {
					return err
				}
				if a.Username == "" || a.PasswordHash == "" || a.Role == "" {
					return errors.New("incomplete account record")
				}
				var oldHash string
				var oldDis int
				err := tx.QueryRowContext(ctx, `SELECT password_hash, disabled FROM accounts WHERE id = ?`, id).Scan(&oldHash, &oldDis)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				// The same username created on two nodes at once: the
				// winning record takes it.
				rows, err := tx.QueryContext(ctx, `SELECT id FROM accounts WHERE username = ? COLLATE NOCASE AND id <> ?`, a.Username, id)
				if err != nil {
					return err
				}
				var conflictIDs []string
				for rows.Next() {
					var cid string
					if err := rows.Scan(&cid); err != nil {
						rows.Close()
						return err
					}
					conflictIDs = append(conflictIDs, cid)
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return err
				}
				for _, cid := range conflictIDs {
					if err := deleteAccountAndDependents(ctx, tx, cid); err != nil {
						return err
					}
				}
				now := store.Now()
				if _, err := tx.ExecContext(ctx, `INSERT INTO accounts (id, username, password_hash, role, disabled, created_at, updated_at)
					VALUES (?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET username = excluded.username,
					password_hash = excluded.password_hash, role = excluded.role, disabled = excluded.disabled,
					updated_at = excluded.updated_at`,
					id, a.Username, a.PasswordHash, a.Role, a.Disabled, a.CreatedAt, now); err != nil {
					return err
				}
				// Same rule as a local change: a new password or disabling
				// the account signs it out everywhere.
				if (oldHash != "" && oldHash != a.PasswordHash) || (a.Disabled != 0 && oldDis == 0) {
					if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ?`, id); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `DELETE FROM gateway_sessions WHERE account_id = ?`, id); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			name: "key", db: db,
			list: `SELECT id FROM api_keys`,
			snap: `SELECT json_object('name', name, 'secret_hash', secret_hash, 'secret_hint', secret_hint,
				'owner_id', owner_id, 'grants', json(grants), 'allow_cidrs', json(allow_cidrs),
				'expires_at', expires_at, 'created_at', created_at, 'revoked_at', revoked_at)
				FROM api_keys WHERE id = ?`,
			apply: func(ctx context.Context, tx *sql.Tx, id string, d json.RawMessage, deleted bool) error {
				if deleted {
					if _, err := tx.ExecContext(ctx, `DELETE FROM key_limits WHERE key_id = ?`, id); err != nil {
						return err
					}
					_, err := tx.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
					return err
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO api_keys (id, name, secret_hash, secret_hint, owner_id, grants,
					allow_cidrs, expires_at, created_at, revoked_at)
					SELECT ?, json_extract(j, '$.name'), json_extract(j, '$.secret_hash'), json_extract(j, '$.secret_hint'),
					json_extract(j, '$.owner_id'), json(json_extract(j, '$.grants')), json(json_extract(j, '$.allow_cidrs')),
					json_extract(j, '$.expires_at'), json_extract(j, '$.created_at'), json_extract(j, '$.revoked_at')
					FROM (SELECT ? AS j) WHERE true
					ON CONFLICT(id) DO UPDATE SET name = excluded.name, secret_hash = excluded.secret_hash,
					secret_hint = excluded.secret_hint, owner_id = excluded.owner_id, grants = excluded.grants,
					allow_cidrs = excluded.allow_cidrs, expires_at = excluded.expires_at, revoked_at = excluded.revoked_at`,
					id, string(d))
				return err
			},
		},
		{
			name: library.KindRecipe, db: db,
			list: `SELECT id FROM library_recipes`,
			snap: `SELECT json_object('yaml', yaml, 'source', source, 'origin', origin,
				'updated_by', updated_by, 'updated_at', updated_at) FROM library_recipes WHERE id = ?`,
			apply: func(ctx context.Context, tx *sql.Tx, id string, d json.RawMessage, deleted bool) error {
				if deleted {
					_, err := tx.ExecContext(ctx, `DELETE FROM library_recipes WHERE id = ?`, id)
					return err
				}
				var r struct {
					YAML      string `json:"yaml"`
					Source    string `json:"source"`
					Origin    string `json:"origin"`
					UpdatedBy string `json:"updated_by"`
					UpdatedAt int64  `json:"updated_at"`
				}
				if err := json.Unmarshal(d, &r); err != nil {
					return err
				}
				// The recipe isn't parsed here: a newer computer may know
				// fields this one doesn't, and it must keep them. Only its
				// size is checked.
				if r.YAML == "" || len(r.YAML) > library.MaxFileBytes {
					return errors.New("unusable library recipe")
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO library_recipes (id, yaml, source, origin, updated_by, updated_at)
					VALUES (?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET yaml = excluded.yaml, source = excluded.source,
					origin = excluded.origin, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
					id, r.YAML, r.Source, r.Origin, r.UpdatedBy, r.UpdatedAt)
				return err
			},
		},
		{
			name: library.KindINI, db: db,
			list: `SELECT name FROM library_ini`,
			snap: `SELECT json_object('text', text, 'runner', runner, 'node_id', node_id, 'updated_by', updated_by, 'updated_at', updated_at)
				FROM library_ini WHERE name = ?`,
			apply: func(ctx context.Context, tx *sql.Tx, id string, d json.RawMessage, deleted bool) error {
				if deleted {
					_, err := tx.ExecContext(ctx, `DELETE FROM library_ini WHERE name = ?`, id)
					return err
				}
				var f struct {
					Text      string `json:"text"`
					Runner    string `json:"runner"`
					NodeID    string `json:"node_id"`
					UpdatedBy string `json:"updated_by"`
					UpdatedAt int64  `json:"updated_at"`
				}
				if err := json.Unmarshal(d, &f); err != nil {
					return err
				}
				if f.Text == "" || len(f.Text) > library.MaxFileBytes {
					return errors.New("unusable library .ini")
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO library_ini (name, text, runner, node_id, updated_by, updated_at)
					VALUES (?,?,?,?,?,?) ON CONFLICT(name) DO UPDATE SET text = excluded.text, runner = excluded.runner,
					node_id = excluded.node_id, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
					id, f.Text, f.Runner, f.NodeID, f.UpdatedBy, f.UpdatedAt)
				return err
			},
		},
		{
			name: "key_limits", db: db,
			list: `SELECT key_id FROM key_limits`,
			snap: `SELECT limits FROM key_limits WHERE key_id = ?`,
			apply: func(ctx context.Context, tx *sql.Tx, id string, d json.RawMessage, deleted bool) error {
				if deleted {
					_, err := tx.ExecContext(ctx, `DELETE FROM key_limits WHERE key_id = ?`, id)
					return err
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO key_limits (key_id, limits, updated_at) VALUES (?, json(?), ?)
					ON CONFLICT(key_id) DO UPDATE SET limits = excluded.limits, updated_at = excluded.updated_at`,
					id, string(d), store.Now())
				return err
			},
			after: func(ctx context.Context, id string) {
				if err := n.meter.ReloadLimits(ctx, id); err != nil {
					n.Log.Warn("reload key limits", "key", id, "err", err)
				}
			},
		},
	}
}

// deleteAccountAndDependents removes an account along with its keys'
// limits and per-account preferences inside tx.
func deleteAccountAndDependents(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM key_limits WHERE key_id IN (SELECT id FROM api_keys WHERE owner_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, prefsPrefix+id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id)
	return err
}

// shareKind replicates share records so any node (e.g. the one with a
// public URL) serves /s/ links created on another. The download count is
// node-local and left out.
type shareKind struct{ n *Node }

func (shareKind) Name() string { return "share" }

func (k shareKind) List(ctx context.Context) (map[string]json.RawMessage, error) {
	all, err := k.n.shares.All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(all))
	for i := range all {
		all[i].Downloads = 0
		b, err := json.Marshal(all[i])
		if err != nil {
			return nil, err
		}
		out[all[i].ID] = b
	}
	return out, nil
}

func (k shareKind) Snapshot(ctx context.Context, id string) (json.RawMessage, bool, error) {
	rec, err := k.n.shares.Get(ctx, id)
	if errors.Is(err, share.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rec.Downloads = 0
	b, err := json.Marshal(rec)
	return b, err == nil, err
}

func (k shareKind) Apply(ctx context.Context, id string, data json.RawMessage, deleted bool) error {
	if deleted {
		_, err := k.n.db.ExecContext(ctx, `DELETE FROM shares WHERE id = ?`, id)
		return err
	}
	var rec share.Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return err
	}
	if rec.ID != id {
		return errors.New("share record id mismatch")
	}
	_, err := k.n.shares.Upsert(ctx, rec)
	return err
}

// replicatedSettings are the settings that are mesh-wide.
var replicatedSettings = map[string]bool{
	catalog.SettingKey: true, NetPublicURLKey: true, pricingKey: true, currencyKey: true,
	"key_prefix": true,
}

// replicatedPrefixes are families of replicated settings: one key per
// computer (benchmarks, prices) or per account (preferences), so two
// people never write the same key.
var replicatedPrefixes = []string{benchPrefix, prefsPrefix, pricingPrefix}

func replicated(key string) bool {
	if replicatedSettings[key] {
		return true
	}
	for _, p := range replicatedPrefixes {
		if strings.HasPrefix(key, p) && len(key) > len(p) && len(key) < 200 {
			return true
		}
	}
	return false
}

// settingKind replicates the mesh-wide settings (the catalog list, the
// public address, gateway pricing). A computer that already has a value when
// it first starts with this kind and finds none replicated publishes its own
// (CaptureAll at start-up); after that the newest write wins.
type settingKind struct{ n *Node }

func (settingKind) Name() string { return "setting" }

func (k settingKind) List(ctx context.Context) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	keys := []string{}
	for key := range replicatedSettings {
		keys = append(keys, key)
	}
	for _, p := range replicatedPrefixes {
		rows, err := k.n.db.QueryContext(ctx, `SELECT key FROM settings WHERE key LIKE ? ESCAPE '\'`, strings.ReplaceAll(p, "_", `\_`)+"%")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return nil, err
			}
			keys = append(keys, key)
		}
		rows.Close()
	}
	for _, key := range keys {
		if d, ok, err := k.Snapshot(ctx, key); err != nil {
			return nil, err
		} else if ok {
			out[key] = d
		}
	}
	return out, nil
}

func (k settingKind) Snapshot(ctx context.Context, key string) (json.RawMessage, bool, error) {
	if !replicated(key) {
		return nil, false, nil
	}
	v, err := k.n.db.Setting(ctx, key)
	if err != nil || v == "" {
		return nil, false, err
	}
	b, _ := json.Marshal(v)
	return b, true, nil
}

func (k settingKind) Apply(ctx context.Context, key string, data json.RawMessage, deleted bool) error {
	if !replicated(key) {
		return nil // a newer node's setting this one doesn't know
	}
	v := ""
	if !deleted {
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
	}
	if key == NetPublicURLKey && v != "" {
		clean, err := config.CheckPublicURL(v)
		if err != nil {
			return nil // not an address we'd build links from; keep ours
		}
		v = clean
	}
	if key == "key_prefix" && v != "" && auth.ValidateKeyPrefix(v) != nil {
		return nil
	}
	if err := k.n.db.SetSetting(ctx, key, v); err != nil {
		return err
	}
	if key == "key_prefix" {
		pfx := auth.DefaultKeyPrefix
		if k.n.auth != nil {
			pfx = k.n.auth.KeyPrefix(ctx)
		}
		k.n.events.Publish("settings.key_prefix", map[string]string{"prefix": pfx})
	}
	if key == pricingKey {
		go k.n.migratePricing(context.Background()) // an older computer's single price list
	}
	if key == pricingKey || strings.HasPrefix(key, pricingPrefix) {
		k.n.resetPricingCache()
	}
	if strings.HasPrefix(key, prefsPrefix) {
		k.n.events.Publish("settings.features", nil)
		k.n.events.Publish("settings.prefs", nil)
	}
	if key == catalog.SettingKey && k.n.remote != nil {
		go k.n.remote.Refresh(context.Background())
	}
	return nil
}
