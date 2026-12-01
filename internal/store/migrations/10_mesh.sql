-- Schema v10: mesh (DESIGN.md section 15).
-- Timestamps are Unix milliseconds.

-- Pinned peers. A revoked peer's key is rejected everywhere; membership and
-- revocations themselves replicate as mesh_records of kind "peer".
CREATE TABLE mesh_peers (
    id         TEXT PRIMARY KEY,             -- node id (derived from public key)
    name       TEXT NOT NULL,
    url        TEXT NOT NULL,                -- base URL of the peer's llbox port
    public_key TEXT NOT NULL,                -- base64 ed25519
    added_at   INTEGER NOT NULL,
    revoked_at INTEGER,
    last_seen  INTEGER,
    last_error TEXT NOT NULL DEFAULT '',
    descriptor TEXT NOT NULL DEFAULT '{}'    -- latest advertised descriptor (JSON)
);

-- Mesh-replicated records: one LWW register per (kind, id). hlc is the
-- hybrid-logical-clock stamp (sortable text), origin the writing node; a
-- higher (hlc, origin) wins. deleted = tombstone. seq is this node's local
-- change order: the sync cursor (a merged record keeps its old hlc, so hlc
-- can't be the cursor).
CREATE TABLE mesh_records (
    kind    TEXT NOT NULL,
    id      TEXT NOT NULL,
    hlc     TEXT NOT NULL,
    origin  TEXT NOT NULL,
    deleted INTEGER NOT NULL DEFAULT 0,
    data    TEXT NOT NULL DEFAULT '',
    seq     INTEGER NOT NULL,
    PRIMARY KEY (kind, id)
);
CREATE INDEX mesh_records_seq ON mesh_records(seq);

-- Per-node usage counters of other nodes (G-counter shards): each node
-- only ever increases its own; merging takes the max.
CREATE TABLE mesh_counters (
    node_id TEXT NOT NULL,
    key_id  TEXT NOT NULL,
    target  TEXT NOT NULL,
    unit    TEXT NOT NULL,
    day     INTEGER NOT NULL,                -- yyyymmdd, UTC
    amount  REAL NOT NULL,
    PRIMARY KEY (node_id, key_id, target, unit, day)
);

-- One-time pairing codes (hash only).
CREATE TABLE mesh_pairing (
    secret_hash TEXT PRIMARY KEY,
    created_by  TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
);
