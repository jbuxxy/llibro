-- A single-file copy's chapters: how many (-1 = not checked), whether
-- they're weak (none, placeholders, far too few), and the Audible edition
-- whose chapter list fits the audio and can replace them ('' = none).
ALTER TABLE library_items ADD COLUMN chapter_count INTEGER NOT NULL DEFAULT -1;
ALTER TABLE library_items ADD COLUMN chapters_weak INTEGER NOT NULL DEFAULT 0;
ALTER TABLE library_items ADD COLUMN chapters_asin TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN chapters_stamp TEXT NOT NULL DEFAULT '';
