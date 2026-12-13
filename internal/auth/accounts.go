package auth

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Account is a human user of the node.
type Account struct {
	ID, Username, Role   string
	Disabled             bool
	CreatedAt, UpdatedAt time.Time
	LastLoginAt          *time.Time
}

// AccountPatch selects fields to change; nil fields are left alone.
type AccountPatch struct {
	Role     *string
	Disabled *bool
}

var usernameRE = regexp.MustCompile(`^[a-zA-Z0-9_.-]{3,32}$`)

const accountCols = `id, username, role, disabled, created_at, updated_at, last_login_at`

func scanAccount(r rowScanner) (*Account, error) {
	var (
		a         Account
		dis       int
		cr, up    int64
		lastLogin *int64
	)
	if err := r.Scan(&a.ID, &a.Username, &a.Role, &dis, &cr, &up, &lastLogin); err != nil {
		return nil, err
	}
	a.Disabled = dis != 0
	a.CreatedAt, a.UpdatedAt, a.LastLoginAt = msToTime(cr), msToTime(up), msPtr(lastLogin)
	return &a, nil
}

func validateUsername(u string) error {
	if !usernameRE.MatchString(u) {
		return &ValidationError{"username", "must be 3-32 characters of letters, digits, _ . or -"}
	}
	return nil
}

