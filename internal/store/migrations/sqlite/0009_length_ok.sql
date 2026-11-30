-- Clean-up: an audio length the admin confirmed is right for this book
-- (another edition, bonus material). Not flagged while the audio matches.
ALTER TABLE books ADD COLUMN length_ok_sec INTEGER NOT NULL DEFAULT 0;
