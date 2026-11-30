-- A request made for a book that came along in a collection downloaded for
-- another request (that request's id; 0 = asked for). Once it's in, the
-- admin is asked whether to keep it.
ALTER TABLE requests ADD COLUMN from_request INTEGER NOT NULL DEFAULT 0;
