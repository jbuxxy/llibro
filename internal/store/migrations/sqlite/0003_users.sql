-- People who can sign in. Each signs in one way: Plex, Audiobookshelf or a
-- local password. role is 'admin' or 'user'.
CREATE TABLE users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL,
	email TEXT NOT NULL DEFAULT '',
	thumb TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'user',
	auto_approve INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0,
	plex_id INTEGER UNIQUE,
	plex_owner INTEGER NOT NULL DEFAULT 0,
	abs_id TEXT UNIQUE,
	local_name TEXT UNIQUE,
	password_hash TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
	last_login_at TEXT NOT NULL DEFAULT ''
);

-- Signed-in browsers. Only a hash of the cookie value is stored.
CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);
