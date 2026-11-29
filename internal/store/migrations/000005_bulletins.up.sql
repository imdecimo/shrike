CREATE TABLE bulletins (
    id           BIGSERIAL PRIMARY KEY,
    event_id     BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL,
    severity     TEXT NOT NULL DEFAULT 'info'
        CHECK (severity IN ('info','warning','critical')),
    published_at TIMESTAMPTZ,
    created_by   BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX bulletins_event_published_idx ON bulletins (event_id, published_at DESC);
-- 000002 已建同名的普通索引，这里替换为唯一索引以支撑大屏按 token 精确查找。
DROP INDEX IF EXISTS events_screen_token_idx;
CREATE UNIQUE INDEX events_screen_token_idx ON events (screen_token);
