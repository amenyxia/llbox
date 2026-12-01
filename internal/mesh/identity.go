// Package mesh links one owner's llbox nodes into a single trust domain
// (DESIGN.md section 15): ed25519-signed node-to-node requests, pairing,
// advertised descriptors, last-writer-wins replication of shared records,
// G-counters for usage, and request forwarding.
package mesh

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Identity is this node's signing key.
type Identity struct {
	ID   string
	Pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	// Now stamps signed requests (nil = time.Now); tests inject a clock.
	Now func() time.Time
}

// NodeID derives the node id from its public key: "n" + 16 base32 chars of
// sha256(pub). Ids are therefore self-certifying.
func NodeID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "n" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:10]))
}

// LoadIdentity reads the node key from path, creating it (mode 0600) on
// first use. The file holds the base64 ed25519 seed.
func LoadIdentity(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, err
		}
		if err := writeExclusive(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n")); err != nil {
			return nil, fmt.Errorf("write node key: %w", err)
		}
		return identityFromSeed(seed), nil
	case err != nil:
		return nil, fmt.Errorf("read node key: %w", err)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("node key %s is corrupt", path)
	}
	return identityFromSeed(seed), nil
}

// NewIdentity returns a fresh in-memory identity (tests).
func NewIdentity() *Identity {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		panic(err)
	}
	return identityFromSeed(seed)
}

func identityFromSeed(seed []byte) *Identity {
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return &Identity{ID: NodeID(pub), Pub: pub, priv: priv}
}

// PublicKey returns the base64 public key.
func (id *Identity) PublicKey() string { return base64.StdEncoding.EncodeToString(id.Pub) }

// Fingerprint is a short human-checkable form of the public key.
func (id *Identity) Fingerprint() string { return Fingerprint(id.Pub) }

// Fingerprint formats sha256(pub) as four groups of four hex digits.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	h := fmt.Sprintf("%x", sum[:8])
	return h[0:4] + "-" + h[4:8] + "-" + h[8:12] + "-" + h[12:16]
}

// ParsePublicKey decodes a base64 ed25519 key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid public key")
	}
	return ed25519.PublicKey(b), nil
}

// writeExclusive creates path with owner-only permissions; it never
// overwrites (the data directory itself is secured by fsperm).
func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}
