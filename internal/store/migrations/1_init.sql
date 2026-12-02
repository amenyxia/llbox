-- llbox database schema. llbox is unreleased, so this one file is the whole
-- schema: change it in place (and recreate or hand-migrate test databases)
-- rather than adding numbered migrations. Timestamps are Unix milliseconds;
-- JSON columns hold small documents.

-- ==== init ==================================================

-- identity, access, and request history.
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

-- ==== tasks =================================================

-- small task tracking (downloads, builds, ...). Timestamps are Unix ms.

CREATE TABLE tasks (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    target     TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL,                -- running | done | failed | canceled | interrupted
    progress   REAL,                         -- 0..1, NULL when unknown
    step       TEXT NOT NULL DEFAULT '',
    error      TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ended_at   INTEGER
);
CREATE INDEX tasks_started ON tasks(started_at);
CREATE INDEX tasks_target ON tasks(target);

-- ==== installs ==============================================

-- engine/service installs (DESIGN.md §2 "Install").

CREATE TABLE installs (
    id             TEXT PRIMARY KEY,            -- user-chosen or derived from recipe id
    recipe_id      TEXT NOT NULL,
    recipe_version TEXT NOT NULL,
    recipe_hash    TEXT NOT NULL,
    recipe_source  TEXT NOT NULL,               -- builtin | import
    recipe_yaml    TEXT NOT NULL,               -- exact recipe used (reproducible rebuilds)
    kind           TEXT NOT NULL,               -- runner | service
    inputs         TEXT NOT NULL,               -- JSON
    lock           TEXT NOT NULL DEFAULT '{}',  -- JSON: source revision, assets, binary, facts snapshot
    status         TEXT NOT NULL,               -- installing | ready | failed | updating
    error          TEXT NOT NULL DEFAULT '',
    dir            TEXT NOT NULL,
    task_id        TEXT NOT NULL DEFAULT '',    -- last install/update task
    discovered     TEXT NOT NULL DEFAULT '',    -- JSON: settings found in the engine's --help (cached per binary)
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

-- ==== models ================================================

-- models, parameter layers, and active profiles (DESIGN.md §4).
-- Timestamps are Unix milliseconds. JSON columns hold small documents.

CREATE TABLE models (
    id         TEXT PRIMARY KEY,                -- routing id, unique per node
    install_id TEXT NOT NULL,                   -- runner install that serves it
    name       TEXT NOT NULL,
    family     TEXT NOT NULL,
    files      TEXT NOT NULL DEFAULT '[]',      -- JSON array of {path, role}
    params     TEXT NOT NULL DEFAULT '{}',      -- JSON object, canonical key -> value
    tags       TEXT NOT NULL DEFAULT '[]',      -- JSON array
    notes      TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX models_install ON models(install_id);

-- One row per stored layer: "install:<id>", "family:<install>/<family>",
-- "profile:<name>". Empty layers are deleted rather than stored.
CREATE TABLE param_layers (
    scope      TEXT PRIMARY KEY,
    params     TEXT NOT NULL,                   -- JSON object
    updated_at INTEGER NOT NULL
);

CREATE TABLE active_profiles (
    install_id TEXT PRIMARY KEY,
    profile    TEXT NOT NULL
);

-- ==== secrets ===============================================

-- secrets encrypted at rest (AES-256-GCM; name is the AAD).
-- The master key lives outside the database.

CREATE TABLE secrets (
    name       TEXT PRIMARY KEY,
    nonce      BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    updated_at INTEGER NOT NULL
);

-- ==== usage =================================================

-- per-key limits and daily usage counters.
-- key_id '' means signed-in accounts (recorded, never limited).

CREATE TABLE key_limits (
    key_id     TEXT PRIMARY KEY,
    limits     TEXT NOT NULL,      -- JSON usage.Limits
    updated_at INTEGER NOT NULL    -- Unix ms
);

CREATE TABLE usage_daily (
    key_id TEXT NOT NULL,
    target TEXT NOT NULL,          -- model id or "mount:<name>"
    unit   TEXT NOT NULL,          -- requests, tokens_in, ..., cost
    day    INTEGER NOT NULL,       -- yyyymmdd, UTC
    amount REAL NOT NULL,
    PRIMARY KEY (key_id, target, unit, day)
);

CREATE INDEX usage_daily_day ON usage_daily(day);

-- ==== gateway_sessions ======================================

-- gateway sessions (browser access to mounts after the gate page).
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

-- ==== panels ================================================

-- install page panels (DESIGN.md section 6).
-- Timestamps are Unix milliseconds. The overlay column holds a small JSON
-- document {order, hidden, pinned} of panel ids; widget_kv is the per-widget
-- storage behind llbox.storage (limits are enforced by internal/panel).

CREATE TABLE panel_overlays (
    install_id TEXT PRIMARY KEY,
    overlay    TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE widget_kv (
    install_id TEXT NOT NULL,
    panel_id   TEXT NOT NULL,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (install_id, panel_id, key)
);

-- ==== shares ================================================

-- temporary share links (DESIGN.md section 3.4).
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

-- ==== mesh =================================================

-- mesh (DESIGN.md section 15).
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
    descriptor TEXT NOT NULL DEFAULT '{}',   -- latest advertised descriptor (JSON): kept while the peer is offline
    descriptor_at INTEGER,                   -- when this node received that descriptor (Unix ms)
    addresses  TEXT NOT NULL DEFAULT '[]',   -- every address it advertises (JSON list; the first is also url)
    role       TEXT NOT NULL DEFAULT 'member', -- 'member' | 'worker' (fixed when it was paired; DESIGN 15)
    prefix     TEXT NOT NULL DEFAULT ''      -- short model prefix of this computer, a-z0-9 (DESIGN 8); '' until set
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

-- The shared library (DESIGN §15): recipe files and .ini files every member
-- holds a copy of. Each row replicates as a mesh_record ("library_recipe",
-- "library_ini"); deleting one leaves a tombstone there, not here.
CREATE TABLE library_recipes (
    id         TEXT PRIMARY KEY,                -- the recipe's own id
    yaml       TEXT NOT NULL,
    source     TEXT NOT NULL,                   -- written | file | url
    origin     TEXT NOT NULL DEFAULT '',        -- the address it was imported from
    updated_by TEXT NOT NULL DEFAULT '',        -- the person who last saved it
    updated_at INTEGER NOT NULL
);
CREATE TABLE library_ini (
    name       TEXT PRIMARY KEY,
    text       TEXT NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);

-- Usage counters of every node (G-counter shards): each node only ever
-- increases its own; merging takes the max. This node mirrors its own rows
-- here too, so it can hand them on, and re-serves the rows it holds for every
-- other node (so counts spread along any path). seq is this node's local
-- change order: the cursor a peer pulls by.
CREATE TABLE mesh_counters (
    node_id TEXT NOT NULL,
    key_id  TEXT NOT NULL,
    target  TEXT NOT NULL,
    unit    TEXT NOT NULL,
    day     INTEGER NOT NULL,                -- yyyymmdd, UTC
    amount  REAL NOT NULL,
    seq     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, key_id, target, unit, day)
);
CREATE INDEX mesh_counters_seq ON mesh_counters(seq);
CREATE INDEX mesh_counters_day ON mesh_counters(day);

-- How fresh each node's counters are here: when that node itself last
-- gave counters, directly or through other nodes (Unix ms).
CREATE TABLE mesh_counter_origins (
    node_id TEXT PRIMARY KEY,
    as_of   INTEGER NOT NULL
);

-- Hourly request rollups: what one member handled in one closed hour for one
-- target, served by one computer. Written once (immutable) by the member that
-- handled the requests; every member re-serves all of them (like counters).
-- part tells apart the pieces of an hour when the node restarted inside it.
-- Sums and counts, so averages merge correctly.
CREATE TABLE request_rollups (
    origin        TEXT NOT NULL,             -- the member that handled the requests
    hour          INTEGER NOT NULL,          -- Unix time / 3600
    part          INTEGER NOT NULL,          -- Unix seconds the writing process started
    computer      TEXT NOT NULL,             -- the node that ran the model (origin, or one of its workers)
    target        TEXT NOT NULL,             -- model id or "mount:<name>"
    requests      INTEGER NOT NULL,
    errors        INTEGER NOT NULL,
    tokens_in     INTEGER NOT NULL,
    tokens_out    INTEGER NOT NULL,
    tokens_cached INTEGER NOT NULL,
    latency_ms    REAL NOT NULL,             -- sum over answered requests
    latency_n     INTEGER NOT NULL,
    ttft_ms       REAL NOT NULL,
    ttft_n        INTEGER NOT NULL,
    pp_sum        REAL NOT NULL,             -- sum of prompt tok/s per request
    pp_n          INTEGER NOT NULL,
    tg_sum        REAL NOT NULL,
    tg_n          INTEGER NOT NULL,
    busy_seconds  REAL NOT NULL,             -- sum of request durations
    seq           INTEGER NOT NULL,
    PRIMARY KEY (origin, hour, part, computer, target)
);
CREATE INDEX request_rollups_seq ON request_rollups(seq);
CREATE INDEX request_rollups_hour ON request_rollups(hour);

-- One-time pairing codes (hash only).
CREATE TABLE mesh_pairing (
    secret_hash TEXT PRIMARY KEY,
    created_by  TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL,
    worker      INTEGER NOT NULL DEFAULT 0,  -- 1: the code adds a worker, not a member
    name        TEXT NOT NULL DEFAULT '',    -- the name the owner chose for the worker
    address     TEXT NOT NULL DEFAULT '',    -- where the members reach the worker ('' = the address it joins from)
    port        INTEGER NOT NULL DEFAULT 0,  -- the new computer's llbox port, used with the address it joins from
    ui          TEXT NOT NULL DEFAULT '',    -- a member's web interface mode (on | local | off; '' = its own default)
    replace     TEXT NOT NULL DEFAULT '',    -- the node id this code replaces ('' = a new computer)
    no_restore  INTEGER NOT NULL DEFAULT 0   -- 1: a replacement takes over the name and prefix only, not the old backup
);

-- Which new computer took over from which old one (kept by the member that
-- made the code). A replacement worker may fetch its predecessor's backup
-- from this member for a day; nothing else gives a worker a backup.
CREATE TABLE mesh_replaced (
    new_id TEXT PRIMARY KEY,
    old_id TEXT NOT NULL,
    at     INTEGER NOT NULL
);

-- How this node reaches each peer. Node-local: never replicated (links are
-- directed; a peer may be reached differently from every node).
CREATE TABLE mesh_routes (
    peer_id    TEXT PRIMARY KEY,
    pinned     TEXT NOT NULL DEFAULT '[]',   -- addresses chosen for this peer (JSON list; empty = use advertised)
    in_use     TEXT NOT NULL DEFAULT '',     -- the address that last answered with a valid signature
    checked_at INTEGER,                      -- when the preferred addresses were last tried (Unix ms)
    errors     TEXT NOT NULL DEFAULT '{}',   -- address -> last failure (JSON object)
    encryption TEXT NOT NULL DEFAULT 'auto', -- auto | always | off: this node's choice for talking to this peer
    in_use_encrypted INTEGER NOT NULL DEFAULT 0 -- whether the address in use is reached encrypted
);
