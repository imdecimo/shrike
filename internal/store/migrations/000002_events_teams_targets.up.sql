CREATE TABLE events (
    id                     BIGSERIAL PRIMARY KEY,
    name                   TEXT NOT NULL,
    description            TEXT NOT NULL DEFAULT '',
    status                 TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft','preflight','registration','ready','running','paused','finished','archived')),
    registration_mode      TEXT NOT NULL DEFAULT 'closed'
        CHECK (registration_mode IN ('closed','invite','open_approval')),
    start_at               TIMESTAMPTZ,
    end_at                 TIMESTAMPTZ,
    round_duration_seconds INTEGER NOT NULL DEFAULT 300
        CHECK (round_duration_seconds BETWEEN 60 AND 1800),
    rules                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    flag_format            TEXT NOT NULL DEFAULT 'flag',
    public_scoreboard      BOOLEAN NOT NULL DEFAULT TRUE,
    screen_token           TEXT NOT NULL,
    created_by             BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX events_status_idx ON events (status);
CREATE INDEX events_screen_token_idx ON events (screen_token);

CREATE TABLE event_staff (
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('admin','referee')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, user_id)
);
CREATE INDEX event_staff_user_idx ON event_staff (user_id);

CREATE TABLE teams (
    id          BIGSERIAL PRIMARY KEY,
    event_id    BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    logo_path   TEXT,
    affiliation TEXT NOT NULL DEFAULT '',
    invite_code TEXT NOT NULL UNIQUE,
    status      TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','approved','rejected')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, name)
);
CREATE INDEX teams_event_idx ON teams (event_id);

CREATE TABLE team_members (
    team_id    BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('captain','member')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id),
    UNIQUE (event_id, user_id)
);
CREATE INDEX team_members_user_idx ON team_members (user_id);

CREATE TABLE targets (
    id             BIGSERIAL PRIMARY KEY,
    event_id       BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    description    TEXT NOT NULL DEFAULT '',
    image          TEXT NOT NULL,
    internal_port  INTEGER NOT NULL CHECK (internal_port BETWEEN 1 AND 65535),
    env            JSONB NOT NULL DEFAULT '{}'::jsonb,
    flag_delivery  TEXT NOT NULL DEFAULT 'file'
        CHECK (flag_delivery IN ('file','checker','none')),
    flag_file_path TEXT,
    checker_type   TEXT NOT NULL DEFAULT 'script'
        CHECK (checker_type IN ('script','builtin_http')),
    checker_path   TEXT,
    checker_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    cpu_limit      NUMERIC(4,2) NOT NULL DEFAULT 1.0 CHECK (cpu_limit > 0 AND cpu_limit <= 8),
    memory_mb      INTEGER NOT NULL DEFAULT 512 CHECK (memory_mb BETWEEN 64 AND 8192),
    pids_limit     INTEGER NOT NULL DEFAULT 256 CHECK (pids_limit BETWEEN 16 AND 4096),
    attack_points  INTEGER NOT NULL DEFAULT 50 CHECK (attack_points >= 0),
    defense_points INTEGER CHECK (defense_points >= 0),
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    order_index    INTEGER NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (event_id, name)
);
CREATE INDEX targets_event_idx ON targets (event_id);

ALTER TABLE audit_logs ADD COLUMN event_id BIGINT REFERENCES events(id) ON DELETE SET NULL;
CREATE INDEX audit_logs_event_idx ON audit_logs (event_id);
