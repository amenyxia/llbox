-- Scope replicated library presets to their owning node so presets still
-- replicate across the mesh (surviving node downtime/loss) while each node's
-- view only shows its own presets by default.
ALTER TABLE library_ini ADD COLUMN node_id TEXT NOT NULL DEFAULT '';
