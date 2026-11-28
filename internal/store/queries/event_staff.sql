-- name: UpsertEventStaff :exec
INSERT INTO event_staff (event_id, user_id, role) VALUES ($1,$2,$3)
ON CONFLICT (event_id,user_id) DO UPDATE SET role=EXCLUDED.role;

-- name: GetEventStaffRole :one
SELECT role FROM event_staff WHERE event_id=$1 AND user_id=$2;

-- name: ListEventStaff :many
SELECT s.user_id, u.username, s.role
FROM event_staff s JOIN users u ON u.id=s.user_id
WHERE s.event_id=$1 ORDER BY u.username;

-- name: DeleteEventStaff :exec
DELETE FROM event_staff WHERE event_id=$1 AND user_id=$2;
