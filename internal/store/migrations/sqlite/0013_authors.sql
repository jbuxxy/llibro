-- Authors on the Library page: their Audible id and photo (from Audnexus).
CREATE TABLE authors (
	key TEXT PRIMARY KEY, -- lowercased name
	name TEXT NOT NULL,
	asin TEXT NOT NULL DEFAULT '',
	image_url TEXT NOT NULL DEFAULT '',
	checked_at INTEGER NOT NULL DEFAULT 0
);
