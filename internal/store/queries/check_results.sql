-- name: InsertCheckResult :one
INSERT INTO check_results (round_id, gamebox_id, status, message, latency_ms, attempt, checked_at)
VALUES ($1,$2,$3,$4,$5,$6,now())
RETURNING *;

-- name: ListLatestCheckResults :many
SELECT DISTINCT ON (gamebox_id) *
FROM check_results
WHERE round_id=$1
ORDER BY gamebox_id, checked_at DESC, id DESC;

-- name: CountLatestCheckResults :one
SELECT count(DISTINCT gamebox_id) FROM check_results WHERE round_id=$1;

-- name: CountCheckResultsByRoundGamebox :one
SELECT count(*) FROM check_results WHERE round_id=$1 AND gamebox_id=$2;

-- name: CountChecksByStatusForRound :many
SELECT status, count(*)::int AS count FROM check_results WHERE round_id=$1 GROUP BY status;

-- name: CountLatestChecksByStatusForRound :many
SELECT status, count(*)::int AS count
FROM (
    SELECT DISTINCT ON (gamebox_id) gamebox_id, status
    FROM check_results
    WHERE round_id=$1
    ORDER BY gamebox_id, checked_at DESC, id DESC
) latest
GROUP BY status;
