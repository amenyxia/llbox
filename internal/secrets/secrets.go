// Package secrets stores named secrets (API tokens, HF tokens) encrypted at
// rest. Values are sealed with AES-256-GCM under a master key that lives in a
// separate 0600 file outside the database, so a leaked database copy alone
// reveals nothing. Values and the key are never logged or returned in errors.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/amenyxia/llbox/internal/store"
)

// KeySize is the master key length in bytes (AES-256).
const KeySize = 32

var (
	// ErrNotFound is returned by Get when no secret has the name.
	ErrNotFound = errors.New("secret not found")
	// ErrDecrypt is returned when a stored secret fails authentication: the
	// master key is wrong or the row was tampered with or moved.
	ErrDecrypt = errors.New("secret cannot be decrypted (wrong master key or tampered data)")
)

// Store reads and writes encrypted secrets.
type Store struct {
	db   *store.DB
	aead cipher.AEAD
}

// Open loads the master key from keyPath, creating a random one (mode 0600)
// if the file does not exist.
func Open(db *store.DB, keyPath string) (*Store, error) {
	key, err := loadOrCreateKey(keyPath)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secrets: cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: gcm: %w", err)
	}
	return &Store{db: db, aead: aead}, nil
}

func loadOrCreateKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err == nil {
		return checkKey(path, key)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("secrets: read master key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("secrets: create key dir: %w", err)
	}
	key = make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("secrets: generate master key: %w", err)
	}
	// O_EXCL so two processes racing to create the key cannot clobber each
	// other: the loser reads the winner's file instead.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			existing, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil, fmt.Errorf("secrets: read master key: %w", rerr)
			}
			return checkKey(path, existing)
		}
		return nil, fmt.Errorf("secrets: create master key: %w", err)
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		os.Remove(path)
		return nil, fmt.Errorf("secrets: write master key: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return nil, fmt.Errorf("secrets: write master key: %w", err)
	}
	return key, nil
}

func checkKey(path string, key []byte) ([]byte, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secrets: master key %s must be %d bytes, found %d", path, KeySize, len(key))
	}
	return key, nil
}

// Set encrypts and stores value under name with a fresh nonce; the name is
// bound as additional authenticated data so rows cannot be swapped between
// names. An empty value deletes the secret.
func (s *Store) Set(ctx context.Context, name, value string) error {
	if name == "" {
		return errors.New("secrets: name is required")
	}
	if value == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM secrets WHERE name = ?`, name)
		return err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("secrets: nonce: %w", err)
	}
	ct := s.aead.Seal(nil, nonce, []byte(value), []byte(name))
	_, err := s.db.ExecContext(ctx, `INSERT INTO secrets(name, nonce, ciphertext, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET nonce=excluded.nonce, ciphertext=excluded.ciphertext, updated_at=excluded.updated_at`,
		name, nonce, ct, store.Now())
	return err
}

// Get decrypts the secret called name. It returns ErrNotFound if unset and
// ErrDecrypt if authentication fails.
func (s *Store) Get(ctx context.Context, name string) (string, error) {
	var nonce, ct []byte
	err := s.db.QueryRowContext(ctx, `SELECT nonce, ciphertext FROM secrets WHERE name = ?`, name).Scan(&nonce, &ct)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if len(nonce) != s.aead.NonceSize() {
		return "", ErrDecrypt
	}
	pt, err := s.aead.Open(nil, nonce, ct, []byte(name))
	if err != nil {
		return "", ErrDecrypt
	}
	return string(pt), nil
}

// Has reports whether a secret called name exists, without decrypting it.
func (s *Store) Has(ctx context.Context, name string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM secrets WHERE name = ?`, name).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// List returns the names of all stored secrets (never values), sorted.
func (s *Store) List(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM secrets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}
