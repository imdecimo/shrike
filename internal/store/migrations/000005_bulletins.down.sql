DROP INDEX IF EXISTS events_screen_token_idx;
CREATE INDEX events_screen_token_idx ON events (screen_token);
DROP TABLE IF EXISTS bulletins;
