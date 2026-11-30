-- What a keep-or-delete question is about: 'length' (a copy that doesn't
-- match, while the wanted version is fetched), 'wrong-version' (a download
-- that turned out to be another version), 'extra' (a book that came along
-- in a collection). '' = older questions.
ALTER TABLE decisions ADD COLUMN kind TEXT NOT NULL DEFAULT '';
UPDATE decisions SET kind = 'extra' WHERE reason LIKE 'Came with the collection%';
UPDATE decisions SET kind = 'wrong-version' WHERE reason LIKE 'Downloaded for your request%';
UPDATE decisions SET kind = 'length' WHERE reason LIKE 'This copy doesn''t match%';
