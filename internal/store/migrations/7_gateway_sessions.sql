-- Schema v7: gateway sessions (browser access to mounts after the gate page).
-- The cookie holds a random token; only its hash is stored. A session acts
-- as its key (re-checked on every use) or its account, for one mount.

CREATE TABLE gateway_sessions (
    token_hash TEXT PRIMARY KEY,
    id         TEXT NOT NULL UNIQUE,
    account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    key_id     TEXT,                       -- NULL: signed in with an llbox account
    mount      TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX gateway_sessions_expiry ON gateway_sessions(expires_at);
