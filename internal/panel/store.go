package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/amenyxia/llbox/internal/store"
)

// KV and overlay limits.
const (
	MaxValueBytes  = 64 << 10
	MaxKeysPerPane = 256
	MaxKeyBytes    = 128
	maxOverlayIDs  = 512
	maxIDBytes     = 128
)

// LimitError reports a rejected KV or overlay write.
type LimitError struct {
	What    string
	Limit   int
	Message string
}

func (e *LimitError) Error() string { return e.What + ": " + e.Message }

// Store keeps per-install overlays and per-widget KV storage.
type Store struct{ db *store.DB }

// NewStore returns a Store over db (migration 8 must be applied).
func NewStore(db *store.DB) *Store { return &Store{db: db} }

func clean(l []string) []string {
	out := make([]string, 0, len(l))
	seen := map[string]bool{}
	for _, s := range l {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Overlay returns the install's overlay (zero value when none is stored).
func (s *Store) Overlay(ctx context.Context, installID string) (Overlay, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT overlay FROM panel_overlays WHERE install_id = ?`, installID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Overlay{}, nil
	}
	if err != nil {
		return Overlay{}, err
	}
	return decodeOverlay(raw)
}

func decodeOverlay(raw string) (Overlay, error) {
	var o Overlay
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return Overlay{}, fmt.Errorf("panel overlay: %w", err)
	}
	return o, nil
}

// SetOverlay replaces the install's overlay; an empty overlay removes it.
// Duplicate and empty ids are dropped; oversized lists give a *LimitError.
func (s *Store) SetOverlay(ctx context.Context, installID string, o Overlay) error {
	o = Overlay{Order: clean(o.Order), Hidden: clean(o.Hidden), Pinned: clean(o.Pinned)}
	for _, l := range [][]string{o.Order, o.Hidden, o.Pinned} {
		if len(l) > maxOverlayIDs {
			return &LimitError{What: "overlay", Limit: maxOverlayIDs, Message: fmt.Sprintf("too many panel ids (max %d)", maxOverlayIDs)}
		}
		for _, id := range l {
			if len(id) > maxIDBytes {
				return &LimitError{What: "overlay", Limit: maxIDBytes, Message: "panel id too long"}
			}
		}
	}
	if len(o.Order)+len(o.Hidden)+len(o.Pinned) == 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM panel_overlays WHERE install_id = ?`, installID)
		return err
	}
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO panel_overlays(install_id, overlay, updated_at) VALUES(?,?,?)
		ON CONFLICT(install_id) DO UPDATE SET overlay = excluded.overlay, updated_at = excluded.updated_at`,
		installID, string(b), store.Now())
	return err
}

// Pinned returns install id -> pinned panel ids, for installs that have any.
func (s *Store) Pinned(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT install_id, overlay FROM panel_overlays ORDER BY install_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		o, err := decodeOverlay(raw)
		if err != nil {
			continue
		}
		if len(o.Pinned) > 0 {
			out[id] = o.Pinned
		}
	}
	return out, rows.Err()
}

// KVGet returns one stored value.
func (s *Store) KVGet(ctx context.Context, installID, panelID, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM widget_kv WHERE install_id = ? AND panel_id = ? AND key = ?`,
		installID, panelID, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// KVSet stores a value; an empty value deletes the key. Limits (key 1-128
// bytes of valid UTF-8, value at most 64 KiB, at most 256 keys per widget)
// give a *LimitError.
func (s *Store) KVSet(ctx context.Context, installID, panelID, key, value string) error {
	if key == "" || len(key) > MaxKeyBytes || !utf8.ValidString(key) {
		return &LimitError{What: "key", Limit: MaxKeyBytes, Message: fmt.Sprintf("key must be 1-%d bytes of valid UTF-8", MaxKeyBytes)}
	}
	if len(value) > MaxValueBytes {
		return &LimitError{What: "value", Limit: MaxValueBytes, Message: fmt.Sprintf("value exceeds %d bytes", MaxValueBytes)}
	}
	if value == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM widget_kv WHERE install_id = ? AND panel_id = ? AND key = ?`,
			installID, panelID, key)
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM widget_kv WHERE install_id = ? AND panel_id = ? AND key = ?`,
		installID, panelID, key).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM widget_kv WHERE install_id = ? AND panel_id = ?`,
			installID, panelID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxKeysPerPane {
			return &LimitError{What: "keys", Limit: MaxKeysPerPane, Message: fmt.Sprintf("widget already has %d keys", MaxKeysPerPane)}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO widget_kv(install_id, panel_id, key, value, updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(install_id, panel_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		installID, panelID, key, value, store.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// KVList returns every key/value of a widget.
func (s *Store) KVList(ctx context.Context, installID, panelID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM widget_kv WHERE install_id = ? AND panel_id = ?`,
		installID, panelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// DeleteInstall removes an install's overlay and all its widget storage.
func (s *Store) DeleteInstall(ctx context.Context, installID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM panel_overlays WHERE install_id = ?`, installID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM widget_kv WHERE install_id = ?`, installID); err != nil {
		return err
	}
	return tx.Commit()
}
