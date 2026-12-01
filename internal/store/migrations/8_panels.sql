-- Schema v8: install page panels (DESIGN.md section 6).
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
