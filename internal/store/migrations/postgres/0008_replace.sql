-- A request that replaces the copy already in the library (a better or
-- complete edition): the old copies go to the trash once the new one is in.
ALTER TABLE requests ADD COLUMN replace_existing INTEGER NOT NULL DEFAULT 0;
