-- A book is the work; editions (ASIN/ISBN) and library copies point at it.
CREATE TABLE books (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	title TEXT NOT NULL,
	author TEXT NOT NULL,
	series TEXT NOT NULL DEFAULT '',
	series_seq TEXT NOT NULL DEFAULT '',
	edition TEXT NOT NULL DEFAULT '',
	asin TEXT NOT NULL DEFAULT '',
	cover_url TEXT NOT NULL DEFAULT '',
	duration_sec INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

-- Identity keys (see internal/work). A key belongs to exactly one book; two
-- records sharing a key are the same book.
CREATE TABLE book_keys (
	key TEXT PRIMARY KEY,
	book_id INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE
);
CREATE INDEX book_keys_book ON book_keys(book_id);

-- Every ASIN/ISBN seen for a book.
CREATE TABLE editions (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	book_id INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE
);
CREATE INDEX editions_book ON editions(book_id);

-- What is actually in the library: a folder on disk, or an Audiobookshelf item.
CREATE TABLE library_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source TEXT NOT NULL,
	ref TEXT NOT NULL,
	book_id INTEGER REFERENCES books(id) ON DELETE SET NULL,
	title TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	asin TEXT NOT NULL DEFAULT '',
	isbn TEXT NOT NULL DEFAULT '',
	audio_files INTEGER NOT NULL DEFAULT 0,
	audio_bytes INTEGER NOT NULL DEFAULT 0,
	audio_formats TEXT NOT NULL DEFAULT '',
	duration_sec INTEGER NOT NULL DEFAULT 0,
	fingerprint TEXT NOT NULL DEFAULT '',
	fingerprint_stamp TEXT NOT NULL DEFAULT '',
	stray_files TEXT NOT NULL DEFAULT '',
	scanned_at TEXT NOT NULL,
	UNIQUE (source, ref)
);
CREATE INDEX library_items_book ON library_items(book_id);
