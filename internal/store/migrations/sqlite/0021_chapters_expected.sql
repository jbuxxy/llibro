-- For Cleanup's Missing Chapters: how many chapters the fitting Audible
-- edition has (0 = none fits), and one of the copy's own chapter titles
-- ("Disc 01") to show what it has now. Weak copies with a fix are checked
-- again to fill them in.
ALTER TABLE library_items ADD COLUMN chapters_expected INTEGER NOT NULL DEFAULT 0;
ALTER TABLE library_items ADD COLUMN chapters_sample TEXT NOT NULL DEFAULT '';
UPDATE library_items SET chapters_stamp = '' WHERE chapters_asin <> '';
