-- Versions: a request that adds another narration of a book you have
-- (kept side by side), and each library copy's narrator so different
-- narrations aren't mistaken for duplicates.
ALTER TABLE requests ADD COLUMN add_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE library_items ADD COLUMN narrator TEXT NOT NULL DEFAULT '';
