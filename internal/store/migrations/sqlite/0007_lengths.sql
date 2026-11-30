-- Wrong-book check: Audible's runtime for each book, and each folder's real
-- audio length (measured with ffprobe, redone only when its files change).
ALTER TABLE books ADD COLUMN audible_sec INTEGER NOT NULL DEFAULT 0;
ALTER TABLE books ADD COLUMN audible_checked_at TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN audio_sec INTEGER NOT NULL DEFAULT 0;
ALTER TABLE library_items ADD COLUMN audio_sec_stamp TEXT NOT NULL DEFAULT '';
