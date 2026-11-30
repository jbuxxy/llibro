-- Download clients (qBittorrent, SABnzbd). Secrets are encrypted.
CREATE TABLE download_clients (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	url TEXT NOT NULL,
	username TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	api_key TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'llibro',
	enabled INTEGER NOT NULL DEFAULT 1
);

-- A request for one book. Only one active request per book (the index below);
-- finished, failed and cancelled ones are history.
CREATE TABLE requests (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	book_id BIGINT NOT NULL REFERENCES books(id),
	user_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
	asin TEXT NOT NULL,
	title TEXT NOT NULL,
	subtitle TEXT NOT NULL DEFAULT '',
	authors TEXT NOT NULL DEFAULT '[]',
	narrators TEXT NOT NULL DEFAULT '[]',
	series TEXT NOT NULL DEFAULT '[]',
	runtime_min INTEGER NOT NULL DEFAULT 0,
	language TEXT NOT NULL DEFAULT '',
	abridged INTEGER NOT NULL DEFAULT 0,
	cover_url TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	next_search_at BIGINT NOT NULL DEFAULT 0,
	created_at BIGINT NOT NULL,
	updated_at BIGINT NOT NULL,
	finished_at BIGINT NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX requests_one_active_per_book ON requests(book_id)
	WHERE status NOT IN ('available', 'failed', 'cancelled', 'denied');
CREATE INDEX requests_status ON requests(status);

-- One grab of one release for a request.
CREATE TABLE downloads (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	request_id BIGINT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
	client_id BIGINT NOT NULL REFERENCES download_clients(id),
	client_ref TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	guid TEXT NOT NULL DEFAULT '',
	info_hash TEXT NOT NULL DEFAULT '',
	indexer TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL,
	size BIGINT NOT NULL DEFAULT 0,
	status TEXT NOT NULL,
	progress DOUBLE PRECISION NOT NULL DEFAULT 0,
	last_progress_at BIGINT NOT NULL,
	content_path TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	created_at BIGINT NOT NULL,
	updated_at BIGINT NOT NULL
);
CREATE INDEX downloads_request ON downloads(request_id);
CREATE INDEX downloads_status ON downloads(status);

-- Releases never to grab again for a book (stalled, failed, wrong content).
CREATE TABLE blocklist (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	book_id BIGINT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
	guid TEXT NOT NULL DEFAULT '',
	info_hash TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	reason TEXT NOT NULL,
	created_at BIGINT NOT NULL
);
CREATE INDEX blocklist_book ON blocklist(book_id);
