-- name: CreateEvent :one
INSERT INTO events (name, description, registration_mode, start_at, end_at, round_duration_seconds, rules, flag_format, public_scoreboard, screen_token, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
RETURNING *;

-- name: GetEvent :one
SELECT * FROM events WHERE id = $1;

-- name: GetEventStatusForShare :one
SELECT status FROM events WHERE id=$1 FOR SHARE;

-- name: ListEvents :many
SELECT * FROM events ORDER BY created_at DESC;

-- name: ListEventsForStaff :many
SELECT e.* FROM events e
JOIN event_staff s ON s.event_id = e.id
WHERE s.user_id = $1
ORDER BY e.created_at DESC;

-- name: UpdateEvent :execrows
UPDATE events
SET name=$2, description=$3, registration_mode=$4, start_at=$5, end_at=$6,
    round_duration_seconds=$7, rules=$8, flag_format=$9, public_scoreboard=$10, updated_at=now()
WHERE id=$1 AND status=sqlc.arg(from_status);

-- name: UpdateEventStatus :execrows
UPDATE events SET status=$2, updated_at=now() WHERE id=$1 AND status=sqlc.arg(from_status);

-- name: DeleteEvent :exec
DELETE FROM events WHERE id=$1;

-- name: CountTargetsByEvent :one
SELECT count(*) FROM targets WHERE event_id=$1;

-- name: CountTargetsByEventEnabled :one
SELECT count(*) FROM targets WHERE event_id=$1 AND enabled=true;

-- name: CountApprovedTeamsByEvent :one
SELECT count(*) FROM teams WHERE event_id=$1 AND status='approved';

-- name: CountTeamsByEvent :one
SELECT count(*) FROM teams WHERE event_id=$1;

-- name: GetCurrentEvent :one
SELECT * FROM events
WHERE status IN ('running','paused')
ORDER BY created_at DESC
LIMIT 1;

-- name: GetEventByScreenToken :one
SELECT * FROM events WHERE screen_token=$1;

-- name: GetPlayerEvent :one
SELECT * FROM events
WHERE status IN ('registration','ready','running','paused','finished')
ORDER BY CASE status
    WHEN 'running' THEN 0 WHEN 'paused' THEN 1
    WHEN 'registration' THEN 2 WHEN 'ready' THEN 3 ELSE 4 END,
  created_at DESC
LIMIT 1;
