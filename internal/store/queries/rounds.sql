-- name: CreateRound :one
INSERT INTO rounds (event_id, seq, status, planned_start_at)
VALUES ($1, $2, 'scheduled', $3)
ON CONFLICT (event_id, seq) DO UPDATE SET updated_at=now()
RETURNING *;

-- name: GetRound :one
SELECT * FROM rounds WHERE id=$1;

-- name: GetRoundBySeq :one
SELECT * FROM rounds WHERE event_id=$1 AND seq=$2;

-- name: GetLatestRound :one
SELECT * FROM rounds WHERE event_id=$1 ORDER BY seq DESC LIMIT 1;

-- name: GetRunningRound :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='running'
ORDER BY seq DESC LIMIT 1;

-- name: GetRunningRoundForUpdate :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='running'
ORDER BY seq DESC LIMIT 1
FOR UPDATE;

-- name: GetPausedRoundForUpdate :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='running' AND paused_at IS NOT NULL
ORDER BY seq DESC LIMIT 1
FOR UPDATE;

-- name: GetSettlingRound :one
SELECT * FROM rounds
WHERE event_id=$1 AND status='settling'
ORDER BY seq DESC LIMIT 1;

-- name: ListRoundsByEvent :many
SELECT * FROM rounds WHERE event_id=$1 ORDER BY seq;

-- name: StartRound :execrows
UPDATE rounds
SET status='running', started_at=now(),
    ended_at=now() + sqlc.arg(duration_seconds)::int * interval '1 second',
    planned_start_at=COALESCE(planned_start_at, now()), updated_at=now()
WHERE id=$1 AND status='scheduled';

-- name: SetRoundSettling :execrows
UPDATE rounds SET status='settling', updated_at=now()
WHERE id=$1 AND status IN ('running','settling');

-- name: SetRoundSettled :execrows
UPDATE rounds
SET status='settled', ended_at=COALESCE(ended_at, now()), updated_at=now()
WHERE id=$1 AND status IN ('running','settling');

-- name: PauseRound :execrows
UPDATE rounds SET paused_at=now(), updated_at=now()
WHERE id=$1 AND status='running' AND paused_at IS NULL;

-- name: ResumeRound :one
UPDATE rounds
SET ended_at = COALESCE(ended_at, now()) + (now() - paused_at), paused_at=NULL, updated_at=now()
WHERE id=$1 AND status='running' AND paused_at IS NOT NULL
RETURNING *;

-- name: EndRoundNow :exec
UPDATE rounds SET ended_at=now(), paused_at=NULL, updated_at=now()
WHERE id=$1 AND status='running';

-- name: AbortRound :exec
UPDATE rounds SET status='aborted', updated_at=now()
WHERE id=$1 AND status IN ('scheduled','running','settling');
