CREATE TABLE gameboxes (
    id                      BIGSERIAL PRIMARY KEY,
    event_id                BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    team_id                 BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    target_id               BIGINT NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    container_id            TEXT,
    host_port               INTEGER CHECK (host_port BETWEEN 1 AND 65535),
    status                  TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','creating','running','stopped','error','removed')),
    current_flag_ciphertext BYTEA,
    current_flag_hash       BYTEA,
    current_flag_round      BIGINT,
    last_error              TEXT NOT NULL DEFAULT '',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, team_id, target_id)
);
CREATE INDEX gameboxes_event_status_idx ON gameboxes (event_id, status);
CREATE INDEX gameboxes_team_idx ON gameboxes (team_id);
CREATE INDEX gameboxes_target_idx ON gameboxes (target_id);

CREATE TABLE port_allocations (
    port       INTEGER PRIMARY KEY CHECK (port BETWEEN 1 AND 65535),
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    gamebox_id BIGINT REFERENCES gameboxes(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX port_allocations_event_idx ON port_allocations (event_id);
CREATE INDEX port_allocations_gamebox_idx ON port_allocations (gamebox_id);

CREATE TABLE jobs (
    id           BIGSERIAL PRIMARY KEY,
    kind         TEXT NOT NULL,
    payload      JSONB NOT NULL DEFAULT '{}'::jsonb,
    run_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    status       TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','running','done','failed','canceled')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    locked_by    TEXT,
    locked_at    TIMESTAMPTZ,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_claim_idx ON jobs (run_at, id) WHERE status = 'pending';
