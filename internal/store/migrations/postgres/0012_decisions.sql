-- Questions for the admin: a download that turned out to be a different
-- version than requested (kept in its own folder), or a flagged copy while
-- the wanted version is fetched. Keep it, or delete it.
CREATE TABLE decisions (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	book_id BIGINT REFERENCES books(id) ON DELETE CASCADE,
	request_id BIGINT REFERENCES requests(id) ON DELETE SET NULL,
	folder TEXT NOT NULL,
	reason TEXT NOT NULL,
	created_at BIGINT NOT NULL,
	resolved_at BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX decisions_open ON decisions(book_id) WHERE resolved_at = 0;
