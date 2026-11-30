-- Which Audible store the matched edition is from ('' = the home region), and
-- for copies that fit no edition, why (library.Cause*) with a note for Cleanup.
ALTER TABLE library_items ADD COLUMN edition_region TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN length_cause TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN length_note TEXT NOT NULL DEFAULT '';
