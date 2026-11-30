-- A finished torrent seeds until this time (unix seconds), then Llibro
-- removes it from the client. 0: nothing scheduled.
ALTER TABLE downloads ADD COLUMN remove_at INTEGER NOT NULL DEFAULT 0;
