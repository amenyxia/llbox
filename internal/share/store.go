package share

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

// Share link limits.
const (
	DefaultTTL = 24 * time.Hour
	MaxTTL     = 30 * 24 * time.Hour
	// PruneAfter is how long an expired or revoked share is kept before deletion.
	PruneAfter = 7 * 24 * time.Hour
	tokenLen   = 22 // base64url of 16 random bytes, unpadded
)

var (
	// ErrNotFound: no such share (or a malformed token).
	ErrNotFound = errors.New("share not found")
	// ErrGone: the share exists but expired, was revoked or ran out of downloads.
	ErrGone = errors.New("share is no longer available")
	// ErrForbidden: caller may not change this share.
	ErrForbidden = errors.New("not allowed to change this share")
)

// Record is one share row, with every column, JSON-serializable so mesh
// replication can ship it. Downloads is node-local and is not overwritten
// by Upsert on an existing row.
type Record struct {
	ID           string `json:"id"`
	TokenHash    string `json:"token_hash"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Blob         []byte `json:"blob"`
	SHA256       string `json:"sha256"`
	CreatedBy    string `json:"created_by"`
	CreatedAt    int64  `json:"created_at"`
	ExpiresAt    int64  `json:"expires_at"`
	MaxDownloads int    `json:"max_downloads"`
	Downloads    int    `json:"downloads"`
	RevokedAt    *int64 `json:"revoked_at,omitempty"`
	HLC          string `json:"hlc"`
	Origin       string `json:"origin"`
}

// Status of a share at time now: active, expired, revoked or exhausted.
func (r *Record) Status(now time.Time) string {
	switch {
	case r.RevokedAt != nil:
		return "revoked"
	case now.UnixMilli() >= r.ExpiresAt:
		return "expired"
	case r.MaxDownloads > 0 && r.Downloads >= r.MaxDownloads:
		return "exhausted"
	}
	return "active"
}

// Summary is a Record without its blob or token hash, for listings.
type Summary struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	SHA256       string `json:"sha256"`
	Size         int    `json:"size"`
	CreatedBy    string `json:"created_by"`
	CreatedAt    int64  `json:"created_at"`
	ExpiresAt    int64  `json:"expires_at"`
	MaxDownloads int    `json:"max_downloads"`
	Downloads    int    `json:"downloads"`
	RevokedAt    *int64 `json:"revoked_at,omitempty"`
	Status       string `json:"status"`
	Origin       string `json:"origin"`
}

// Store persists shares. Origin identifies this node in the (hlc, origin)
// last-writer-wins stamp; Stamp produces the hlc (a placeholder until mesh
// provides a real hybrid logical clock). Stamps compare as strings.
type Store struct {
	db     *store.DB
	origin string
	stamp  func() string
	now    func() time.Time

	// OnChange is called with a share id after it is created or revoked
	// here (mesh capture). Set it before serving.
	OnChange func(id string)
}

func (s *Store) changed(id string) {
	if s.OnChange != nil {
		s.OnChange(id)
	}
}

// NewStore builds a Store. A nil stamp uses a wall-clock stamp.
func NewStore(db *store.DB, origin string, stamp func() string) *Store {
	if stamp == nil {
		stamp = WallStamp()
	}
	return &Store{db: db, origin: origin, stamp: stamp, now: time.Now}
}

// SetClock replaces the clock the store reads (tests move time forward
// instead of sleeping until a link expires).
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// WallStamp returns a monotonic, fixed-width, lexicographically sortable
// stamp from the wall clock.
func WallStamp() func() string {
	var mu sync.Mutex
	var last int64
	var n int
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		ms := time.Now().UnixMilli()
		if ms <= last {
			n++
		} else {
			last, n = ms, 0
		}
		return fmt.Sprintf("%015d-%05d", last, n)
	}
}

// HashToken returns the stored form of a token.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// ValidToken reports whether s has the shape of a share token (cheap
// rejection of junk before touching the database).
func ValidToken(s string) bool {
	if len(s) != tokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func newID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "shr_" + hex.EncodeToString(b[:]), nil
}

// CreateParams describes a new share.
type CreateParams struct {
	Kind         string
	Title        string
	Blob         []byte // bundle JSON, already sanitized
	CreatedBy    string
	TTL          time.Duration // 0 = DefaultTTL; capped at MaxTTL
	MaxDownloads int           // 0 = unlimited
}

// Create snapshots a share and returns it with its token, which is not
// stored and cannot be recovered later.
func (s *Store) Create(ctx context.Context, p CreateParams) (*Record, string, error) {
	if len(p.Blob) == 0 {
		return nil, "", errors.New("empty share")
	}
	if p.TTL <= 0 {
		p.TTL = DefaultTTL
	}
	if p.TTL > MaxTTL {
		return nil, "", fmt.Errorf("expires_in may be at most %d seconds", int(MaxTTL.Seconds()))
	}
	if p.MaxDownloads < 0 || p.MaxDownloads > 1_000_000 {
		return nil, "", errors.New("max_downloads out of range")
	}
	token, err := newToken()
	if err != nil {
		return nil, "", err
	}
	id, err := newID()
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(p.Blob)
	now := s.now()
	rec := &Record{
		ID: id, TokenHash: HashToken(token), Kind: p.Kind, Title: p.Title, Blob: p.Blob,
		SHA256: hex.EncodeToString(sum[:]), CreatedBy: p.CreatedBy, CreatedAt: now.UnixMilli(),
		ExpiresAt: now.Add(p.TTL).UnixMilli(), MaxDownloads: p.MaxDownloads,
		HLC: s.stamp(), Origin: s.origin,
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO shares(`+cols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.TokenHash, rec.Kind, rec.Title, rec.Blob, rec.SHA256, rec.CreatedBy, rec.CreatedAt,
		rec.ExpiresAt, rec.MaxDownloads, rec.Downloads, rec.RevokedAt, rec.HLC, rec.Origin); err != nil {
		return nil, "", err
	}
	s.changed(rec.ID)
	return rec, token, nil
}

