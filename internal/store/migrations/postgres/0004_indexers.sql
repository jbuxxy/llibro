-- Where releases are searched: Prowlarr (one entry covers all its indexers),
-- or a single Torznab/Newznab feed (Jackett, or an indexer directly).
CREATE TABLE indexers (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	url TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '',
	categories TEXT NOT NULL DEFAULT '3030',
	priority INTEGER NOT NULL DEFAULT 25,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL DEFAULT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
);
