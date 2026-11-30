-- Admin-editable settings (indexers, clients, paths, sign-in methods, …), one
-- JSON value per key. Secrets inside are encrypted by the settings package.
CREATE TABLE settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
