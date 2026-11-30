-- Where releases are searched: Prowlarr (one entry covers all its indexers),
-- or a single Torznab/Newznab feed (Jackett, or an indexer directly).
CREATE TABLE indexers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	url TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '',
	categories TEXT NOT NULL DEFAULT '3030',
	priority INTEGER NOT NULL DEFAULT 25,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
