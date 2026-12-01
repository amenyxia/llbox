package auth

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const (
	setupKey      = "setup_code"
	setupTTL      = 24 * time.Hour
	crockford     = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	setupCodeLen  = 16
	setupLimitKey = "setup"
)

type setupRecord struct {
	Hash      string `json:"hash"`
	ExpiresAt int64  `json:"expires_at"`
}

// SetupNeeded is true iff no accounts exist.
func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&n); err != nil {
		return false, err
	}
	return n == 0, nil
}

// normalizeSetupCode canonicalises user input: case-, dash- and
// whitespace-insensitive, with Crockford's look-alike mappings.
func normalizeSetupCode(in string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(in) {
		switch r {
		case '-', ' ', '\t', '\n', '\r':
			continue
		case 'I', 'L':
			r = '1'
		case 'O':
			r = '0'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// IssueSetupCode creates (replacing any earlier) a one-time owner-setup code.
// Only a hash is stored, so the code is visible solely to whoever calls this
// (the node operator at the console).
func (s *Service) IssueSetupCode(ctx context.Context) (string, error) {
	need, err := s.SetupNeeded(ctx)
	if err != nil {
		return "", err
	}
	if !need {
		return "", ErrSetupNotNeeded
	}
	raw := randBytes(10) // 80 bits = exactly 16 base32 characters
	var bits uint
	var acc uint
	var chars []byte
	for _, by := range raw {
		acc = acc<<8 | uint(by)
		bits += 8
		for bits >= 5 {
			bits -= 5
			chars = append(chars, crockford[(acc>>bits)&31])
		}
	}
	code := string(chars[:setupCodeLen])
	rec, _ := json.Marshal(setupRecord{Hash: sha256Hex(code), ExpiresAt: s.now().Add(setupTTL).UnixMilli()})
	if err := s.db.SetSetting(ctx, setupKey, string(rec)); err != nil {
		return "", err
	}
	return code[0:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:16], nil
}

// CompleteSetup consumes the setup code and creates the first owner.
func (s *Service) CompleteSetup(ctx context.Context, code, username, password string) (*Account, error) {
	if wait, ok := s.setupLim.Check(setupLimitKey); !ok {
		return nil, &LockedError{RetryAfter: wait}
	}
	need, err := s.SetupNeeded(ctx)
	if err != nil {
		return nil, err
	}
	if !need {
		return nil, ErrSetupNotNeeded
	}
	if err := s.checkSetupCode(ctx, nil, code); err != nil {
		return nil, err
	}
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
	// Re-check inside the transaction: two racing completions must not both win.
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrSetupNotNeeded
	}
	if err := s.checkSetupCode(ctx, tx, code); err != nil {
		return nil, err
	}
	a, err := s.insertAccount(ctx, tx, username, hash, "owner")
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, setupKey); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.changed("account", a.ID)
	s.setupLim.Success(setupLimitKey)
	return a, nil
}

// checkSetupCode validates code against the stored record, counting
// failures in the limiter. tx may be nil.
func (s *Service) checkSetupCode(ctx context.Context, tx execer, code string) error {
	var raw string
	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, setupKey).Scan(&raw)
		if err != nil {
			raw = ""
		}
	} else {
		raw, err = s.db.Setting(ctx, setupKey)
		if err != nil {
			return err
		}
	}
	var rec setupRecord
	valid := raw != "" && json.Unmarshal([]byte(raw), &rec) == nil
	got := sha256Hex(normalizeSetupCode(code))
	match := hexEqual(got, rec.Hash) // always compared, even when invalid, to keep timing flat
	if !valid || !match || s.nowMs() > rec.ExpiresAt {
		s.setupLim.Fail(setupLimitKey)
		return ErrInvalidCredentials
	}
	return nil
}