const cols = `id, token_hash, kind, title, blob, sha256, created_by, created_at, expires_at, max_downloads, downloads, revoked_at, hlc, origin`

func scan(r interface{ Scan(...any) error }) (*Record, error) {
	var rec Record
	var rev sql.NullInt64
	if err := r.Scan(&rec.ID, &rec.TokenHash, &rec.Kind, &rec.Title, &rec.Blob, &rec.SHA256, &rec.CreatedBy,
		&rec.CreatedAt, &rec.ExpiresAt, &rec.MaxDownloads, &rec.Downloads, &rev, &rec.HLC, &rec.Origin); err != nil {
		return nil, err
	}
	if rev.Valid {
		v := rev.Int64
		rec.RevokedAt = &v
	}
	return &rec, nil
}

// Get returns a share by id.
func (s *Store) Get(ctx context.Context, id string) (*Record, error) {
	rec, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM shares WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return rec, err
}

// Open resolves a token to its share. With count set it atomically consumes
// one download (raw fetches); otherwise it only checks availability (the
// landing page). Unknown tokens give ErrNotFound; expired, revoked or
// exhausted ones ErrGone.
func (s *Store) Open(ctx context.Context, token string, count bool) (*Record, error) {
	if !ValidToken(token) {
		return nil, ErrNotFound
	}
	hash := HashToken(token)
	if count {
		now := s.now().UnixMilli()
		res, err := s.db.ExecContext(ctx, `UPDATE shares SET downloads = downloads + 1
			WHERE token_hash = ? AND revoked_at IS NULL AND expires_at > ? AND (max_downloads = 0 OR downloads < max_downloads)`, hash, now)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return s.statusErr(ctx, hash)
		}
	}
	rec, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM shares WHERE token_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !count && rec.Status(s.now()) != "active" {
		return nil, ErrGone
	}
	return rec, nil
}

