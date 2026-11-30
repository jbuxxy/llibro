-- Per-user request allowance: NULL = the default from Settings, 0 = unlimited,
-- N = at most N requests per the default window.
ALTER TABLE users ADD COLUMN request_limit INTEGER;
