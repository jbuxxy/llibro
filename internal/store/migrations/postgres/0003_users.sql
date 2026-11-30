-- People who can sign in. Each signs in one way: Plex, Audiobookshelf or a
-- local password. role is 'admin' or 'user'.
CREATE TABLE users (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	username TEXT NOT NULL,
	email TEXT NOT NULL DEFAULT '',
	thumb TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'user',
	auto_approve INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0,
	plex_id BIGINT UNIQUE,
	plex_owner INTEGER NOT NULL DEFAULT 0,
	abs_id TEXT UNIQUE,
	local_name TEXT UNIQUE,
	password_hash TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
	last_login_at TEXT NOT NULL DEFAULT ''
);

-- Signed-in browsers. Only a hash of the cookie value is stored.
CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at BIGINT NOT NULL,
	expires_at BIGINT NOT NULL,
	user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);
