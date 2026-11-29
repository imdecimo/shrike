CREATE TABLE rounds (
    id               BIGSERIAL PRIMARY KEY,
    event_id         BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    seq              INTEGER NOT NULL CHECK (seq > 0),
    status           TEXT NOT NULL DEFAULT 'scheduled'
        CHECK (status IN ('scheduled','running','settling','settled','aborted')),
    planned_start_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at       TIMESTAMPTZ,
    ended_at         TIMESTAMPTZ,
    paused_at        TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, seq)
);
CREATE INDEX rounds_event_status_idx ON rounds (event_id, status);
CREATE UNIQUE INDEX rounds_active_unique ON rounds (event_id)
    WHERE status IN ('running','settling');

CREATE TABLE check_results (
    id          BIGSERIAL PRIMARY KEY,
    round_id    BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    gamebox_id  BIGINT NOT NULL REFERENCES gameboxes(id) ON DELETE CASCADE,
    status      TEXT NOT NULL CHECK (status IN ('ok','mumble','down','error')),
    message     TEXT NOT NULL DEFAULT '',
    latency_ms  INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    attempt     INTEGER NOT NULL DEFAULT 1 CHECK (attempt >= 1),
    checked_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX check_results_round_gamebox_idx ON check_results (round_id, gamebox_id, checked_at DESC);

CREATE TABLE flag_submissions (
    id                BIGSERIAL PRIMARY KEY,
    event_id          BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    round_id          BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    submitter_team_id BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    victim_gamebox_id BIGINT NOT NULL REFERENCES gameboxes(id) ON DELETE CASCADE,
    flag_hash         BYTEA NOT NULL,
    is_valid          BOOLEAN NOT NULL DEFAULT TRUE,
    reason            TEXT NOT NULL DEFAULT '',
    points            INTEGER NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX flag_submissions_valid_unique
    ON flag_submissions (round_id, submitter_team_id, victim_gamebox_id)
    WHERE is_valid;
CREATE INDEX flag_submissions_round_idx ON flag_submissions (round_id, created_at);
CREATE INDEX flag_submissions_team_idx ON flag_submissions (event_id, submitter_team_id, created_at DESC);
CREATE INDEX gameboxes_event_flag_hash_idx ON gameboxes (event_id, current_flag_hash);

CREATE TABLE score_snapshots (
    round_id          BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    team_id           BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    attack_points     INTEGER NOT NULL DEFAULT 0,
    defense_points    INTEGER NOT NULL DEFAULT 0,
    adjustment_points INTEGER NOT NULL DEFAULT 0,
    round_total       INTEGER NOT NULL DEFAULT 0,
    cumulative_total  INTEGER NOT NULL DEFAULT 0,
    rank              INTEGER NOT NULL DEFAULT 0,
    last_score_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (round_id, team_id)
);
CREATE INDEX score_snapshots_rank_idx ON score_snapshots (round_id, rank);

CREATE TABLE score_adjustments (
    id         BIGSERIAL PRIMARY KEY,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    team_id    BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    round_id   BIGINT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
    points     INTEGER NOT NULL,
    reason     TEXT NOT NULL,
    created_by BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX score_adjustments_round_idx ON score_adjustments (round_id, team_id);
