-- Schema v6: per-key limits and daily usage counters.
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
