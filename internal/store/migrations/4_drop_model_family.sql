ALTER TABLE models DROP COLUMN family;
DELETE FROM param_layers WHERE scope LIKE 'family:%';
