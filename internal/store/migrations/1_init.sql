-- Schema v1: identity, access, and request history.
-- Timestamps are Unix milliseconds. JSON columns hold small documents.

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE roles (
    name         TEXT PRIMARY KEY,
    description  TEXT NOT NULL DEFAULT '',
    capabilities TEXT NOT NULL,              -- JSON array of capability names
    builtin      INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL
);

CREATE TABLE accounts (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
    password_hash TEXT NOT NULL,
    role          TEXT NOT NULL REFERENCES roles(name) ON UPDATE CASCADE,
    disabled      INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    last_login_at INTEGER
);

CREATE TABLE sessions (
    id           TEXT PRIMARY KEY,            -- public id (for listing / revoking)
    token_hash   TEXT NOT NULL UNIQUE,        -- sha256 of the cookie token
    account_id   TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    csrf         TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,           -- absolute lifetime
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_account ON sessions(account_id);

CREATE TABLE api_keys (
    id           TEXT PRIMARY KEY,            -- the <id> in llb_<id>_<secret>
    name         TEXT NOT NULL,
    secret_hash  TEXT NOT NULL,               -- sha256 of <secret>
    secret_hint  TEXT NOT NULL DEFAULT '',    -- first 4 chars of <secret>, for display
    owner_id     TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    grants       TEXT NOT NULL,               -- JSON: models, protocols, mounts, nodes, capabilities
    limits       TEXT NOT NULL DEFAULT '{}',  -- JSON (enforced from phase 5)
    allow_cidrs  TEXT NOT NULL DEFAULT '[]',  -- JSON array
    expires_at   INTEGER,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER,
    last_used_ip TEXT NOT NULL DEFAULT '',
    revoked_at   INTEGER
);
CREATE INDEX api_keys_owner ON api_keys(owner_id);

CREATE TABLE request_history (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    ts          INTEGER NOT NULL,
    port        TEXT NOT NULL,                -- llbox | gateway | mesh
    actor_kind  TEXT NOT NULL,                -- anonymous | account | key | node
    actor_id    TEXT NOT NULL DEFAULT '',
    actor_name  TEXT NOT NULL DEFAULT '',
    ip          TEXT NOT NULL DEFAULT '',
    method      TEXT NOT NULL,
    path        TEXT NOT NULL,
    operation   TEXT NOT NULL DEFAULT '',
    target      TEXT NOT NULL DEFAULT '',
    status      INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    summary     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX request_history_ts ON request_history(ts);
CREATE INDEX request_history_actor ON request_history(actor_kind, actor_id, ts);
