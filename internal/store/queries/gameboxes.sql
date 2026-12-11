-- name: CreateGamebox :one
INSERT INTO gameboxes (event_id, team_id, target_id, status)
VALUES ($1, $2, $3, 'pending')
ON CONFLICT (event_id, team_id, target_id) DO UPDATE SET updated_at = now()
RETURNING *;

-- name: GetGamebox :one
SELECT * FROM gameboxes WHERE id=$1;

-- name: ListGameboxesByEvent :many
SELECT * FROM gameboxes WHERE event_id=$1 AND status <> 'removed' ORDER BY id;

-- name: ListGameboxesWithContainersByEvent :many
SELECT * FROM gameboxes
WHERE event_id=$1 AND container_id IS NOT NULL AND status <> 'removed'
ORDER BY id;

-- name: ListGameboxesWithNames :many
SELECT g.id, g.event_id, g.team_id, g.target_id, g.container_id, g.host_port, g.status,
       g.last_error, g.created_at, g.updated_at,
       t.name AS team_name, tg.name AS target_name, tg.internal_port
FROM gameboxes g
JOIN teams t ON t.id=g.team_id
JOIN targets tg ON tg.id=g.target_id
WHERE g.event_id=$1 AND g.status <> 'removed'
ORDER BY t.name, tg.order_index, tg.id;

-- name: BeginGameboxProvision :one
UPDATE gameboxes SET status='creating', last_error='', updated_at=now()
WHERE id=$1 AND status IN ('pending','error')
RETURNING *;

-- name: BeginGameboxReset :one
UPDATE gameboxes SET status='creating', last_error='', updated_at=now()
WHERE id=$1 AND status IN ('pending','running','stopped','error')
RETURNING *;

-- name: SetGameboxRunning :exec
UPDATE gameboxes
SET status='running', container_id=sqlc.arg(container_id)::text,
    host_port=sqlc.arg(host_port)::int,
    ssh_host_port=sqlc.arg(ssh_host_port),
    ssh_password_ciphertext=sqlc.arg(ssh_password_ciphertext),
    last_error='', updated_at=now()
WHERE id=$1;

-- name: SetGameboxError :exec
UPDATE gameboxes SET status='error', last_error=$2, updated_at=now() WHERE id=$1;

-- name: SetGameboxStopped :exec
UPDATE gameboxes
SET status='stopped', container_id=sqlc.arg(container_id)::text, updated_at=now()
WHERE id=$1;

-- name: MarkGameboxStopped :exec
UPDATE gameboxes SET status='stopped', updated_at=now() WHERE id=$1;

-- name: SetGameboxRemoved :exec
UPDATE gameboxes
SET status='removed', container_id=NULL, host_port=NULL, updated_at=now()
WHERE id=$1;

-- name: CountActiveGameboxesByEvent :one
SELECT count(*) FROM gameboxes WHERE event_id=$1 AND status <> 'removed';

-- name: UpdateGameboxFlag :exec
UPDATE gameboxes
SET current_flag_ciphertext=$2, current_flag_hash=$3, current_flag_round=$4, updated_at=now()
WHERE id=$1;

-- name: ListGameboxesWithFlagByTeam :many
SELECT g.*, tg.name AS target_name, tg.internal_port, tg.ssh_enabled, tg.ssh_user,
       t.name AS team_name
FROM gameboxes g
JOIN targets tg ON tg.id=g.target_id
JOIN teams t ON t.id=g.team_id
WHERE g.event_id=$1 AND g.team_id=$2 AND g.status <> 'removed'
ORDER BY tg.order_index, tg.id;

-- name: CountGameboxesByStatus :many
SELECT status, count(*)::int AS count FROM gameboxes WHERE event_id=$1 GROUP BY status;
