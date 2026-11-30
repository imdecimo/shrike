-- name: InsertAuditLog :exec
INSERT INTO audit_logs (actor_user_id, action, target_type, target_id, detail, ip)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertEventAuditLog :exec
INSERT INTO audit_logs (actor_user_id, event_id, action, target_type, target_id, detail, ip)
VALUES ($1,$2,$3,$4,$5,$6,$7);

-- name: ListEventAuditLogs :many
SELECT a.id, a.actor_user_id, COALESCE(u.username, '') AS actor_username,
       a.event_id, a.action, COALESCE(a.target_type, '') AS target_type,
       COALESCE(a.target_id, '') AS target_id, a.detail, a.ip, a.created_at
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_user_id
WHERE a.event_id = sqlc.arg(event_id)::bigint
  AND (sqlc.arg(action)::text = '' OR a.action = sqlc.arg(action))
  AND (sqlc.arg(before_id)::bigint = 0 OR a.id < sqlc.arg(before_id))
ORDER BY a.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListEventAuditLogsAfter :many
SELECT a.id, a.actor_user_id, COALESCE(u.username, '') AS actor_username,
       a.event_id, a.action, COALESCE(a.target_type, '') AS target_type,
       COALESCE(a.target_id, '') AS target_id, a.detail, a.ip, a.created_at
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_user_id
WHERE a.event_id = sqlc.arg(event_id)::bigint
  AND (sqlc.arg(action)::text = '' OR a.action = sqlc.arg(action))
  AND a.id > sqlc.arg(after_id)::bigint
ORDER BY a.id ASC
LIMIT sqlc.arg(row_limit);

-- name: ListAuditLogs :many
SELECT a.id, a.actor_user_id, COALESCE(u.username, '') AS actor_username,
       a.event_id, a.action, COALESCE(a.target_type, '') AS target_type,
       COALESCE(a.target_id, '') AS target_id, a.detail, a.ip, a.created_at
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_user_id
WHERE (sqlc.arg(action)::text = '' OR a.action = sqlc.arg(action))
  AND (sqlc.arg(before_id)::bigint = 0 OR a.id < sqlc.arg(before_id))
ORDER BY a.id DESC
LIMIT sqlc.arg(row_limit);