func (s *Store) statusErr(ctx context.Context, hash string) (*Record, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM shares WHERE token_hash = ?`, hash).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrGone
}

// Summarize renders r for listings.
func (s *Store) Summarize(r *Record) Summary {
	return Summary{ID: r.ID, Kind: r.Kind, Title: r.Title, SHA256: r.SHA256, Size: len(r.Blob), CreatedBy: r.CreatedBy,
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, MaxDownloads: r.MaxDownloads, Downloads: r.Downloads,
		RevokedAt: r.RevokedAt, Status: r.Status(s.now()), Origin: r.Origin}
}

// List returns shares newest first; owner "" lists everyone's.
func (s *Store) List(ctx context.Context, owner string) ([]Summary, error) {
	q := `SELECT ` + cols + ` FROM shares`
	var args []any
	if owner != "" {
		q += ` WHERE created_by = ?`
		args = append(args, owner)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Summary{}
	for rows.Next() {
		rec, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s.Summarize(rec))
	}
	return out, rows.Err()
}

// Revoke ends a share. Only its creator may, unless any is set.
func (s *Store) Revoke(ctx context.Context, id, by string, any bool) error {
	rec, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if !any && rec.CreatedBy != by {
		return ErrForbidden
	}
	if rec.RevokedAt != nil {
		return nil
	}
	if _, err = s.db.ExecContext(ctx, `UPDATE shares SET revoked_at = ?, hlc = ?, origin = ? WHERE id = ?`,
		s.now().UnixMilli(), s.stamp(), s.origin, id); err != nil {
		return err
	}
	s.changed(id)
	return nil
}

// Prune deletes shares that ended more than PruneAfter ago.
func (s *Store) Prune(ctx context.Context) (int64, error) {
	cutoff := s.now().Add(-PruneAfter).UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM shares WHERE expires_at < ? OR revoked_at < ?`, cutoff, cutoff)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM shares WHERE expires_at < ? OR revoked_at < ?`, cutoff, cutoff)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		s.changed(id)
	}
	return n, nil
}

// All returns every record (blobs included), for mesh replication.
func (s *Store) All(ctx context.Context) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM shares ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		rec, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, rows.Err()
}

// Upsert applies a replicated record if its (hlc, origin) stamp is newer
// than the stored one (or the share is unknown) and reports whether it was
// applied. The local download counter is preserved.
func (s *Store) Upsert(ctx context.Context, r Record) (bool, error) {
	if r.ID == "" || r.TokenHash == "" || len(r.Blob) == 0 || !strings.HasPrefix(r.ID, "shr_") {
		return false, errors.New("invalid share record")
	}
	if sum := sha256.Sum256(r.Blob); hex.EncodeToString(sum[:]) != r.SHA256 {
		return false, errors.New("share record: sha256 does not match blob")
	}
	// Do not re-insert shares that are already past the prune cutoff.
	cutoff := s.now().Add(-PruneAfter).UnixMilli()
	if r.ExpiresAt < cutoff || (r.RevokedAt != nil && *r.RevokedAt < cutoff) {
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM shares WHERE id = ?`, r.ID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO shares(`+cols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET token_hash=excluded.token_hash, kind=excluded.kind, title=excluded.title,
			blob=excluded.blob, sha256=excluded.sha256, created_by=excluded.created_by, created_at=excluded.created_at,
			expires_at=excluded.expires_at, max_downloads=excluded.max_downloads, revoked_at=excluded.revoked_at,
			hlc=excluded.hlc, origin=excluded.origin
		WHERE excluded.hlc > shares.hlc OR (excluded.hlc = shares.hlc AND excluded.origin > shares.origin)`,
		r.ID, r.TokenHash, r.Kind, r.Title, r.Blob, r.SHA256, r.CreatedBy, r.CreatedAt, r.ExpiresAt,
		r.MaxDownloads, r.Downloads, r.RevokedAt, r.HLC, r.Origin)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
