-- Schema v5: secrets encrypted at rest (AES-256-GCM; name is the AAD).
-- The master key lives outside the database.

CREATE TABLE secrets (
    name       TEXT PRIMARY KEY,
    nonce      BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    updated_at INTEGER NOT NULL
);
