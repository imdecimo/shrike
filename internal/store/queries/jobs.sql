-- name: EnqueueJob :one
INSERT INTO jobs (kind, payload, run_at, max_attempts)
VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id=$1;

-- name: ClaimJob :one
UPDATE jobs SET status='running', locked_by=$1, locked_at=now(),
    attempts=attempts+1, updated_at=now()
WHERE id = (
    SELECT id FROM jobs
    WHERE status='pending' AND run_at <= now()
    ORDER BY run_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING *;

-- name: ClaimJobOfKinds :one
UPDATE jobs SET status='running', locked_by=$1, locked_at=now(),
    attempts=attempts+1, updated_at=now()
WHERE id = (
    SELECT id FROM jobs
    WHERE status='pending' AND run_at <= now()
      AND kind = ANY(sqlc.arg(kinds)::text[])
    ORDER BY run_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING *;

-- name: CompleteJob :exec
UPDATE jobs SET status='done', locked_by=NULL, locked_at=NULL, last_error='', updated_at=now()
WHERE id=$1;

-- name: RetryJob :exec
UPDATE jobs SET status='pending', locked_by=NULL, locked_at=NULL, last_error=$2,
    run_at = now() + sqlc.arg(delay_seconds)::int * interval '1 second', updated_at=now()
WHERE id=$1;

-- name: FailJob :exec
UPDATE jobs SET status='failed', locked_by=NULL, locked_at=NULL, last_error=$2, updated_at=now()
WHERE id=$1;

-- name: TouchJob :exec
UPDATE jobs SET locked_at=now() WHERE id=$1 AND status='running';

-- name: RequeueStaleJobs :execrows
UPDATE jobs SET status='pending', locked_by=NULL, locked_at=NULL, updated_at=now()
WHERE status='running' AND locked_at < now() - sqlc.arg(stale_seconds)::int * interval '1 second';

-- name: RequeueRunningJobs :execrows
UPDATE jobs SET status='pending', locked_by=NULL, locked_at=NULL, updated_at=now()
WHERE status='running';

-- name: CancelPendingJobsForEvent :execrows
UPDATE jobs SET status='canceled', updated_at=now()
WHERE status='pending' AND kind LIKE 'gamebox.%'
  AND (payload->>'event_id')::bigint = sqlc.arg(event_id)::bigint;

-- name: CancelPendingJobsForEventKind :execrows
UPDATE jobs SET status='canceled', updated_at=now()
WHERE status='pending' AND kind=sqlc.arg(kind)
  AND (payload->>'event_id')::bigint = sqlc.arg(event_id)::bigint;

-- name: CountPendingCheckJobs :one
SELECT count(*) FROM jobs
WHERE status='pending' AND kind='checker.check'
  AND (payload->>'round_id')::bigint = sqlc.arg(round_id)::bigint
  AND (payload->>'gamebox_id')::bigint = sqlc.arg(gamebox_id)::bigint;

-- name: CountPendingRoundJobs :one
SELECT count(*) FROM jobs
WHERE status='pending' AND kind=sqlc.arg(kind)
  AND (payload->>'event_id')::bigint = sqlc.arg(event_id)::bigint
  AND (payload->>'round_id')::bigint = sqlc.arg(round_id)::bigint;

-- name: CountPendingStartJobs :one
SELECT count(*) FROM jobs
WHERE status='pending' AND kind='round.start'
  AND (payload->>'event_id')::bigint = sqlc.arg(event_id)::bigint
  AND (payload->>'seq')::int = sqlc.arg(seq)::int;
