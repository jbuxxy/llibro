-- Each library copy is matched to the Audible edition its audio actually is
-- (by length, then narrator), so a mislabelled copy can be caught and
-- versions told apart.
ALTER TABLE library_items ADD COLUMN edition_asin TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN edition_narrator TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN edition_sec INTEGER NOT NULL DEFAULT 0;
-- verified | mislabelled | ambiguous | unmatched | '' (not checked yet)
ALTER TABLE library_items ADD COLUMN edition_match TEXT NOT NULL DEFAULT '';
ALTER TABLE library_items ADD COLUMN edition_stamp TEXT NOT NULL DEFAULT '';
-- Audiobookshelf items: their folder, to find the ABS item for a disk copy.
ALTER TABLE library_items ADD COLUMN rel_path TEXT NOT NULL DEFAULT '';

-- Versions: one active request per edition of a book, not per book.
DROP INDEX requests_one_active_per_book;
CREATE UNIQUE INDEX requests_one_active_per_edition ON requests(book_id, asin)
	WHERE status NOT IN ('available', 'failed', 'cancelled', 'denied');
