ALTER TABLE flag_submissions ADD COLUMN ip TEXT NOT NULL DEFAULT '';

CREATE TABLE anti_cheat_alerts (
    id         BIGSERIAL PRIMARY KEY,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    rule       TEXT NOT NULL CHECK (rule IN ('shared_flag','volume_spike','ip_cluster')),
    severity   TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('info','warning','critical')),
    subject    TEXT NOT NULL,
    detail     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, rule, subject)
);
CREATE INDEX anti_cheat_alerts_event_created_idx ON anti_cheat_alerts (event_id, created_at DESC);
