-- The copy of a book you like best (its folder, as library_items.ref), and
-- its edition's Audible cover: the book shows that cover. '' = none.
ALTER TABLE books ADD COLUMN favorite_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE books ADD COLUMN favorite_cover TEXT NOT NULL DEFAULT '';
