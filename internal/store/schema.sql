-- 本文件是 sqlc 的输入，必须与 migrations/*.up.sql 的列定义保持同步。
-- 迁移是运行时权威；修改表结构时同时更新两处，并在 migrate_test 中补充断言。

CREATE TABLE users (
    id                 BIGSERIAL PRIMARY KEY,
    username           CITEXT NOT NULL UNIQUE,
    password_hash      TEXT NOT NULL,
    avatar_path        TEXT,
    global_role        TEXT NOT NULL DEFAULT 'user' CHECK (global_role IN ('platform_admin', 'user')),
    disabled           BOOLEAN NOT NULL DEFAULT FALSE,
    failed_login_count INTEGER NOT NULL DEFAULT 0,
    locked_until       TIMESTAMPTZ,
    last_login_at      TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    id           BYTEA PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf_token   TEXT NOT NULL,
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL
);

CREATE TABLE audit_logs (
    id            BIGSERIAL PRIMARY KEY,
    actor_user_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    event_id      BIGINT REFERENCES events(id) ON DELETE SET NULL,
    action        TEXT NOT NULL,
    target_type   TEXT,
    target_id     TEXT,
    detail        JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip            TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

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

CREATE TABLE event_staff (
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('admin','referee')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, user_id)
);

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

CREATE TABLE team_members (
    team_id    BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('captain','member')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id),
    UNIQUE (event_id, user_id)
);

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
    ssh_enabled    BOOLEAN NOT NULL DEFAULT FALSE,
    ssh_port       INTEGER,
    ssh_user       TEXT NOT NULL DEFAULT 'root',
    UNIQUE (event_id, name),
    CONSTRAINT targets_ssh_port_check CHECK (
        (ssh_enabled = FALSE AND ssh_port IS NULL)
        OR (ssh_enabled = TRUE AND ssh_port BETWEEN 1 AND 65535 AND ssh_port <> internal_port)
    )
);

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
    ssh_host_port           INTEGER CHECK (ssh_host_port BETWEEN 1 AND 65535),
    ssh_password_ciphertext BYTEA,
    UNIQUE (event_id, team_id, target_id)
);

CREATE TABLE port_allocations (
    port       INTEGER PRIMARY KEY CHECK (port BETWEEN 1 AND 65535),
    event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    gamebox_id BIGINT REFERENCES gameboxes(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    kind       TEXT NOT NULL DEFAULT 'service' CHECK (kind IN ('service','ssh'))
);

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
    ip                TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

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
