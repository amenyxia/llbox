-- Schema v2: small task tracking (downloads, builds, ...). Timestamps are Unix ms.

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
