package secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/amenyxia/llbox/internal/store"
)

func newDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func open(t *testing.T) (*Store, *store.DB, string) {
	t.Helper()
	db := newDB(t)
	kp := filepath.Join(t.TempDir(), "sub", "master.key")
	s, err := Open(db, kp)
	if err != nil {
		t.Fatal(err)
	}
	return s, db, kp
}

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, db, kp := open(t)
	tests := []struct{ name, value string }{
		{"hf.token", "hf_abc123"},
		{"unicode", "pässwörd-日本語"},
		{"long", string(bytes.Repeat([]byte("x"), 10000))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Set(ctx, tc.name, tc.value); err != nil {
				t.Fatal(err)
			}
			got, err := s.Get(ctx, tc.name)
			if err != nil || got != tc.value {
				t.Fatalf("Get = %q, %v", got, err)
			}
			if ok, _ := s.Has(ctx, tc.name); !ok {
				t.Fatal("Has = false")
			}
		})
	}
	// Plaintext must not appear in the DB.
	var ct []byte
	if err := db.QueryRow(`SELECT ciphertext FROM secrets WHERE name='hf.token'`).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("hf_abc123")) {
		t.Fatal("ciphertext contains plaintext")
	}
	// Overwrite uses a fresh nonce.
	var n1, n2 []byte
	db.QueryRow(`SELECT nonce FROM secrets WHERE name='hf.token'`).Scan(&n1)
	s.Set(ctx, "hf.token", "hf_abc123")
	db.QueryRow(`SELECT nonce FROM secrets WHERE name='hf.token'`).Scan(&n2)
	if bytes.Equal(n1, n2) {
		t.Fatal("nonce reused")
	}
	names, err := s.List(ctx)
	if err != nil || len(names) != 3 || names[0] != "hf.token" {
		t.Fatalf("List = %v, %v", names, err)
	}
	// Deleting via empty value.
	if err := s.Set(ctx, "hf.token", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "hf.token"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if ok, _ := s.Has(ctx, "hf.token"); ok {
		t.Fatal("Has after delete")
	}
	if err := s.Set(ctx, "", "x"); err == nil {
		t.Fatal("empty name accepted")
	}
	// Reopen with the same key file.
	s2, err := Open(db, kp)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s2.Get(ctx, "unicode"); err != nil || got != "pässwörd-日本語" {
		t.Fatalf("reopen Get = %q, %v", got, err)
	}
}

func TestWrongKeyAndTamper(t *testing.T) {
	ctx := context.Background()
	s, db, _ := open(t)
	if err := s.Set(ctx, "a", "secret-a"); err != nil {
		t.Fatal(err)
	}
	other, err := Open(db, filepath.Join(t.TempDir(), "other.key"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Get(ctx, "a"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong key: %v", err)
	}
	tests := []struct {
		name string
		sql  string
	}{
		{"flip ciphertext", `UPDATE secrets SET ciphertext = X'00' || substr(ciphertext, 2) WHERE name='a'`},
		{"bad nonce length", `UPDATE secrets SET nonce = X'0102' WHERE name='a'`},
		{"truncated", `UPDATE secrets SET ciphertext = substr(ciphertext, 1, 3) WHERE name='a'`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s.Set(ctx, "a", "secret-a")
			if _, err := db.Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Get(ctx, "a"); !errors.Is(err, ErrDecrypt) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestAADBinding(t *testing.T) {
	ctx := context.Background()
	s, db, _ := open(t)
	s.Set(ctx, "a", "value-a")
	s.Set(ctx, "b", "value-b")
	if _, err := db.Exec(`UPDATE secrets SET nonce=(SELECT nonce FROM secrets WHERE name='a'), ciphertext=(SELECT ciphertext FROM secrets WHERE name='a') WHERE name='b'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "b"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("swapped row decrypted: %v", err)
	}
	if got, err := s.Get(ctx, "a"); err != nil || got != "value-a" {
		t.Fatalf("a = %q, %v", got, err)
	}
}

func TestKeyFile(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	tests := []struct {
		name    string
		prep    func(p string)
		wantErr bool
	}{
		{"created", func(string) {}, false},
		{"short key rejected", func(p string) { os.WriteFile(p, []byte("short"), 0o600) }, true},
		{"valid existing", func(p string) { os.WriteFile(p, bytes.Repeat([]byte{7}, KeySize), 0o600) }, false},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, string(rune('a'+i))+".key")
			tc.prep(p)
			_, err := Open(db, p)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err == nil {
				b, _ := os.ReadFile(p)
				if len(b) != KeySize {
					t.Fatalf("key len %d", len(b))
				}
				if runtime.GOOS != "windows" {
					st, _ := os.Stat(p)
					if st.Mode().Perm() != 0o600 && tc.name == "created" {
						t.Fatalf("mode %v", st.Mode().Perm())
					}
				}
			}
		})
	}
}