// CreateAccount creates an account with the given role.
func (s *Service) CreateAccount(ctx context.Context, username, password, role string) (*Account, error) {
	if err := validateUsername(username); err != nil {
		return nil, err
	}
	if err := CheckPasswordPolicy(password); err != nil {
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, err := s.insertAccount(ctx, tx, username, hash, role)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.changed("account", a.ID)
	return a, nil
}

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func (s *Service) insertAccount(ctx context.Context, tx execer, username, hash, role string) (*Account, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM roles WHERE name = ?`, role).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ValidationError{"role", "unknown role"}
	} else if err != nil {
		return nil, err
	}
	id := randID("acc_", 16)
	now := s.nowMs()
	if _, err := tx.ExecContext(ctx, `INSERT INTO accounts(id, username, password_hash, role, disabled, created_at, updated_at)
		VALUES(?,?,?,?,0,?,?)`, id, username, hash, role, now, now); err != nil {
		if isUnique(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	return &Account{ID: id, Username: username, Role: role, CreatedAt: msToTime(now), UpdatedAt: msToTime(now)}, nil
}

// GetAccount returns an account by ID.
func (s *Service) GetAccount(ctx context.Context, id string) (*Account, error) {
	a, err := scanAccount(s.db.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// ListAccounts returns all accounts ordered by username.
func (s *Service) ListAccounts(ctx context.Context) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accountCols+` FROM accounts ORDER BY username COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// otherEnabledOwners counts enabled owners excluding id.
func otherEnabledOwners(ctx context.Context, tx execer, id string) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE role='owner' AND disabled=0 AND id <> ?`, id).Scan(&n)
	return n, err
}

// UpdateAccount changes role and/or disabled state. Demoting or disabling the
// last enabled owner is refused so the node can never lock itself out.
func (s *Service) UpdateAccount(ctx context.Context, id string, p AccountPatch) (*Account, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cur, err := scanAccount(tx.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	newRole, newDis := cur.Role, cur.Disabled
	if p.Role != nil {
		newRole = *p.Role
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM roles WHERE name = ?`, newRole).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &ValidationError{"role", "unknown role"}
		} else if err != nil {
			return nil, err
		}
	}
	if p.Disabled != nil {
		newDis = *p.Disabled
	}
	wasOwner := cur.Role == "owner" && !cur.Disabled
	willOwner := newRole == "owner" && !newDis
	if wasOwner && !willOwner {
		n, err := otherEnabledOwners(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, ErrLastOwner
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET role=?, disabled=?, updated_at=? WHERE id=?`,
		newRole, boolInt(newDis), s.nowMs(), id); err != nil {
		return nil, err
	}
	if newDis && !cur.Disabled {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ?`, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.changed("account", id)
	return s.GetAccount(ctx, id)
}

// SetPassword replaces the password and revokes all the account's sessions.
func (s *Service) SetPassword(ctx context.Context, id, newPassword string) error {
	if err := CheckPasswordPolicy(newPassword); err != nil {
		return err
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE accounts SET password_hash=?, updated_at=? WHERE id=?`, hash, s.nowMs(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed("account", id)
	return nil
}

// DeleteAccount removes an account (sessions and keys cascade).
func (s *Service) DeleteAccount(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := scanAccount(tx.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if cur.Role == "owner" && !cur.Disabled {
		n, err := otherEnabledOwners(ctx, tx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrLastOwner
		}
	}
	// The account's keys go with it (ON DELETE CASCADE); collect them so
	// their removal replicates too.
	var keyIDs []string
	rows, err := tx.QueryContext(ctx, `SELECT id FROM api_keys WHERE owner_id = ?`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		keyIDs = append(keyIDs, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, k := range keyIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM key_limits WHERE key_id = ?`, k); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, k := range keyIDs {
		s.changed("key_limits", k)
		s.changed("key", k)
	}
	s.changed("account", id)
	return nil
}

var (
	dummyOnce sync.Once
	dummyHash string
)

// burnHash spends one verification so unknown usernames cost the same time
// as known ones.
func burnHash(pw string) {
	dummyOnce.Do(func() { dummyHash, _ = HashPassword("llbox-dummy-password") })
	_, _ = VerifyPassword(dummyHash, pw)
}

// Input bounds checked before any work in Authenticate (the policy limits
// are 32 and 256; anything longer cannot match an account).
const (
	maxUsernameLen = 32
	maxPasswordLen = 256
)

// Authenticate verifies credentials, applying per-IP and per-user lockout.
func (s *Service) Authenticate(ctx context.Context, username, password, ip string) (*Account, error) {
	if len(username) > maxUsernameLen || len(password) > maxPasswordLen {
		// Can't be valid; reject before it reaches limiter keys or logs.
		return nil, ErrInvalidCredentials
	}
	// Lockout is keyed per IP and per (user, IP), so an attacker can't lock
	// the owner out from elsewhere; a much looser per-user limit still stops
	// guessing distributed over many addresses.
	lip, user := limiterIP(ip), strings.ToLower(username)
	ipKey, userIPKey, userKey := "ip:"+lip, "user:"+user+"|"+lip, "user:"+user
	var wait time.Duration
	for _, c := range []struct {
		l *Limiter
		k string
	}{{s.lim, ipKey}, {s.lim, userIPKey}, {s.userLim, userKey}} {
		if d, ok := c.l.Check(c.k); !ok && d > wait {
			wait = d
		}
	}
	if wait > 0 {
		return nil, &LockedError{RetryAfter: wait}
	}
	fail := func() (*Account, error) {
		s.lim.Fail(ipKey)
		s.lim.Fail(userIPKey)
		s.userLim.Fail(userKey)
		return nil, ErrInvalidCredentials
	}
	var (
		a    *Account
		hash string
	)
	row := s.db.QueryRowContext(ctx, `SELECT `+accountCols+`, password_hash FROM accounts WHERE username = ?`, username)
	var (
		dis       int
		cr, up    int64
		lastLogin *int64
		acc       Account
	)
	err := row.Scan(&acc.ID, &acc.Username, &acc.Role, &dis, &cr, &up, &lastLogin, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		burnHash(password)
		return fail()
	} else if err != nil {
		return nil, err
	}
	acc.Disabled = dis != 0
	acc.CreatedAt, acc.UpdatedAt, acc.LastLoginAt = msToTime(cr), msToTime(up), msPtr(lastLogin)
	a = &acc
	ok, err := VerifyPassword(hash, password)
	if err != nil || !ok || a.Disabled {
		return fail()
	}
	// Reset only the account's counter. Resetting the IP counter would let
	// anyone holding one valid account clear it between guesses at others;
	// the IP lock instead decays on its own.
	s.lim.Success(userIPKey)
	s.userLim.Success(userKey)
	now := s.nowMs()
	if _, err := s.db.ExecContext(ctx, `UPDATE accounts SET last_login_at=? WHERE id=?`, now, a.ID); err != nil {
		return nil, err
	}
	t := msToTime(now)
	a.LastLoginAt = &t
	return a, nil
}
