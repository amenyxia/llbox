package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// GatewaySessionTTL bounds a gateway (mount) browser session.
const GatewaySessionTTL = 12 * time.Hour

// CreateGatewaySession starts a browser session for one mount, acting as p
// (a key or an account). It returns the cookie token (only its hash is
// stored). A key's session never outlives the key.
func (s *Service) CreateGatewaySession(ctx context.Context, p *Principal, mount string) (string, time.Time, error) {
	if p == nil || mount == "" {
		return "", time.Time{}, ErrInvalidCredentials
	}
	now := s.now()
	exp := now.Add(GatewaySessionTTL)
	var keyID any
	if p.Kind == "key" {
		keyID = p.KeyID
		k, err := s.GetKey(ctx, p.KeyID)
		if err != nil {
			return "", time.Time{}, err
		}
		if k.ExpiresAt != nil && k.ExpiresAt.Before(exp) {
			exp = *k.ExpiresAt
		}
	}
	token := randToken()
	_, err := s.db.ExecContext(ctx, `INSERT INTO gateway_sessions(token_hash, id, account_id, key_id, mount, created_at, expires_at)
		VALUES(?,?,?,?,?,?,?)`, sha256Hex(token), randID("gws_", 16), p.AccountID, keyID, mount, now.UnixMilli(), exp.UnixMilli())
	if err != nil {
		return "", time.Time{}, err
	}
	return token, exp, nil
}

// ResolveGatewaySession maps a gateway cookie for mount to its principal,
// re-checking the key (revoked, expired, IP allowlist) or account (disabled)
// on every use.
func (s *Service) ResolveGatewaySession(ctx context.Context, token, mount, ip string) (*Principal, error) {
	if token == "" {
		return nil, ErrInvalidCredentials
	}
	var (
		accountID, sessMount, username, role string
		keyID                                sql.NullString
		exp                                  int64
		dis                                  int
	)
	err := s.db.QueryRowContext(ctx, `SELECT g.account_id, g.key_id, g.mount, g.expires_at, a.username, a.role, a.disabled
		FROM gateway_sessions g JOIN accounts a ON a.id = g.account_id WHERE g.token_hash = ?`, sha256Hex(token)).
		Scan(&accountID, &keyID, &sessMount, &exp, &username, &role, &dis)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidCredentials
	} else if err != nil {
		return nil, err
	}
	if sessMount != mount {
		return nil, ErrInvalidCredentials
	}
	if dis != 0 || !s.now().Before(msToTime(exp)) {
		_ = s.RevokeGatewaySession(ctx, token)
		return nil, ErrInvalidCredentials
	}
	if keyID.Valid {
		var revoked, expires *int64
		err := s.db.QueryRowContext(ctx, `SELECT revoked_at, expires_at FROM api_keys WHERE id = ?`, keyID.String).Scan(&revoked, &expires)
		if errors.Is(err, sql.ErrNoRows) || revoked != nil || (expires != nil && s.now().UnixMilli() >= *expires) {
			_ = s.RevokeGatewaySession(ctx, token)
			return nil, ErrInvalidCredentials
		} else if err != nil {
			return nil, err
		}
		return s.keyPrincipal(ctx, keyID.String, username, role, ip)
	}
	caps, err := s.RoleCaps(ctx, role)
	if err != nil {
		return nil, err
	}
	return &Principal{Kind: "account", AccountID: accountID, Username: username, Role: role, Caps: caps}, nil
}

// RevokeGatewaySession ends a gateway session (sign-out).
func (s *Service) RevokeGatewaySession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM gateway_sessions WHERE token_hash = ?`, sha256Hex(token))
	return err
}

// PruneGatewaySessions deletes expired gateway sessions.
func (s *Service) PruneGatewaySessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM gateway_sessions WHERE expires_at <= ?`, s.now().UnixMilli())
	return err
}
