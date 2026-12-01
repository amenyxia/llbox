-- Schema v9: temporary share links (DESIGN.md section 3.4).
-- Timestamps are Unix milliseconds. Content is snapshotted at creation:
-- blob is the bundle (secrets and local absolute paths already stripped),
-- sha256 its hex digest. Only the sha256 of the 128-bit token is stored.
-- Share records are mesh-replicated (section 15): hlc + origin are the
-- last-writer-wins stamp, deleted_at a tombstone. downloads is node-local.

CREATE TABLE shares (
    id            TEXT PRIMARY KEY,
    token_hash    TEXT NOT NULL UNIQUE,
    kind          TEXT NOT NULL,              -- recipe | bundle | model
    title         TEXT NOT NULL,
    blob          BLOB NOT NULL,
    sha256        TEXT NOT NULL,
    created_by    TEXT NOT NULL,              -- account id
    created_at    INTEGER NOT NULL,
    expires_at    INTEGER NOT NULL,
    max_downloads INTEGER NOT NULL DEFAULT 0, -- 0 = unlimited
    downloads     INTEGER NOT NULL DEFAULT 0,
    revoked_at    INTEGER,
    hlc           TEXT NOT NULL DEFAULT '',
    origin        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX shares_expires ON shares(expires_at);
