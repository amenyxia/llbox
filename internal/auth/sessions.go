package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// touchInterval throttles last_seen/last_used writes so a busy client does
// not turn every request into a DB write.
const touchInterval = time.Minute

// Session is a browser login session.
type Session struct {
	ID, AccountID, CSRF              string
	CreatedAt, LastSeenAt, ExpiresAt time.Time
	IP, UserAgent                    string
}

const sessionCols = `id, account_id, csrf, created_at, last_seen_at, expires_at, ip, user_agent`

func scanSession(r rowScanner) (*Session, error) {
	var (
		x          Session
		cr, ls, ex int64
	)
	if err := r.Scan(&x.ID, &x.AccountID, &x.CSRF, &cr, &ls, &ex, &x.IP, &x.UserAgent); err != nil {
		return nil, err
	}
	x.CreatedAt, x.LastSeenAt, x.ExpiresAt = msToTime(cr), msToTime(ls), msToTime(ex)
	return &x, nil
}

// CreateSession starts a session and returns the cookie token (shown once;
// only its hash is stored).
func (s *Service) CreateSession(ctx context.Context, accountID, ip, userAgent string) (string, *Session, error) {
	var dis int
	err := s.db.QueryRowContext(ctx, `SELECT disabled FROM accounts WHERE id = ?`, accountID).Scan(&dis)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	} else if err != nil {
		return "", nil, err
	}
	if dis != 0 {
		return "", nil, ErrInvalidCredentials
	}
	token := randToken()
	if len(userAgent) > 512 {
		userAgent = userAgent[:512]
	}
	now := s.now()
	sess := &Session{
		ID: randID("ses_", 16), AccountID: accountID, CSRF: randToken(),
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(s.lifetime),
		IP: ip, UserAgent: userAgent,
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sessions(id, token_hash, account_id, csrf, created_at, last_seen_at, expires_at, ip, user_agent)
		VALUES(?,?,?,?,?,?,?,?,?)`, sess.ID, sha256Hex(token), accountID, sess.CSRF,
		now.UnixMilli(), now.UnixMilli(), sess.ExpiresAt.UnixMilli(), ip, userAgent)
	if err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

// ResolveSession maps a cookie token to its principal.
func (s *Service) ResolveSession(ctx context.Context, token string) (*Principal, *Session, error) {
	if token == "" {
		return nil, nil, ErrInvalidCredentials
	}
	var (
		x                          Session
		cr, ls, ex                 int64
		username, role, storedHash string
		dis                        int
	)
	hash := sha256Hex(token)
	err := s.db.QueryRowContext(ctx, `SELECT s.id, s.account_id, s.csrf, s.created_at, s.last_seen_at, s.expires_at,
		s.ip, s.user_agent, s.token_hash, a.username, a.role, a.disabled
		FROM sessions s JOIN accounts a ON a.id = s.account_id WHERE s.token_hash = ?`, hash).
		Scan(&x.ID, &x.AccountID, &x.CSRF, &cr, &ls, &ex, &x.IP, &x.UserAgent, &storedHash, &username, &role, &dis)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrInvalidCredentials
	} else if err != nil {
		return nil, nil, err
	}
	if !hexEqual(hash, storedHash) {
		return nil, nil, ErrInvalidCredentials
	}
	now := s.now()
	x.CreatedAt, x.LastSeenAt, x.ExpiresAt = msToTime(cr), msToTime(ls), msToTime(ex)
	if dis != 0 || !now.Before(x.ExpiresAt) || now.Sub(x.LastSeenAt) > s.idle {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, x.ID)
		return nil, nil, ErrInvalidCredentials
	}
	if now.Sub(x.LastSeenAt) >= touchInterval {
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at=? WHERE id=?`, now.UnixMilli(), x.ID); err != nil {
			return nil, nil, err
		}
		x.LastSeenAt = now
	}
	caps, err := s.RoleCaps(ctx, role)
	if err != nil {
		return nil, nil, err
	}
	p := &Principal{Kind: "account", AccountID: x.AccountID, Username: username, Role: role, Caps: caps}
	return p, &x, nil
}

// ListSessions lists an account's live sessions, newest first.
func (s *Service) ListSessions(ctx context.Context, accountID string) ([]Session, error) {
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE account_id = ? AND expires_at > ? AND last_seen_at > ? ORDER BY created_at DESC`,
		accountID, now.UnixMilli(), now.Add(-s.idle).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

// RevokeSession deletes one of accountID's sessions.
func (s *Service) RevokeSession(ctx context.Context, accountID, sessionID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ? AND account_id = ?`, sessionID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeSessionToken deletes the session for a cookie token (logout). An
// unknown token is not an error: logout is idempotent.
func (s *Service) RevokeSessionToken(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, sha256Hex(token))
	return err
}

// RevokeAllSessions deletes all of an account's sessions except one (which
// may be "" to delete everything).
func (s *Service) RevokeAllSessions(ctx context.Context, accountID, exceptSessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ? AND id <> ?`, accountID, exceptSessionID)
	return err
}

// PruneSessions deletes expired and idle sessions.
func (s *Service) PruneSessions(ctx context.Context) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`,
		now.UnixMilli(), now.Add(-s.idle).UnixMilli())
	return err
}
