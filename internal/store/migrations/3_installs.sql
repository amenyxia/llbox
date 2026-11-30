-- Schema v3: engine/service installs (DESIGN.md §2 "Install").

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
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);
