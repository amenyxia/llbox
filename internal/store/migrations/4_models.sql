-- Schema v4: models, parameter layers, and active profiles (DESIGN.md §4).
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
