-- name: InsertAuditLog :exec
INSERT INTO audit_logs (actor_user_id, action, target_type, target_id, detail, ip)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertEventAuditLog :exec
INSERT INTO audit_logs (actor_user_id, event_id, action, target_type, target_id, detail, ip)
VALUES ($1,$2,$3,$4,$5,$6,$7);
